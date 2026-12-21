package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubRunViewSeams keeps the run view tests from launching a browser or
// sleeping; it returns the opened paths and runs onSleep at each wait.
func stubRunViewSeams(t *testing.T, onSleep func()) *[]string {
	t.Helper()
	var opened []string
	origOpen, origSleep := openInBrowser, runViewSleep
	openInBrowser = func(p string) error { opened = append(opened, p); return nil }
	runViewSleep = func(time.Duration) { onSleep() }
	t.Cleanup(func() { openInBrowser, runViewSleep = origOpen, origSleep })
	return &opened
}

const runViewSteps = `{"name":"parse-ticket","workflow_step":"parse-ticket","kind":"service","elapsed_ns":2000000000,"started_at":"2026-12-21T14:30:00Z","path":["main/IMPLEMENT_TICKET","implement-ticket/PARSE_TICKET"]}` + "\n"

// TestRunView_OnceWritesAndOpensThePage asserts `gh optivem run view <ts>
// --once` writes run-view.html into the run directory, drawn on the real
// process definitions, and opens it.
func TestRunView_OnceWritesAndOpensThePage(t *testing.T) {
	repo := t.TempDir()
	const ts = "20261221-143000"
	seedRun(t, repo, ts, "", "**Result:** ✅ succeeded\n")
	dir := filepath.Join(repo, ".gh-optivem", "runs", ts)
	if err := os.WriteFile(filepath.Join(dir, "steps.jsonl"), []byte(runViewSteps), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, repo)
	opened := stubRunViewSeams(t, func() { t.Fatal("--once must not wait") })

	cmd := newRunViewCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{ts, "--once"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	page := filepath.Join(dir, "run-view.html")
	body, err := os.ReadFile(page)
	if err != nil {
		t.Fatalf("page not written: %v", err)
	}
	for _, want := range []string{"Status: succeeded", `<pre class="mermaid">flowchart TD`, "class n_IMPLEMENT_TICKET done"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if len(*opened) != 1 || (*opened)[0] != page {
		t.Errorf("opened %v, want [%s]", *opened, page)
	}
	if !strings.Contains(out.String(), "(succeeded)") {
		t.Errorf("output: %q", out.String())
	}
}

// TestRunView_RebuildsUntilTheRunEnds asserts a running run's page is rebuilt
// at each interval and ends final (no self-reload) once summary.md appears;
// --no-open opens nothing.
func TestRunView_RebuildsUntilTheRunEnds(t *testing.T) {
	repo := t.TempDir()
	const ts = "20261221-150000"
	dir := filepath.Join(repo, ".gh-optivem", "runs", ts)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "steps.jsonl"), []byte(runViewSteps), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, repo)
	waits := 0
	opened := stubRunViewSeams(t, func() {
		waits++
		if waits == 2 {
			_ = os.WriteFile(filepath.Join(dir, "summary.md"), []byte("**Result:** ❌ failed: boom\n"), 0o644)
		}
	})

	var out bytes.Buffer
	if err := runView(&out, repo, nil, false, false, 2*time.Second); err != nil {
		t.Fatalf("runView: %v", err)
	}
	if waits != 2 {
		t.Errorf("waits: got %d want 2", waits)
	}
	if len(*opened) != 0 {
		t.Errorf("--no-open opened %v", *opened)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "run-view.html"))
	if strings.Contains(string(body), "location.reload") || !strings.Contains(string(body), "Status: failed") {
		t.Errorf("final page should be failed and not reload itself")
	}
	if !strings.Contains(out.String(), "The run ended (failed)") {
		t.Errorf("output: %q", out.String())
	}
	if err := runView(&out, repo, []string{"nope"}, false, true, 2*time.Second); err == nil {
		t.Errorf("an unknown run should fail")
	}
	if err := runView(&out, repo, nil, false, true, time.Millisecond); err == nil {
		t.Errorf("a sub-second interval should fail")
	}
}
