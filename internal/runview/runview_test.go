package runview

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

const sampleProcess = `
processes:
  main:
    name: "Main"
    start: START
    nodes:
      - {id: START, type: start-event, name: "Ticket Ready"}
      - {id: WRITE, type: sub-flow, process: write-code, name: "Write the Code"}
      - {id: END, type: end-event, name: "Done"}
    sequence-flows:
      - {from: START, to: WRITE}
      - {from: WRITE, to: END}
  write-code:
    name: "Write Code"
    start: START
    nodes:
      - {id: START, type: start-event, name: "Start"}
      - {id: PARSE, type: service-task, action: parse-ticket, name: "Read the Ticket"}
      - {id: RUN_AGENT, type: user-task, agent: code-writer, name: "Run Code Writer"}
      - {id: COMPILE, type: service-task, action: run-command, name: "Compile"}
      - {id: END, type: end-event, name: "Code Written"}
    sequence-flows:
      - {from: START, to: PARSE}
      - {from: PARSE, to: RUN_AGENT}
      - {from: RUN_AGENT, to: COMPILE}
      - {from: COMPILE, to: RUN_AGENT, when: "compiled == false"}
      - {from: COMPILE, to: END, when: "compiled == true"}
`

const sampleSteps = `{"name":"parse-ticket","workflow_step":"parse-ticket","kind":"service","elapsed_ns":2000000000,"started_at":"2026-12-21T14:30:00Z","path":["main/WRITE","write-code/PARSE"]}
{"name":"code-writer","workflow_step":"write-code","kind":"agent","elapsed_ns":362000000000,"started_at":"2026-12-21T14:30:02Z","path":["main/WRITE","write-code/RUN_AGENT"]}
{"name":"gh optivem system-test compile","workflow_step":"write-code","detail":"gh optivem system-test compile","kind":"command","elapsed_ns":107000000000,"error":"compile failed: <Foo> missing","started_at":"2026-12-21T14:36:04Z","path":["main/WRITE","write-code/COMPILE"]}
{"name":"code-writer","workflow_step":"write-code","kind":"agent","elapsed_ns":252000000000,"started_at":"2026-12-21T14:37:51Z","path":["main/WRITE","write-code/RUN_AGENT"]}
`

const sampleSummary = `{"agent":"code-writer","model":"sonnet","effort":"high","elapsed_ns":362000000000,"usage":{"input_tokens":1000,"output_tokens":500,"cache_read_input_tokens":200000,"total_cost_usd":0.52},"ticket":"31","started_at":"2026-12-21T14:30:02Z"}
{"agent":"code-writer","model":"opus","effort":"high","elapsed_ns":252000000000,"usage":{"input_tokens":2000,"output_tokens":800,"cache_read_input_tokens":400000,"total_cost_usd":1.21},"attempt_number":2,"attempt_max":2,"ticket":"31","started_at":"2026-12-21T14:37:51Z"}
`

