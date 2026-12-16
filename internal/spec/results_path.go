package spec

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ProjectConfigFile is the gh-optivem config, next to spec.yaml. Its
// system-test block (lang and path) is where the results path comes from.
const ProjectConfigFile = "gh-optivem.yaml"

// ErrNoSystemTest reports a gh-optivem config with no system-test lang, so no
// results path can be derived.
var ErrNoSystemTest = errors.New("no system-test lang")

// resultsGlobByLang is where each test language's runner writes the JUnit XML
// this package reads, relative to the system-test project:
//   - java: Gradle's JUnit XML under build/test-results/.
//   - dotnet: `dotnet test --logger 'junit;LogFilePath=TestResults/junit/<suite>.xml'`
//     run in SystemTests/.
//   - typescript: Playwright's junit reporter, junit-results/.
var resultsGlobByLang = map[string]string{
	"java":       "build/test-results/**/*.xml",
	"dotnet":     "SystemTests/TestResults/junit/*.xml",
	"typescript": "junit-results/*.xml",
}

// ResultsGlobs returns the JUnit XML glob for the system tests written in lang
// in the project at dir (relative to spec.yaml's directory; "" or "." is that
// directory itself).
func ResultsGlobs(lang, dir string) ([]string, error) {
	glob, ok := resultsGlobByLang[lang]
	if !ok {
		return nil, fmt.Errorf("no JUnit results path known for system-test lang %q (want java, dotnet or typescript)", lang)
	}
	dir = strings.Trim(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(dir)), "./"), "/")
	if dir == "" || dir == "." {
		return []string{glob}, nil
	}
	return []string{path.Join(dir, glob)}, nil
}

// ResultsFromProject derives the results globs from root's gh-optivem.yaml:
// its system-test lang and path. See ResultsFromProjectFile.
func ResultsFromProject(root string) ([]string, error) {
	return ResultsFromProjectFile(filepath.Join(root, ProjectConfigFile))
}

// ResultsFromProjectFile derives the results globs from the gh-optivem config
// file (gh-optivem.yaml, or the config named with -c / GH_OPTIVEM_CONFIG in a
// repo of several configs): its system-test lang and path. A missing file is
// an error that wraps fs.ErrNotExist; one with no system-test lang wraps
// ErrNoSystemTest. Only the system-test block is read; the rest of the file
// is not validated here.
func ResultsFromProjectFile(file string) ([]string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("spec: the results path comes from %s's system-test: %w", filepath.Base(file), err)
	}
	var cfg struct {
		SystemTest struct {
			Path string `yaml:"path"`
			Lang string `yaml:"lang"`
		} `yaml:"system-test"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}
	if cfg.SystemTest.Lang == "" {
		return nil, fmt.Errorf("%s: %w, so spec has no results path", file, ErrNoSystemTest)
	}
	return ResultsGlobs(cfg.SystemTest.Lang, cfg.SystemTest.Path)
}

// ResultsDeprecation is the warning printed when a spec config still sets the
// deprecated results key.
const ResultsDeprecation = "warning: the results key in spec.yaml (and the per-language spec-<lang>.yaml files) is deprecated; the results path is derived from gh-optivem.yaml's system-test. Run `gh optivem migrate spec` to move to one spec.yaml with no results."

// ResolveResults returns the results globs for the spec config c, whose file
// sits in root. A config that still sets the deprecated results key keeps
// working: its globs are returned and ResultsDeprecation is written to warn
// (when not nil). Otherwise the path is derived from root's gh-optivem.yaml
// (ResultsFromProject).
func (c Config) ResolveResults(root string, warn io.Writer) ([]string, error) {
	if len(c.Results) > 0 {
		if warn != nil {
			fmt.Fprintln(warn, ResultsDeprecation)
		}
		return c.Results, nil
	}
	return ResultsFromProject(root)
}

// ResolveResultsFrom is ResolveResults with the gh-optivem config file named:
// projectFile (the -c / GH_OPTIVEM_CONFIG config) instead of root's
// gh-optivem.yaml. An empty projectFile is ResolveResults(root, warn).
func (c Config) ResolveResultsFrom(root, projectFile string, warn io.Writer) ([]string, error) {
	if projectFile == "" || len(c.Results) > 0 {
		return c.ResolveResults(root, warn)
	}
	return ResultsFromProjectFile(projectFile)
}

// StripResults removes the retired top-level results key (a scalar or a block
// list) from spec.yaml content, leaving every other line, comments included,
// untouched.
func StripResults(content string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "results:") {
			out = append(out, lines[i])
			continue
		}
		for i+1 < len(lines) && isListItem(lines[i+1]) {
			i++
		}
	}
	return strings.Join(out, "\n")
}

// isListItem reports whether line is an indented (or top-level "- ") YAML
// sequence item continuing a block list.
func isListItem(line string) bool {
	t := strings.TrimLeft(line, " \t")
	return strings.HasPrefix(t, "- ") || t == "-"
}
