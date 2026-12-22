// runner_helpers.go holds the cross-cutting helpers used by the runner-tier
// commands. The command wiring itself lives in `system_commands.go` and
// `test_commands.go` — split per the noun-first surface (`gh optivem system
// <verb>` / `gh optivem system-test <verb>`). The runner package is fully
// agnostic — these helpers translate Cobra flags into runner.* calls and
// resolve config paths against gh-optivem.yaml.
//
// Working-dir contract: each command operates against the user's current
// working directory. A gh-optivem.yaml is required; its system.config: /
// system-test.config: fields drive path resolution. An alternate
// gh-optivem.yaml can be selected via --config / -c.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

const errorFormat = "ERROR: %v\n"

// exitOnError prints a formatted error to stderr and exits with exitCodeOf when
// err is non-nil. Used by every runner subcommand to keep the load/run
// boilerplate terse.
func exitOnError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, errorFormat, err)
	runExitHooks()
	os.Exit(exitCodeOf(err))
}

// codedError is an error whose command exits with a status of its own instead
// of 1.
type codedError struct {
	code int
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// exitCodeOf is the exit status for err: the interrupt's when the command was
// interrupted, a codedError's own, else 1.
func exitCodeOf(err error) int {
	var ce *codedError
	if code := exitCodeFor(); code != 1 || !errors.As(err, &ce) {
		return code
	}
	return ce.code
}

// exitOnSystemError is exitOnError for the compose lifecycle commands: a
// failed `docker compose` step additionally gets a one-line `::error::`
// annotation naming the compose file, the service (when known) and compose's
// own error text, so CI surfaces it and scripts see the cause at a glance.
func exitOnSystemError(err error) {
	if err == nil {
		return
	}
	if line := systemErrorAnnotation(err); line != "" {
		fmt.Fprintln(os.Stderr, line)
	}
	exitOnError(err)
}

// systemErrorAnnotation returns the `::error::` line for a compose failure, or
// "" when err is not one. The message is escaped per the workflow-command
// rules (%, CR, LF).
func systemErrorAnnotation(err error) string {
	var ce *runner.ComposeError
	if !errors.As(err, &ce) {
		return ""
	}
	msg := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(ce.Summary())
	return "::error::" + msg
}

// loadSystemForCheckout loads the systems config at path and points it at this
// checkout's own stack: a linked worktree gets its own compose project names
// and host ports, the main checkout keeps the compose files' own
// (runner.ApplyCheckout, optivem/gh-optivem#333).
func loadSystemForCheckout(path string) (*runner.SystemConfig, error) {
	sys, err := runner.LoadSystem(path)
	if err != nil {
		return nil, err
	}
	if err := runner.ApplyCheckout(sys, cwdForPath(path)); err != nil {
		return nil, err
	}
	return sys, nil
}

// cwdForPath returns the directory to run docker / setup / suite commands in
// for a given config file. Compose paths in the system config are relative
// to its directory; setup commands and suite.path in the tests config are
// relative to its directory. This lets shop's source layout (system config
// under <lang>/<arch>/, tests-*.yaml + package.json under <lang>/) work
// without per-layout flags. In a scaffolded project both files live in the
// same directory and this is just ".".
func cwdForPath(configPath string) string {
	dir := filepath.Dir(configPath)
	if dir == "" {
		return "."
	}
	return dir
}

// resolveSystemPath returns the systems.yaml path declared in gh-optivem.yaml.
// gh-optivem.yaml is required — there is no default-name fallback. A missing
// file or a missing system.config: field is a hard error pointing the
// operator at the two knobs (create the YAML / fill the field) plus
// --config for the case where the file lives elsewhere.
func resolveSystemPath() (string, error) {
	cfg, path, err := loadProjectConfigForRunner()
	if err != nil {
		return "", err
	}
	if cfg.System.Config == "" {
		return "", fmt.Errorf("%s: system.config: not set; add it (path to your systems.yaml/.json) or pass --config <path> to a gh-optivem.yaml that has it", path)
	}
	return cfg.System.Config, nil
}

// systemTestSuite is the system-test suite picked with --suite (`test`,
// `system-test setup`, `system-test run`): a key of system-test.suites:.
// Empty is the latest suite.
var systemTestSuite string

// systemTestSuiteFlagUsage is the --suite help of `test` and
// `system-test setup`.
const systemTestSuiteFlagUsage = "System-test suite to use, a key of system-test.suites: in the config (e.g. legacy); default latest (system-test.config)"

// pickSuiteSelector takes the --suite values of `system-test run` that name a
// suite of system-test.suites: (its tests config) out of the suite ids
// passed to the runner. Only a config with a suites: map has selectors, so
// a config without one keeps every value as a suite id. More than one
// selector is an error.
func pickSuiteSelector(tier projectconfig.TierSpec, values []string) (string, []string, error) {
	if len(tier.Suites) == 0 {
		return "", values, nil
	}
	var picked string
	var rest []string
	for _, v := range values {
		if !tier.HasSuite(v) {
			rest = append(rest, v)
			continue
		}
		if picked != "" && picked != v {
			return "", nil, fmt.Errorf("--suite: pick one system-test suite of system-test.suites:, not %s and %s", picked, v)
		}
		picked = v
	}
	return picked, rest, nil
}

// resolveTestsPath mirrors resolveSystemPath for system-test.config:. A config
// with a system-test.suites: map resolves the suite picked with --suite
// (systemTestSuite), the latest one (its config:) by default.
func resolveTestsPath() (string, error) {
	cfg, path, err := loadProjectConfigForRunner()
	if err != nil {
		return "", err
	}
	if cfg.SystemTest.Config == "" {
		return "", fmt.Errorf("%s: system-test.config: not set; add it (path to your tests.yaml/.json) or pass --config <path> to a gh-optivem.yaml that has it", path)
	}
	tests, err := cfg.SystemTest.TestsConfig(systemTestSuite)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return tests, nil
}

// loadProjectConfigForRunner reads gh-optivem.yaml via the persistent
// --config / $GH_OPTIVEM_CONFIG resolution. A missing file is a hard error
// (whether at an explicit path or the default location) pointing the
// operator at `gh optivem config init` and --config. Mirrors the same
// hard-error contract as `gh optivem init`'s loadProjectConfigForInit —
// gh-optivem.yaml is the single entry point across the CLI.
func loadProjectConfigForRunner() (*projectconfig.Config, string, error) {
	path, _ := projectconfig.ResolvePath(projectConfigPath)
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fmt.Errorf("resolve absolute path for %s: %w", path, err)
	}
	cfg, err := configcheck.LoadFromPathAnySchemaVersion(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", projectconfig.MissingFileError(abs)
		}
		return nil, "", err
	}
	return cfg, abs, nil
}
