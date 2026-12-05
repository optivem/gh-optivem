package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInvokesPlaywright(t *testing.T) {
	cases := map[string]bool{
		"npx playwright test tests/latest/smoke":        true,
		"node_modules/.bin/playwright test":             true,
		`node_modules\.bin\playwright.cmd test`:         true,
		"npx Playwright test":                           true,
		"pwsh bin/Debug/net11.0/playwright.ps1 install": false,
		"npm run test:playwright":                       false,
		"dotnet test --filter 'Category=Smoke'":         false,
		"./gradlew test --tests '*playwrightSmoke*'":    false,
	}
	for cmd, want := range cases {
		if got := invokesPlaywright(cmd); got != want {
			t.Errorf("invokesPlaywright(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestLocalPlaywrightBinWindowsUsesCmd(t *testing.T) {
	if got := localPlaywrightBin("d", "windows"); filepath.Base(got) != "playwright.cmd" {
		t.Errorf("windows bin = %s, want playwright.cmd", got)
	}
	if got := localPlaywrightBin("d", "linux"); filepath.Base(got) != "playwright" {
		t.Errorf("linux bin = %s, want playwright", got)
	}
}

// playwrightSuite returns a suite whose command invokes a `playwright` token
// and, if it runs, writes go.mod into dir — the side effect proves whether
// the runner executed the command.
func playwrightSuite() Suite {
	return Suite{ID: "pw", Name: "pw", Command: "go mod init playwright", Path: "."}
}

// TestRunTestsMissingLocalPlaywrightFailsLoudWithoutRunning: a Playwright suite
// with no project-local binary fails with the setup hint, and its command is
// never run (npx would otherwise download whatever version is latest).
func TestRunTestsMissingLocalPlaywrightFailsLoudWithoutRunning(t *testing.T) {
	dir := t.TempDir()
	tests := &TestsConfig{Suites: []Suite{playwrightSuite()}}
	err := RunTests(nil, tests, dir, dir, TestOptions{})
	if err == nil {
		t.Fatal("want error when the local Playwright binary is missing")
	}
	want := "local Playwright not installed in " + dir + "; run `gh optivem system-test setup`"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("want %q, got: %v", want, err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
		t.Fatal("suite command ran although the local Playwright binary is missing")
	}
	if err := RequireLocalPlaywright(tests, dir); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("RequireLocalPlaywright: want %q, got: %v", want, err)
	}
}

// TestRunTestsLocalPlaywrightPresentRunsSuite is the negative space: with the
// binary in place the suite command runs.
func TestRunTestsLocalPlaywrightPresentRunsSuite(t *testing.T) {
	dir := t.TempDir()
	bin := localPlaywrightBin(dir, runtime.GOOS)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(""), 0o755); err != nil {
		t.Fatal(err)
	}
	tests := &TestsConfig{Suites: []Suite{playwrightSuite()}}
	if err := RunTests(nil, tests, dir, dir, TestOptions{}); err != nil {
		t.Fatalf("suite with local Playwright must run, got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("suite command did not run: %v", err)
	}
	if err := RequireLocalPlaywright(tests, dir); err != nil {
		t.Fatalf("RequireLocalPlaywright: %v", err)
	}
}
