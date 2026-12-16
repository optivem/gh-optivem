// Package sonar runs the SonarCloud analysis of one project of a
// gh-optivem config (`gh optivem sonar`): it picks the scanner by the
// project's language, takes the project key from the config, retries a
// transient SonarCloud failure and classifies a failed step, so a repo needs
// no per-project run-sonar.sh and no local sonar-scan action.
package sonar

import (
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// HostURL is the SonarCloud server every analysis reports to.
const HostURL = "https://sonarcloud.io"

// Tier roles: the system's own code or its system tests. They differ only in
// what the Java and TypeScript scanners analyse.
const (
	RoleSystem     = "system"
	RoleSystemTest = "system-test"
)

// Project is one analysable project of a config.
type Project struct {
	// Path is the project directory, slash-separated, relative to the
	// config's directory.
	Path string
	// Lang is java, dotnet or typescript.
	Lang string
	// Key is the SonarCloud project key (sonar-project in the config).
	Key string
	// Organization is the SonarCloud organization (sonar.organization).
	Organization string
	// Role is RoleSystem or RoleSystemTest.
	Role string
}

// Name is the SonarCloud project name: the key without its "<org>_" prefix.
func (p Project) Name() string {
	return strings.TrimPrefix(p.Key, p.Organization+"_")
}

// Projects lists every tier of cfg that names a path: the monolith system,
// the multitier backend and frontend, every backend service and the system
// tests.
func Projects(cfg *projectconfig.Config) []Project {
	org := cfg.Sonar.Organization
	var out []Project
	add := func(p, lang, key, role string) {
		if p == "" {
			return
		}
		out = append(out, Project{Path: cleanPath(p), Lang: lang, Key: key, Organization: org, Role: role})
	}
	s := cfg.System
	add(s.Path, s.Lang, s.SonarProject, RoleSystem)
	add(s.Backend.Path, s.Backend.Lang, s.Backend.SonarProject, RoleSystem)
	add(s.Frontend.Path, s.Frontend.Lang, s.Frontend.SonarProject, RoleSystem)
	names := make([]string, 0, len(s.BackendServices))
	for n := range s.BackendServices {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t := s.BackendServices[n]
		add(t.Path, t.Lang, t.SonarProject, RoleSystem)
	}
	add(cfg.SystemTest.Path, cfg.SystemTest.Lang, cfg.SystemTest.SonarProject, RoleSystemTest)
	return out
}

// Resolve returns the project of cfg at projectPath (relative to the
// config's directory) with everything a scan needs, or an error naming the
// projects the config has.
func Resolve(cfg *projectconfig.Config, projectPath string) (Project, error) {
	want := cleanPath(projectPath)
	all := Projects(cfg)
	for _, p := range all {
		if p.Path != want {
			continue
		}
		switch {
		case p.Key == "":
			return p, fmt.Errorf("project %s has no sonar-project key in the config", p.Path)
		case p.Organization == "":
			return p, fmt.Errorf("the config has no sonar.organization")
		case p.Lang == "":
			return p, fmt.Errorf("project %s has no lang in the config", p.Path)
		}
		return p, nil
	}
	paths := make([]string, 0, len(all))
	for _, p := range all {
		paths = append(paths, p.Path)
	}
	return Project{}, fmt.Errorf("no project at %q in the config (projects: %s)", projectPath, strings.Join(paths, ", "))
}

func cleanPath(p string) string {
	return strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(p))), "./")
}

// Step is one command of a scan.
type Step struct {
	// Label names the step in messages.
	Label string
	// Argv is the command and its arguments.
	Argv []string
	// Sonar marks a command that talks to SonarCloud: it is retried and
	// classified. A build step is run once.
	Sonar bool
	// Tolerant steps never fail the scan (installing a tool already there).
	Tolerant bool
}

// Plan returns the steps that scan p in dir with token. solutions lists the
// .sln/.slnx files in dir (only read for dotnet).
func Plan(p Project, dir, token string, solutions []string) ([]Step, error) {
	switch p.Lang {
	case "java":
		return []Step{{Label: "Code analysis", Argv: javaArgv(p, dir, token), Sonar: true}}, nil
	case "typescript":
		sources := "src"
		if p.Role == RoleSystemTest {
			sources = "src,tests"
		}
		return []Step{{Label: "Code analysis", Sonar: true, Argv: []string{"npx", "-y", "sonarqube-scanner",
			"-Dsonar.projectKey=" + p.Key,
			"-Dsonar.projectName=" + p.Name(),
			"-Dsonar.organization=" + p.Organization,
			"-Dsonar.host.url=" + HostURL,
			"-Dsonar.token=" + token,
			"-Dsonar.sources=" + sources,
		}}}, nil
	case "dotnet":
		build := []string{"dotnet", "build"}
		switch len(solutions) {
		case 0:
		case 1:
			build = append(build, solutions[0])
		default:
			return nil, fmt.Errorf("project %s has %d solution files (%s); keep one", p.Path, len(solutions), strings.Join(solutions, ", "))
		}
		build = append(build, "--no-incremental")
		return []Step{
			{Label: "Install dotnet-sonarscanner", Argv: []string{"dotnet", "tool", "install", "--global", "dotnet-sonarscanner"}, Tolerant: true},
			{Label: "Begin Sonar Analysis", Sonar: true, Argv: []string{"dotnet", "sonarscanner", "begin",
				"/k:" + p.Key,
				"/n:" + p.Name(),
				"/o:" + p.Organization,
				"/d:sonar.host.url=" + HostURL,
				"/d:sonar.token=" + token,
			}},
			{Label: "Build", Argv: build},
			{Label: "End Sonar Analysis", Sonar: true, Argv: []string{"dotnet", "sonarscanner", "end", "/d:sonar.token=" + token}},
		}, nil
	}
	return nil, fmt.Errorf("project %s: no SonarCloud scanner for language %q (want java, dotnet or typescript)", p.Path, p.Lang)
}

// javaArgv runs the Gradle wrapper's sonar task: after a full build for the
// system, after compiling main and test classes for the system tests.
func javaArgv(p Project, dir, token string) []string {
	// The step runs with cmd.Dir = dir, where a relative argv[0] would be
	// resolved again against dir: run the wrapper as ./gradlew from there.
	gradlew := "." + string(filepath.Separator) + "gradlew"
	if runtime.GOOS == "windows" {
		gradlew += ".bat"
	}
	argv := []string{gradlew}
	if p.Role == RoleSystemTest {
		argv = append(argv, "classes", "testClasses")
	} else {
		argv = append(argv, "build")
	}
	return append(argv, "sonar", "--info",
		"-Dsonar.projectKey="+p.Key,
		"-Dsonar.organization="+p.Organization,
		"-Dsonar.host.url="+HostURL,
		"-Dsonar.token="+token,
		"-Dsonar.scanner.skipJreProvisioning=true",
	)
}
