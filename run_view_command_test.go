package main

import (
	"bytes"
	"errors"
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
	if err := runView(&out, repo, nil, false, false, "site", 2*time.Second, time.Hour); err != nil {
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
	if err := runView(&out, repo, []string{"nope"}, false, true, "site", 2*time.Second, time.Hour); err == nil {
		t.Errorf("an unknown run should fail")
	}
	if err := runView(&out, repo, nil, false, true, "site", time.Millisecond, time.Hour); err == nil {
		t.Errorf("a sub-second interval should fail")
	}
	if err := runView(&out, repo, nil, false, true, "site", 10*time.Second, 5*time.Second); err == nil {
		t.Errorf("a --stale-after shorter than --interval should fail")
	}
}

// TestRunView_GoesOnWhenTheBrowserCannotOpen asserts a browser that can't open,
// e.g. in a remote session, is reported with the page's path and does not end
// the rebuilding: the page can be opened by hand.
func TestRunView_GoesOnWhenTheBrowserCannotOpen(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, ".gh-optivem", "runs", "20261221-170000")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "steps.jsonl"), []byte(runViewSteps), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, repo)
	waits := 0
	stubRunViewSeams(t, func() {
		waits++
		if waits == 2 {
			if err := os.WriteFile(filepath.Join(dir, "summary.md"), []byte("**Result:** ✅ succeeded\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
	openInBrowser = func(string) error { return errors.New("no display") }

	var out bytes.Buffer
	if err := runView(&out, repo, nil, true, false, "site", 2*time.Second, time.Hour); err != nil {
		t.Errorf("runView: %v", err)
	}
	if waits != 2 || !strings.Contains(out.String(), "The run ended (succeeded)") {
		t.Errorf("rebuilt %d times, want 2 until the run ended:\n%s", waits, out.String())
	}
	why := "The browser did not open (no display): open " + filepath.Join(dir, "run-view.html") + " yourself."
	if !strings.Contains(out.String(), why) {
		t.Errorf("output lacks %q:\n%s", why, out.String())
	}
}

// TestRunView_StopsWhenTheRunGoesQuiet asserts a run that never writes
// summary.md (killed or crashed) does not keep the command looping: once
// nothing in the run dir changed for --stale-after, the page is written final
// with the "no activity since" state and no self-reload, and the command
// says so and returns.
func TestRunView_StopsWhenTheRunGoesQuiet(t *testing.T) {
	repo := t.TempDir()
	const ts = "20261221-160000"
	dir := filepath.Join(repo, ".gh-optivem", "runs", ts)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(dir, "steps.jsonl")
	if err := os.WriteFile(steps, []byte(runViewSteps), 0o644); err != nil {
		t.Fatal(err)
	}
	lastWrite := time.Date(2026, 12, 21, 16, 5, 0, 0, time.UTC)
	if err := os.Chtimes(steps, lastWrite, lastWrite); err != nil {
		t.Fatal(err)
	}
	now := lastWrite.Add(10 * time.Minute)
	origNow := runViewNow
	runViewNow = func() time.Time { return now }
	t.Cleanup(func() { runViewNow = origNow })
	waits := 0
	stubRunViewSeams(t, func() {
		waits++
		now = now.Add(10 * time.Minute) // 20m, then 30m of silence
		if waits > 5 {
			t.Fatal("the loop did not stop on a quiet run")
		}
	})

	var out bytes.Buffer
	if err := runView(&out, repo, []string{ts}, false, false, "site", 5*time.Second, 30*time.Minute); err != nil {
		t.Fatalf("runView: %v", err)
	}
	if waits != 2 {
		t.Errorf("waits: got %d want 2 (stop at 30m of silence)", waits)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "run-view.html"))
	page := string(body)
	if strings.Contains(page, "location.reload") || strings.Contains(page, "Live ·") {
		t.Errorf("a quiet run's page must not reload itself")
	}
	if !strings.Contains(page, "Status: no activity since") || !strings.Contains(page, "the run may have stopped") {
		t.Errorf("page lacks the quiet state")
	}
	if !strings.Contains(out.String(), "No activity since") {
		t.Errorf("output: %q", out.String())
	}
}

// The page carries its own Mermaid, so the help must not send the reader
// online for the diagrams.
func TestRunViewHelp_SaysThePageWorksOffline(t *testing.T) {
	help := strings.Join(strings.Fields(newRunViewCmd().Long), " ")
	if !strings.Contains(help, "The page works offline, diagrams included.") || strings.Contains(help, "CDN") {
		t.Errorf("run view help:\n%s", newRunViewCmd().Long)
	}
}
