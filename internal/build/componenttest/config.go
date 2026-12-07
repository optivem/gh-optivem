// Package componenttest loads and runs component-level test suites declared in
// a per-component component-tests.yaml. These are the commit-stage, in-process
// suites — unit, narrow integration, component, consumer-contract (Pact) — that
// run without a deployed system: the inside-the-SUT counterpart to the
// docker-compose-backed system tests in package runner.
//
// One config lives per component, co-located with the code it tests (e.g.
// system/multitier/backend-java/component-tests.yaml). The CLI discovers them
// from the component paths in gh-optivem.yaml (monolith system.path; multitier
// system.backend/frontend.path), plus the test kit at system-test.path when it
// carries one (see WithSystemTest) — there is no central registry. The schema
// mirrors runner.TestsConfig (setupCommands / testFilter / suiteGroups / suites)
// so the vocabulary is uniform across both test tiers, and adds the two fields
// component tests need that system tests don't: per-suite `pending` and
// `requiresDocker`.
package componenttest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigFileName is the fixed, convention-based filename the runner looks for in
// each component's directory. Discovery is by convention rather than an explicit
// gh-optivem.yaml field because TierSpec.Config is validate-restricted to the
// system-test tier.
const ConfigFileName = "component-tests.yaml"

// SystemTestComponentName is the component name of the test kit at
// system-test.path when it declares its own component-tests.yaml (its unit and
// architecture tests need no running system, so they are component tests).
const SystemTestComponentName = "system-test"

// WithSystemTest appends the test kit at systemTestPath to components, as a
// component named SystemTestComponentName, when
// <systemTestPath>/component-tests.yaml exists. An empty path or a missing
// file leaves components unchanged: a test kit without component suites is
// simply not a component. A declared component already named
// SystemTestComponentName (a kind: component name or a backend service key)
// is an error, since --component could not tell the two apart.
func WithSystemTest(components []Component, systemTestPath, lang string) ([]Component, error) {
	if systemTestPath == "" {
		return components, nil
	}
	info, err := os.Stat(filepath.Join(systemTestPath, ConfigFileName))
	if err != nil || info.IsDir() {
		return components, nil
	}
	for _, c := range components {
		if c.Name == SystemTestComponentName {
			return nil, fmt.Errorf("component name %q is reserved for the test kit at system-test.path (%s has a %s), but a declared component (%s) uses it too: rename that component",
				SystemTestComponentName, systemTestPath, ConfigFileName, c.Path)
		}
	}
	return append(components, Component{Name: SystemTestComponentName, Path: systemTestPath, Lang: lang}), nil
}

// DefaultGroup is the suiteGroups key a bare `run` resolves when the config
// declares it.
const DefaultGroup = "all"

// Config is the parsed component-tests.yaml.
type Config struct {
	SetupCommands   []SetupCommand      `yaml:"setupCommands"`
	CompileCommands []SetupCommand      `yaml:"compileCommands,omitempty"`
	TestFilter      string              `yaml:"testFilter"`
	TestFilterJoin  string              `yaml:"testFilterJoin,omitempty"`
	SuiteGroups     map[string][]string `yaml:"suiteGroups,omitempty"`
	Suites          []Suite             `yaml:"suites"`
}

// SetupCommand is one named shell step run in the component directory. It backs
// both `setupCommands` (harness preparation — npm ci, gradle warm, dependency
// restore; not a SUT image build) and `compileCommands` (compiling the
// component's production + test source sets up front so a compile error fails
// fast before the gating suites — `gh optivem component-test compile`). The
// per-language command lives here, in each component's own config, rather than
// in the CLI: a Java component lists its `compileTestClasses
// compileIntegrationTestClasses compileComponentTestClasses` task set, a .NET
// one a `dotnet build`, keeping the tool language-agnostic (matching how
// `setupCommands` and suite commands already work).
type SetupCommand struct {
	Name    string            `yaml:"name"`
	Command string            `yaml:"command"`
	Env     map[string]string `yaml:"env,omitempty"`
}

// Suite is one runnable component-level suite. Env vars are set on the suite
// process, not interpolated into Command. Path is the suite cwd relative to the
// component directory (defaults to the component root).
type Suite struct {
	ID             string            `yaml:"id"`
	Name           string            `yaml:"name"`
	Command        string            `yaml:"command"`
	Env            map[string]string `yaml:"env,omitempty"`
	Path           string            `yaml:"path,omitempty"`
	SampleTest     string            `yaml:"sampleTest,omitempty"`
	TestReportPath string            `yaml:"testReportPath,omitempty"`
	// TestCountPath, when set, is the machine-readable report (TRX, JUnit XML
	// file or directory, Playwright JSON) the per-suite passed/failed/skipped
	// line is read from. Without it testReportPath is used when it is itself
	// XML/TRX/JSON; otherwise the line reads "counts unavailable (...)".
	TestCountPath string `yaml:"testCountPath,omitempty"`

	// Pending marks a level that exists in the taxonomy but has no tests yet.
	// A pending suite is never executed: `--suite <pending>` prints a "not
	// implemented yet" notice and passes, and an `all` run skips it without
	// failing. It replaces the `if: false` "not yet implemented" stub steps —
	// the slot is held in the config, not in workflow YAML.
	Pending bool `yaml:"pending,omitempty"`

	// RequiresDocker marks a suite whose command needs a running Docker daemon
	// (e.g. Java Testcontainers-Postgres). The runner preflights `docker info`
	// and fails fast with a clear message when Docker is unavailable, instead of
	// surfacing a cryptic Testcontainers stack trace mid-run.
	RequiresDocker bool `yaml:"requiresDocker,omitempty"`

	// TestFilter and TestFilterJoin are the config-level testFilter /
	// testFilterJoin, copied onto each suite at load time so a suite carries
	// everything needed to build its narrowed command.
	TestFilter     string `yaml:"-"`
	TestFilterJoin string `yaml:"-"`
}

