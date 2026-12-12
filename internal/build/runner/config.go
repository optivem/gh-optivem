// Package runner orchestrates docker-compose-backed system tests using two
// YAML config files (with legacy JSON fallback): a systems.yaml (compose +
// health probes) and a tests.yaml (setup commands + suites). The
// unmarshaller is picked from the file extension — `.yaml` / `.yml` use
// YAML, anything else uses JSON. Struct keys are identical in both formats
// (camelCase composeFile etc.), so one struct round-trips either source.
// The runner has no concept of architecture, language, or suite flavor —
// those identities live in shop's filenames and directory names. This
// package treats every input as opaque.
package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// unmarshalConfig picks the codec by file extension. `.yaml` / `.yml` use
// the YAML codec; anything else (including `.json`) uses JSON. YAML 1.2 is a
// strict JSON superset, so a `.yaml` file written in JSON syntax still parses.
func unmarshalConfig(path string, data []byte, out any) error {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		return yaml.Unmarshal(data, out)
	default:
		return json.Unmarshal(data, out)
	}
}

// SystemConfig describes one or more docker-compose stacks ("systems") to
// build, bring up, and probe for health. Loaded from systems.{yaml,json}.
type SystemConfig struct {
	Systems []SystemEntry `json:"systems" yaml:"systems"`
}

// SystemEntry is one compose stack. Label is a free-form log string; the
// runner never interprets it (typical values in shop: "real", "stub").
type SystemEntry struct {
	Label string `json:"label" yaml:"label"`
	// Description is the operator-supplied suffix for the per-system
	// banner header, rendered as "=== System connected to <description> ===".
	// Optional; the banner falls back to Label when empty. The runner
	// itself never branches on the value — purely display text.
	Description     string      `json:"description,omitempty" yaml:"description,omitempty"`
	ComposeFile     string      `json:"composeFile" yaml:"composeFile"`
	ContainerName   string      `json:"containerName" yaml:"containerName"`
	Components      []Component `json:"components" yaml:"components"`
	ExternalSystems []Component `json:"externalSystems" yaml:"externalSystems"`
	// SourceComposeFile and PortOffset are set by ApplyCheckout for a linked
	// checkout (never read from systems.yaml): ComposeFile then names the
	// generated per-checkout compose file, SourceComposeFile the original, and
	// PortOffset the offset added to its host ports. Zero: the compose file's
	// own names and ports.
	SourceComposeFile string `json:"-" yaml:"-"`
	PortOffset        int    `json:"-" yaml:"-"`
}

// Component is one service within a system (a SUT component or external sim).
// URL is optional — components without one are skipped during health probes.
// HealthURL is optional — when set, health probes poll it instead of URL (for
// components whose URL is not a plain 200, e.g. a login-protected UI root).
type Component struct {
	Name          string `json:"name" yaml:"name"`
	URL           string `json:"url" yaml:"url"`
	HealthURL     string `json:"healthUrl,omitempty" yaml:"healthUrl,omitempty"`
	ContainerName string `json:"containerName" yaml:"containerName"`
}

// probeURL returns the URL health probes should poll for c.
func (c Component) probeURL() string {
	if c.HealthURL != "" {
		return c.HealthURL
	}
	return c.URL
}

