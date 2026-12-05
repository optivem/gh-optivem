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

// requireLocalPlaywright fails loud when a suite command invokes Playwright
// but the project-local binary is missing. Without it `npx playwright`
// silently downloads whatever version is latest, which can run zero tests
// against the project's config. It is called after the suite's own
// testInstallCommands, so a suite that installs its dependencies itself is
// not blocked. Like npx, it looks in node_modules/.bin of the suite dir and
// each parent up to the repo root (npm workspaces hoist node_modules).
func requireLocalPlaywright(suite Suite, suiteDir, testsCwd string) error {
	if !invokesPlaywright(suite.Command) {
		return nil
	}
	for _, dir := range searchDirs(suiteDir, testsCwd) {
		if _, err := os.Stat(localPlaywrightBin(dir, runtime.GOOS)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("local Playwright not installed in %s; run `gh optivem system-test setup`", testsCwd)
}

// searchDirs returns suiteDir and its parents up to the repo root holding
// testsCwd (the nearest ancestor with a .git entry), or up to the filesystem
// root when there is none.
func searchDirs(suiteDir, testsCwd string) []string {
	stop := ""
	for d := absDir(testsCwd); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			stop = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	var dirs []string
	for d := absDir(suiteDir); ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if d == stop || filepath.Dir(d) == d {
			break
		}
	}
	return dirs
}

func absDir(d string) string {
	if a, err := filepath.Abs(d); err == nil {
		return a
	}
	return filepath.Clean(d)
}

// RequireLocalPlaywright checks, before any suite runs, every suite that
// invokes Playwright and has no testInstallCommands of its own (those are
// checked by the runner after their install step) for the project-local
// binary (see requireLocalPlaywright). Used by the scaffold verify step.
func RequireLocalPlaywright(tests *TestsConfig, testsCwd string) error {
	for _, suite := range tests.Suites {
		if len(suite.TestInstallCommands) > 0 {
			continue
		}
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