func sampleRun(t *testing.T, digest string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "20261221-143000")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"steps.jsonl": sampleSteps, "summary.jsonl": sampleSummary}
	if digest != "" {
		files["summary.md"] = digest
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func build(t *testing.T, dir string) string {
	t.Helper()
	eng, err := statemachine.LoadBytes([]byte(sampleProcess))
	if err != nil {
		t.Fatalf("load sample process: %v", err)
	}
	var b bytes.Buffer
	now := func() time.Time { return time.Date(2026, 12, 21, 14, 44, 0, 0, time.UTC) }
	if err := Build(&b, Options{RunDir: dir, Engine: eng, Now: now}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	return b.String()
}

func TestBuild_RunningRunIsDrawnOnTheProcessAndRefreshes(t *testing.T) {
	out := build(t, sampleRun(t, ""))
	for _, want := range []string{
		"<title>Run 20261221-143000</title>",
		"Run 20261221-143000 · ticket 31",
		"Status: running",
		"Live · refreshes every 5 s",
		"location.reload();",
		// Both processes the run entered are drawn, in first-entry order.
		"<h3>Main <span", "<h3>Write Code <span",
		`<pre class="mermaid">flowchart TD`,
		// The run is still inside main/WRITE; its nodes carry their status.
		"class n_WRITE current",
		"class n_PARSE done",
		"class n_COMPILE failed",
		"class n_RUN_AGENT done",
		// The agent node ran twice.
		"Run Code Writer ×2",
		// Branch edges keep their guard (HTML-escaped inside the block).
		"n_COMPILE --&gt;|&#34;compiled == false&#34;| n_RUN_AGENT",
		// Totals: 14:30:00 to now (14:44:00), cost and dispatches.
		"<b>14m 00s</b><span>elapsed</span>",
		"<b>$1.73</b><span>API cost</span>",
		"<b>604k</b><span>tokens</span>",
		"<b>2</b><span>dispatches</span>",
		// The timeline, errors escaped.
		"✗ compile failed: &lt;Foo&gt; missing",
		"code-writer · attempt 2/2",
		"write-code/COMPILE",
		// Mermaid is bundled into the page, not loaded from a CDN
		// (optivem/gh-optivem#512).
		"const mermaid=globalThis.mermaid;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(out, `class="stopped"`) {
		t.Errorf("a running run shows no stopped banner")
	}
	for _, unwanted := range []string{"cdn.jsdelivr.net", "mermaid.esm", "fonts.googleapis.com"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("the run view must draw offline, but the page holds %q", unwanted)
		}
	}
}

func TestBuild_FailedRunIsFinalAndStopped(t *testing.T) {
	out := build(t, sampleRun(t, "# Run digest\n\n**Result:** ❌ failed: compile failed\n"))
	if strings.Contains(out, "location.reload") || strings.Contains(out, "Live ·") {
		t.Errorf("an ended run's page must not reload itself")
	}
	for _, want := range []string{
		"Status: failed",
		`<div class="stopped" role="alert">The run failed: write-code: compile failed: &lt;Foo&gt; missing</div>`,
		"class n_WRITE failed",
		// Elapsed ends at the last step's end (14:37:51 + 4m12s = 14:42:03).
		"<b>12m 03s</b><span>elapsed</span>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("page is missing %q", want)
		}
	}
}

func TestRunStatus(t *testing.T) {
	for digest, want := range map[string]string{
		"":                                 StatusRunning,
		"**Result:** ✅ succeeded\n":        StatusSucceeded,
		"**Result:** ❌ failed: x\n":        StatusFailed,
		"**Result:** handed to a person\n": StatusEnded,
	} {
		got, err := RunStatus(sampleRun(t, digest))
		if err != nil || got != want {
			t.Errorf("digest %q: got %q, %v; want %q", digest, got, err, want)
		}
	}
}

func TestBuild_EmptyRunAndRequiredOptions(t *testing.T) {
	dir := t.TempDir()
	eng, err := statemachine.LoadBytes([]byte(sampleProcess))
	if err != nil {
		t.Fatalf("load sample process: %v", err)
	}
	var b bytes.Buffer
	if err := Build(&b, Options{RunDir: dir, Engine: eng}); err != nil {
		t.Fatalf("Build on an empty run: %v", err)
	}
	if !strings.Contains(b.String(), "No steps recorded yet.") {
		t.Errorf("empty run should say no steps are recorded")
	}
	if err := Build(&b, Options{Engine: eng}); err == nil {
		t.Errorf("missing run dir should fail")
	}
	if err := Build(&b, Options{RunDir: dir}); err == nil {
		t.Errorf("missing engine should fail")
	}
}

func TestLastActivity_EmptyRunDirFallsBackToDirMtime(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	got, err := LastActivity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.IsZero() || !got.Equal(old) {
		t.Fatalf("LastActivity(empty dir) = %v, want the dir mtime %v", got, old)
	}
}

// TestUseCases_ReadsStepsAndOutputs asserts the use cases a run touched come
// from steps.jsonl and the agents' outputs, criterion IDs folded to their
// use case, and never from the prompts.
func TestUseCases_ReadsStepsAndOutputs(t *testing.T) {
	dir := sampleRun(t, "")
	files := map[string]string{
		"steps.jsonl":               `{"name":"run-tests","detail":"gh optivem test system --test-names UC-002.1,UC-002.3"}` + "\n",
		"003-refiner.outputs.jsonl": `{"key":"use-case","value":"UC-010"}` + "\n",
		"003-refiner.prompt.md":     "The model: UC-001, UC-002, UC-003\n",
		"004-writer.outputs.jsonl":  `{"key":"use-case","value":"UC-002"}` + "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := UseCases(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "UC-002,UC-010" {
		t.Errorf("UseCases = %v, want [UC-002 UC-010]", got)
	}
	empty := t.TempDir()
	if got, err := UseCases(empty); err != nil || len(got) != 0 {
		t.Errorf("UseCases(empty) = %v, %v; want none", got, err)
	}
}