// TestsConfig describes test-runner setup + suites. Loaded from tests.{yaml,json}.
//
// TestFilter is a template containing the literal "<test>" — the runner
// substitutes the user-supplied --test value(s) (or a suite's sampleTest
// field when --sample is set). Two forms are supported:
//
//	"--grep '<test>'"       — full flag; appended as a new argument
//	"&Category=<test>"      — expression fragment beginning with "&"; injected
//	                           into an existing --filter '...' argument
//
// TestFilterJoin controls how multiple --test values are combined:
//
//	"" / "or" (default) — join names with "|" and substitute once. Covers
//	                       playwright/jest (`--grep 'T1|T2'`) where the
//	                       runner treats "|" as alternation at the value
//	                       level.
//	"repeat"            — substitute the whole TestFilter once per name and
//	                       concatenate. Covers gradle (`--tests T1 --tests T2`)
//	                       where the *flag itself* must repeat.
//	"fragment-or"       — for "&"-prefixed injection fragments only.
//	                       Substitute the template once per name, join the
//	                       substituted fragments with "|", wrap in "(...)",
//	                       and inject as one expression. Required by dotnet
//	                       (`&(DisplayName~T1|DisplayName~T2)`), whose
//	                       `--filter` parser ORs full property terms, not
//	                       bare values.
//
// SuiteGroups is an optional alias map from group name → list of suite ids.
// `gh optivem system-test run --suite <name>` substitutes the alias with its
// constituent ids before the runner sees them. Per-project entries take
// precedence over the Go-side default registry in
// internal/atdd/runtime/testselect/suite.go, which acts as the fallback
// when a project's tests.yaml does not declare its own SuiteGroups.
type TestsConfig struct {
	SetupCommands  []SetupCommand      `json:"setupCommands" yaml:"setupCommands"`
	TestFilter     string              `json:"testFilter" yaml:"testFilter"`
	TestFilterJoin string              `json:"testFilterJoin,omitempty" yaml:"testFilterJoin,omitempty"`
	SuiteGroups    map[string][]string `json:"suiteGroups,omitempty" yaml:"suiteGroups,omitempty"`
	Suites         []Suite             `json:"suites" yaml:"suites"`
}

// SetupCommand is one test-runner-side setup step — npm ci, dotnet build,
// gradle compileTestJava. NOT a SUT image build (use `build system` for that).
type SetupCommand struct {
	Name    string            `json:"name" yaml:"name"`
	Command string            `json:"command" yaml:"command"`
	Env     map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
}

// Suite is one runnable test suite. Env vars are set on the test process,
// not interpolated into Command. TestInstallCommands run once before the
// suite if non-empty (e.g. installing playwright browsers per-suite).
type Suite struct {
	ID             string            `json:"id" yaml:"id"`
	Name           string            `json:"name" yaml:"name"`
	Command        string            `json:"command" yaml:"command"`
	Env            map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Path           string            `json:"path" yaml:"path"`
	TestReportPath string            `json:"testReportPath" yaml:"testReportPath"`
	// TestCountPath, when set, is a machine-readable test report (TRX,
	// JUnit XML — a file or a directory of *.xml — or Playwright JSON) the
	// runner parses for two checks, both distinct from the human-facing HTML
	// TestReportPath:
	//   - count: when a run's selected suites declare it and together execute
	//     zero tests, RunTests fails rather than reporting a hollow success —
	//     closing the empty-selection hole for runners that exit 0 on a
	//     zero-match filter (dotnet).
	//   - presence (named runs only): the executed method names are extracted
	//     and unioned across the partitioned sub-suites so RunTests can assert
	//     every requested --test ran somewhere (a named test lives only in the
	//     partition matching its tags/channel, so per-suite empties are
	//     expected and not failures). See executedTestNames.
	// Empty disables both guards for that suite, preserving prior behaviour.
	TestCountPath string `json:"testCountPath" yaml:"testCountPath"`
	// System, when set, is the label of the systems[] entry the suite runs
	// against (e.g. "stub" for an acceptance suite, "real" for a contract-real
	// suite). It is the one declarative source `system start --suite` and
	// `system-test run` use to bring up / probe only the systems a run needs.
	// A run whose suites do not all declare one uses every system, as before.
	System              string   `json:"system,omitempty" yaml:"system,omitempty"`
	SampleTest          string   `json:"sampleTest,omitempty" yaml:"sampleTest,omitempty"`
	TestInstallCommands []string `json:"testInstallCommands,omitempty" yaml:"testInstallCommands,omitempty"`
}