// Load reads and validates a component-tests.yaml from path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read component-tests config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("component-tests config %s: expected a valid YAML file, but content is not valid: %w", path, err)
	}
	if err := validateCommands(path, "setupCommands", cfg.SetupCommands); err != nil {
		return nil, err
	}
	if err := validateCommands(path, "compileCommands", cfg.CompileCommands); err != nil {
		return nil, err
	}
	if err := validateSuites(path, cfg.Suites); err != nil {
		return nil, err
	}
	for i := range cfg.Suites {
		cfg.Suites[i].TestFilter = cfg.TestFilter
		cfg.Suites[i].TestFilterJoin = cfg.TestFilterJoin
	}
	return &cfg, nil
}

// validateCommands checks every named command entry has a name and command.
func validateCommands(path, field string, cmds []SetupCommand) error {
	for i, c := range cmds {
		if c.Name == "" {
			return fmt.Errorf("component-tests config %s: %s[%d] missing name", path, field, i)
		}
		if c.Command == "" {
			return fmt.Errorf("component-tests config %s: %s[%d] (%s) missing command", path, field, i, c.Name)
		}
	}
	return nil
}

// validateSuites checks the suite list is non-empty and each suite is well formed.
func validateSuites(path string, suites []Suite) error {
	if len(suites) == 0 {
		return fmt.Errorf("component-tests config %s: suites[] is empty", path)
	}
	seen := make(map[string]bool, len(suites))
	for i, s := range suites {
		if s.ID == "" {
			return fmt.Errorf("component-tests config %s: suites[%d] missing id", path, i)
		}
		if s.Name == "" {
			return fmt.Errorf("component-tests config %s: suites[%d] (%s) missing name", path, i, s.ID)
		}
		if seen[s.ID] {
			return fmt.Errorf("component-tests config %s: duplicate suite id %q", path, s.ID)
		}
		seen[s.ID] = true
		// A non-pending suite must carry the command that runs it. A pending
		// suite legitimately has no command — it is a held slot, never executed.
		if !s.Pending && s.Command == "" {
			return fmt.Errorf("component-tests config %s: suites[%d] (%s) missing command (set `pending: true` if the level has no tests yet)", path, i, s.ID)
		}
		if err := validateSuitePathSeparators(path, i, s); err != nil {
			return err
		}
	}
	return nil
}

// validateSuitePathSeparators rejects backslash separators in a suite's
// filepath.Join-resolved fields.
func validateSuitePathSeparators(path string, i int, s Suite) error {
	// Reject non-portable path separators in the fields the runner resolves
	// with filepath.Join: a Windows-authored `build\reports` silently fails
	// to resolve on a Linux runner. Command is not checked — it is a shell
	// invocation that legitimately carries `.\` (e.g. `.\gradlew.bat`).
	for _, pf := range []struct{ key, val string }{
		{"path", s.Path},
		{"testReportPath", s.TestReportPath},
	} {
		if strings.Contains(pf.val, "\\") {
			return fmt.Errorf("component-tests config %s: suites[%d] (%s) %s %q uses a backslash separator — use forward slashes so the path resolves on every OS", path, i, s.ID, pf.key, pf.val)
		}
	}
	return nil
}

// FindSuite returns the suite with the given id, or nil if not found.
func (c *Config) FindSuite(id string) *Suite {
	for i := range c.Suites {
		if c.Suites[i].ID == id {
			return &c.Suites[i]
		}
	}
	return nil
}

// SuiteIDs returns all suite ids in declaration order — used in error messages
// when a requested suite doesn't exist.
func (c *Config) SuiteIDs() []string {
	ids := make([]string, len(c.Suites))
	for i, s := range c.Suites {
		ids[i] = s.ID
	}
	return ids
}

// expandGroups maps any name that matches a key in this config's SuiteGroups to
// its constituent suite ids, passing non-group names through unchanged. The pass
// is single-level (group constituents must be concrete suite ids, not nested
// group names) and de-dupes while preserving first-seen order. Unlike the
// system-test expander it consults only the config's own suiteGroups — there are
// no channel-derived defaults at the component tier.
func (c *Config) expandGroups(names []string) []string {
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, n := range names {
		if grp, ok := c.SuiteGroups[n]; ok {
			for _, s := range grp {
				add(s)
			}
			continue
		}
		add(n)
	}
	return out
}

// selectSuites resolves the requested suite ids/groups against this config and
// returns the matching suites in declaration order. Empty requested means the
// default gate: the `all` suite group when the config declares one (so suites
// deliberately left out of `all` stay opt-in), otherwise every declared suite.
// Unknown ids fail loud with the available set, so a typo can't silently run
// nothing.
func (c *Config) selectSuites(requested []string) ([]Suite, error) {
	if len(requested) == 0 {
		if _, ok := c.SuiteGroups[DefaultGroup]; !ok {
			return c.Suites, nil
		}
		requested = []string{DefaultGroup}
	}
	expanded := c.expandGroups(requested)
	want := make(map[string]bool, len(expanded))
	var missing []string
	for _, id := range expanded {
		if c.FindSuite(id) == nil {
			missing = append(missing, id)
		}
		want[id] = true
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("suite(s) not found: %s. Available: %s",
			strings.Join(missing, ", "), strings.Join(c.SuiteIDs(), ", "))
	}
	var picked []Suite
	for _, s := range c.Suites { // preserve declaration order
		if want[s.ID] {
			picked = append(picked, s)
		}
	}
	return picked, nil
}