// TestBuild_LinksTheUseCasesTheRunTouched asserts the page links each use case
// the run touched to its docs site page, and says when there is none.
func TestBuild_LinksTheUseCasesTheRunTouched(t *testing.T) {
	dir := sampleRun(t, "**Result:** ✅ succeeded\n")
	if err := os.WriteFile(filepath.Join(dir, "001-refiner.outputs.jsonl"), []byte(`{"key":"use-case","value":"UC-007"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := statemachine.LoadBytes([]byte(sampleProcess))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	href := func(id string) string { return "../../../site/" + strings.ToLower(id) + ".html" }
	if err := Build(&b, Options{RunDir: dir, Engine: eng, UseCaseHref: href, SiteNote: "No docs site yet."}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<a class="pill p-acc mono" href="../../../site/uc-007.html">UC-007</a>`, "No docs site yet."} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if page := build(t, sampleRun(t, "")); !strings.Contains(page, "This run touched no use case yet") {
		t.Errorf("a run without use cases does not say so")
	}
}

// TestBuild_MarkerNamesTheNodeRunningNow asserts a running run's step-start
// marker (current.json, optivem/gh-optivem#511) marks that exact node as
// running now, not the node guessed from the last finished step.
func TestBuild_MarkerNamesTheNodeRunningNow(t *testing.T) {
	dir := sampleRun(t, "")
	marker := `{"path":["main/WRITE","write-code/COMPILE"],"started_at":"2026-12-21T14:42:03Z","updated_at":"2026-12-21T14:43:03Z"}`
	if err := os.WriteFile(filepath.Join(dir, "current.json"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
	out := build(t, dir)
	for _, want := range []string{"class n_WRITE current", "class n_COMPILE current", "class n_RUN_AGENT done", "Running now: <span class=\"mono\">write-code/COMPILE since "} {
		if !strings.Contains(out, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	// An ended run ignores a marker left behind.
	if err := os.WriteFile(filepath.Join(dir, "summary.md"), []byte("**Result:** ❌ failed: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = build(t, dir)
	if strings.Contains(out, "current\n") || strings.Contains(out, "Running now:") {
		t.Errorf("an ended run's page marks a node as running now")
	}
	// A malformed marker fails loudly.
	if err := os.WriteFile(filepath.Join(dir, "current.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := statemachine.LoadBytes([]byte(sampleProcess))
	if err != nil {
		t.Fatal(err)
	}
	if err := Build(&bytes.Buffer{}, Options{RunDir: dir, Engine: eng}); err == nil {
		t.Errorf("a malformed marker should fail the build")
	}
}

// TestLastActivity_CountsTheMarker asserts the marker's updated_at counts as
// activity, so a long step that writes no other file is not called stopped.
func TestLastActivity_CountsTheMarker(t *testing.T) {
	dir := sampleRun(t, "")
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	for _, f := range []string{"steps.jsonl", "summary.jsonl"} {
		if err := os.Chtimes(filepath.Join(dir, f), old, old); err != nil {
			t.Fatal(err)
		}
	}
	beat := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	marker := filepath.Join(dir, "current.json")
	if err := os.WriteFile(marker, []byte(`{"path":["main/WRITE"],"started_at":"`+old.UTC().Format(time.RFC3339Nano)+`","updated_at":"`+beat.Format(time.RFC3339Nano)+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	got, err := LastActivity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(beat) {
		t.Fatalf("LastActivity = %v, want the marker's updated_at %v", got, beat)
	}
}

const unrolledProcess = `
processes:
  change-system-behavior:
    name: "Change System Behavior"
    start: START
    nodes:
      - {id: START, type: start-event, name: "Start"}
      - {id: IMPLEMENT_AND_VERIFY_SYSTEM, type: sub-flow, process: implement-and-verify-system, name: "Implement and Verify System"}
      - {id: END, type: end-event, name: "Done"}
    sequence-flows:
      - {from: START, to: IMPLEMENT_AND_VERIFY_SYSTEM}
      - {from: IMPLEMENT_AND_VERIFY_SYSTEM, to: END}
  implement-and-verify-system:
    name: "Implement and Verify System"
    start: START
    nodes:
      - {id: START, type: start-event, name: "Start"}
      - {id: IMPLEMENT, type: user-task, agent: system-implementer, name: "Implement System"}
      - {id: END, type: end-event, name: "Done"}
    sequence-flows:
      - {from: START, to: IMPLEMENT}
      - {from: IMPLEMENT, to: END}
`

// TestBuild_ChannelClonesMarkTheirSourceNode asserts a step recorded on a
// channel-unrolled clone (IMPLEMENT_AND_VERIFY_SYSTEM_API, not in the static
// process) marks the node it was cloned from, with its channels in the label,
// and draws no standalone box for the clone (optivem/gh-optivem#513).
func TestBuild_ChannelClonesMarkTheirSourceNode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "20261221-150000")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	steps := `{"name":"system-implementer","kind":"agent","channel":"api","elapsed_ns":1000000000,"started_at":"2026-12-21T15:00:00Z","path":["change-system-behavior/IMPLEMENT_AND_VERIFY_SYSTEM_API","implement-and-verify-system/IMPLEMENT"]}
{"name":"system-implementer","kind":"agent","channel":"ui","elapsed_ns":1000000000,"started_at":"2026-12-21T15:00:01Z","path":["change-system-behavior/IMPLEMENT_AND_VERIFY_SYSTEM_UI","implement-and-verify-system/IMPLEMENT"]}
`
	for name, body := range map[string]string{"steps.jsonl": steps, "summary.md": "**Result:** ✅ succeeded\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := statemachine.LoadBytes([]byte(unrolledProcess))
	if err != nil {
		t.Fatalf("load process: %v", err)
	}
	var b bytes.Buffer
	if err := Build(&b, Options{RunDir: dir, Engine: eng}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	out := b.String()
	for _, want := range []string{
		"class n_IMPLEMENT_AND_VERIFY_SYSTEM done",
		"Implement and Verify System (api, ui)",
		"class n_IMPLEMENT done",
		"Implement System ×2",
		// The timeline still shows each step's channel.
		`<td class="small">api</td>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	for _, unwanted := range []string{"n_IMPLEMENT_AND_VERIFY_SYSTEM_API", "n_IMPLEMENT_AND_VERIFY_SYSTEM_UI"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("page draws the clone %q as a standalone box", unwanted)
		}
	}
}

func TestUnrolledSource(t *testing.T) {
	for _, c := range []struct {
		proc, node, anchor, item string
		ok                       bool
	}{
		{"change-system-behavior", "IMPLEMENT_AND_VERIFY_SYSTEM_API", "IMPLEMENT_AND_VERIFY_SYSTEM", "api", true},
		{"write-acceptance-tests-and-system-adapters", "IMPLEMENT_AND_VERIFY_SYSTEM_DRIVER_ADAPTERS_UI", "IMPLEMENT_AND_VERIFY_SYSTEM_DRIVER_ADAPTERS", "ui", true},
		{"change-system-behavior", "IMPLEMENT_AND_VERIFY_SYSTEM", "", "", false},
		{"main", "IMPLEMENT_AND_VERIFY_SYSTEM_API", "", "", false},
	} {
		anchor, item, ok := statemachine.UnrolledSource(c.proc, c.node)
		if anchor != c.anchor || item != c.item || ok != c.ok {
			t.Errorf("UnrolledSource(%q, %q) = %q, %q, %v; want %q, %q, %v", c.proc, c.node, anchor, item, ok, c.anchor, c.item, c.ok)
		}
	}
}

// unreadableEntry is a directory entry whose Info fails: on Linux and macOS a
// file removed after os.ReadDir (Windows answers from the directory listing).
type unreadableEntry struct {
	fs.DirEntry
	err error
}

func (e unreadableEntry) Info() (fs.FileInfo, error) {
	return nil, &fs.PathError{Op: "lstat", Path: e.Name(), Err: e.err}
}

func TestNewestFile_SkipsAFileThatIsGone(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"current.json.tmp", "steps.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(dir, "steps.jsonl"), at, at); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	marker := entries[0]
	entries[0] = unreadableEntry{marker, fs.ErrNotExist}
	if got, err := newestFile(entries); err != nil || !got.Equal(at) {
		t.Errorf("a file that is gone: %v, %v; want steps.jsonl's %v", got, err, at)
	}
	entries[0] = unreadableEntry{marker, fs.ErrPermission}
	if _, err := newestFile(entries); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err = %v, want the permission error", err)
	}
}
