package runner

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// invokesPlaywright reports whether a suite command runs the npm Playwright
// CLI: any token whose base name is `playwright` or `playwright.cmd` (`npx
// playwright test`, `node_modules/.bin/playwright test`). The .NET
// `playwright.ps1` script under bin/ is not the npm CLI and does not count.
func invokesPlaywright(command string) bool {
	parts, err := splitCommand(command)
	if err != nil {
		return false
	}
	for _, p := range parts {
		base := strings.ToLower(path.Base(strings.ReplaceAll(p, `\`, "/")))
		base = strings.TrimSuffix(base, ".cmd")
		if base == "playwright" {
			return true
		}
	}
	return false
}

// localPlaywrightBin returns the project-local Playwright binary path under
// dir for the given GOOS (`.cmd` on Windows, the npm shim npx resolves there).
func localPlaywrightBin(dir, goos string) string {
	name := "playwright"
	if goos == "windows" {
		name = "playwright.cmd"
	}
	return filepath.Join(dir, "node_modules", ".bin", name)
}

// requireLocalPlaywright fails loud when a suite invokes Playwright but the
// project-local binary is missing. Without it `npx playwright` silently
// downloads whatever version is latest, which can run zero tests against the
// project's config. The binary may live in the suite's own dir or in testsCwd
// (where `system-test setup` runs `npm ci`).
func requireLocalPlaywright(suite Suite, suiteDir, testsCwd string) error {
	uses := invokesPlaywright(suite.Command)
	for _, ic := range suite.TestInstallCommands {
		uses = uses || invokesPlaywright(ic)
	}
	if !uses {
		return nil
	}
	for _, dir := range []string{suiteDir, testsCwd} {
		if _, err := os.Stat(localPlaywrightBin(dir, runtime.GOOS)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("local Playwright not installed in %s; run `gh optivem system-test setup`", testsCwd)
}

// RequireLocalPlaywright checks every suite in tests that invokes Playwright
// for the project-local binary (see requireLocalPlaywright). Used by callers
// that want to fail before any suite runs (the scaffold verify step).
func RequireLocalPlaywright(tests *TestsConfig, testsCwd string) error {
	for _, suite := range tests.Suites {
		suiteDir := testsCwd
		if suite.Path != "" && suite.Path != "." {
			suiteDir = filepath.Join(testsCwd, suite.Path)
		}
		if err := requireLocalPlaywright(suite, suiteDir, testsCwd); err != nil {
			return fmt.Errorf("suite %s: %w", suite.Name, err)
		}
	}
	return nil
}
