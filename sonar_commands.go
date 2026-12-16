// sonar_commands.go wires `gh optivem sonar`: the SonarCloud analysis of
// one project of a gh-optivem config, run locally or from a workflow in one
// line, instead of a per-project run-sonar.sh and a local sonar-scan action.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/build/sonar"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// newSonarCmd builds `gh optivem sonar`.
func newSonarCmd() *cobra.Command {
	var project string
	var properties []string
	cmd := &cobra.Command{
		Use:   "sonar",
		Short: "Run the SonarCloud analysis of one project of the config",
		Long: `Run the SonarCloud analysis of one project of a gh-optivem config. The
project is the path of a tier in the config (system.path, system.backend.path,
system.frontend.path, a backend service's path or system-test.path); its lang
picks the scanner and its sonar-project the key, with the config's
sonar.organization:

  java        ./gradlew build sonar (system tests: classes testClasses sonar)
  dotnet      dotnet sonarscanner begin, dotnet build, dotnet sonarscanner end
  typescript  npx sonarqube-scanner (sources: src; system tests: src,tests)

Extra scanner settings (issue ignore rules, exclusions) come from the
tier's sonar-properties map in the config, property name to value, and from
--property name=value flags, which win over the config. They are passed as
-D (Gradle, npm scanner) or /d: (dotnet scanner begin) arguments; the key,
name, organization, host and token are set by the command and can't be
overridden.

The token is SONAR_TOKEN. A SonarCloud step is retried up to 4 times on a
transient failure (5s/15s/45s apart). When every attempt ends on an HTTP 5xx,
SonarCloud is down: the command warns (a GitHub Actions annotation and job
summary in CI) and exits 0, without analysis for this commit. Any other
failure (auth, a missing project, a build or scanner error, a failed quality
gate) exits non-zero. In CI, skipped=true|false is written to $GITHUB_OUTPUT.`,
		Example: `  gh optivem sonar -c gh-optivem-monolith-java.yaml --project system/monolith/java
  gh optivem sonar --project system-test/typescript
  gh optivem sonar --project system-test/dotnet --property sonar.exclusions=**/Legacy/**`,
		Args: cobra.NoArgs,
		Run: func(c *cobra.Command, args []string) {
			if project == "" {
				fmt.Fprintln(os.Stderr, "sonar: --project <path> is required")
				os.Exit(2)
			}
			exitOnError(runSonar(project, properties, os.Stdout))
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "Path of the project to analyse, as in the config (e.g. system/monolith/java)")
	cmd.Flags().StringArrayVar(&properties, "property", nil, "Extra scanner setting as name=value (repeatable; wins over the config's sonar-properties)")
	return cmd
}

// runSonar resolves the project from the config, adds the --property
// settings and runs its scan.
func runSonar(project string, properties []string, out io.Writer) error {
	path, _ := projectconfig.ResolvePath(projectConfigPath)
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		return err
	}
	p, err := sonar.Resolve(cfg, project)
	if err != nil {
		return err
	}
	if p.Properties, err = mergeProperties(p.Properties, properties); err != nil {
		return err
	}
	token := os.Getenv("SONAR_TOKEN")
	if token == "" {
		return fmt.Errorf("SONAR_TOKEN is not set (get one at https://sonarcloud.io/account/security)")
	}
	dir := filepath.Join(filepath.Dir(path), filepath.FromSlash(p.Path))
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("project directory %s not found", dir)
	}
	steps, err := sonar.Plan(p, dir, token, solutionFiles(dir))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Running SonarCloud analysis of %s (%s, %s)...\n", p.Path, p.Lang, p.Key)
	r := sonar.Runner{Exec: execSonarStep, Sleep: time.Sleep, Out: out}
	res, err := r.Run(dir, steps)
	if werr := sonar.WriteOutput(res); werr != nil && err == nil {
		err = werr
	}
	if err != nil {
		return err
	}
	if res.Skipped {
		sonar.ReportSkip(out, res)
		return nil
	}
	fmt.Fprintln(out, "Sonar analysis complete.")
	return nil
}

// mergeProperties returns the config's properties with each name=value flag
// added over them; the config's map is not changed.
func mergeProperties(config map[string]string, flags []string) (map[string]string, error) {
	out := make(map[string]string, len(config)+len(flags))
	for k, v := range config {
		out[k] = v
	}
	for _, f := range flags {
		k, v, ok := strings.Cut(f, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("--property %q: want name=value", f)
		}
		out[strings.TrimSpace(k)] = v
	}
	return out, nil
}

// solutionFiles lists the .sln and .slnx files in dir, sorted.
func solutionFiles(dir string) []string {
	var out []string
	for _, pat := range []string{"*.sln", "*.slnx"} {
		m, _ := filepath.Glob(filepath.Join(dir, pat))
		for _, f := range m {
			out = append(out, filepath.Base(f))
		}
	}
	sort.Strings(out)
	return out
}

// execSonarStep runs argv in dir with its combined output to out.
func execSonarStep(dir string, argv []string, out io.Writer) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}