// LoadSystem reads and validates systems.{yaml,json} from path. The format is
// chosen by extension (`.yaml` / `.yml` → YAML, anything else → JSON).
func LoadSystem(path string) (*SystemConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read system config %s: %w", path, err)
	}
	var cfg SystemConfig
	if err := unmarshalConfig(path, data, &cfg); err != nil {
		return nil, fmt.Errorf("system config %s: expected JSON or YAML file format, but content is not valid: %w", path, err)
	}
	if len(cfg.Systems) == 0 {
		return nil, fmt.Errorf("system config %s: systems[] is empty", path)
	}
	for i, s := range cfg.Systems {
		if err := validateSystemEntry(path, i, s); err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

func validateSystemEntry(path string, i int, s SystemEntry) error {
	if s.Label == "" {
		return fmt.Errorf("system config %s: systems[%d] missing label", path, i)
	}
	if s.ComposeFile == "" {
		return fmt.Errorf("system config %s: systems[%d] (%s) missing composeFile", path, i, s.Label)
	}
	for j, c := range s.Components {
		if c.Name == "" {
			return fmt.Errorf("system config %s: systems[%d] (%s) components[%d] missing name", path, i, s.Label, j)
		}
	}
	for j, e := range s.ExternalSystems {
		if e.Name == "" {
			return fmt.Errorf("system config %s: systems[%d] (%s) externalSystems[%d] missing name", path, i, s.Label, j)
		}
		if e.URL == "" {
			return fmt.Errorf("system config %s: systems[%d] (%s) externalSystems[%d] (%s) missing url", path, i, s.Label, j, e.Name)
		}
	}
	return nil
}

// LoadTests reads and validates tests.{yaml,json} from path. The format is
// chosen by extension (`.yaml` / `.yml` → YAML, anything else → JSON).
func LoadTests(path string) (*TestsConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read tests config %s: %w", path, err)
	}
	var cfg TestsConfig
	if err := unmarshalConfig(path, data, &cfg); err != nil {
		return nil, fmt.Errorf("tests config %s: expected JSON or YAML file format, but content is not valid: %w", path, err)
	}
	if err := validateSetupCommands(path, cfg.SetupCommands); err != nil {
		return nil, err
	}
	if len(cfg.Suites) == 0 {
		return nil, fmt.Errorf("tests config %s: suites[] is empty", path)
	}
	if err := validateSuites(path, cfg.Suites); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func validateSetupCommands(path string, cmds []SetupCommand) error {
	for i, sc := range cmds {
		if sc.Name == "" {
			return fmt.Errorf("tests config %s: setupCommands[%d] missing name", path, i)
		}
		if sc.Command == "" {
			return fmt.Errorf("tests config %s: setupCommands[%d] (%s) missing command", path, i, sc.Name)
		}
	}
	return nil
}

func validateSuites(path string, suites []Suite) error {
	for i, s := range suites {
		if s.ID == "" {
			return fmt.Errorf("tests config %s: suites[%d] missing id", path, i)
		}
		if s.Name == "" {
			return fmt.Errorf("tests config %s: suites[%d] (%s) missing name", path, i, s.ID)
		}
		if s.Command == "" {
			return fmt.Errorf("tests config %s: suites[%d] (%s) missing command", path, i, s.ID)
		}
		if err := validateSuitePathSeparators(path, i, s); err != nil {
			return err
		}
	}
	return nil
}

// validateSuitePathSeparators rejects non-portable path separators in the
// fields the runner resolves with filepath.Join (Path, TestReportPath,
// TestCountPath). A backslash is a directory separator on Windows but a
// literal filename character on Linux, so a Windows-authored
// `build\test-results\test` silently fails to resolve on a Linux CI runner —
// the report then reads as "0 executed", masquerading downstream as an empty
// selection. Caught here, at the source, for every run mode.
// Command/setupCommand are NOT checked: those are shell invocations that
// legitimately carry `.\` (e.g. `.\gradlew.bat`). This is a rejection, not a
// rewrite — the config must use forward slashes, which resolve on every OS.
func validateSuitePathSeparators(path string, i int, s Suite) error {
	for _, pf := range []struct{ key, val string }{
		{"path", s.Path},
		{"testReportPath", s.TestReportPath},
		{"testCountPath", s.TestCountPath},
	} {
		if strings.Contains(pf.val, "\\") {
			return fmt.Errorf("tests config %s: suites[%d] (%s) %s %q uses a backslash separator — use forward slashes so the path resolves on every OS", path, i, s.ID, pf.key, pf.val)
		}
	}
	return nil
}

// FindSuite returns the suite with the given id, or nil if not found.
func (t *TestsConfig) FindSuite(id string) *Suite {
	for i := range t.Suites {
		if t.Suites[i].ID == id {
			return &t.Suites[i]
		}
	}
	return nil
}

// SuiteIDs returns all suite ids in declaration order. Used in error messages
// when the user asks for a suite that doesn't exist.
func (t *TestsConfig) SuiteIDs() []string {
	ids := make([]string, len(t.Suites))
	for i, s := range t.Suites {
		ids[i] = s.ID
	}
	return ids
}
