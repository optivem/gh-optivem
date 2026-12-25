package main

import (
	"bytes"
	"encoding/json"
	"github.com/fatih/color"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/config"
)

// The init --json keys are a published contract (optivem/gh-optivem#31).
func TestInitSummaryJSONShape(t *testing.T) {
	cfg := &config.Config{
		SystemName:       "Page Turner",
		FullRepo:         "acme/page-turner",
		RepoStrategy:     "multirepo",
		Arch:             "multitier",
		BackendFullRepo:  "acme/page-turner-backend",
		FrontendFullRepo: "acme/page-turner-frontend",
	}
	var buf bytes.Buffer
	if err := writeInitSummaryJSON(&buf, buildInitSummary(cfg, 0, 221600*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if strings.Count(buf.String(), "\n") != 1 || !strings.HasSuffix(buf.String(), "}\n") {
		t.Errorf("want one JSON object on one line, got %q", buf.String())
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	wantKeys := []string{"actions", "backend_repo", "duration_seconds", "errors", "frontend_repo", "pipeline_bug_workflows", "repository", "system", "system_repo"}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Errorf("keys = %v, want %v", keys, wantKeys)
	}
	want := map[string]any{
		"system":           "Page Turner",
		"repository":       "https://github.com/acme/page-turner",
		"actions":          "https://github.com/acme/page-turner/actions",
		"backend_repo":     "https://github.com/acme/page-turner-backend",
		"frontend_repo":    "https://github.com/acme/page-turner-frontend",
		"system_repo":      "",
		"errors":           float64(0),
		"duration_seconds": float64(222),

		"pipeline_bug_workflows": []any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("summary = %v, want %v", got, want)
	}
}

func TestInitSummaryRepoURLsByLayout(t *testing.T) {
	mono := buildInitSummary(&config.Config{FullRepo: "a/r", RepoStrategy: "monorepo", Arch: "multitier"}, 2, time.Second)
	if mono.BackendRepo != "" || mono.FrontendRepo != "" || mono.SystemRepo != "" || mono.Errors != 2 {
		t.Errorf("monorepo summary = %+v, want no per-tier repos and 2 errors", mono)
	}
	multi := buildInitSummary(&config.Config{FullRepo: "a/r", RepoStrategy: "multirepo", Arch: "monolith", SystemFullRepo: "a/r-system"}, 0, time.Second)
	if multi.SystemRepo != "https://github.com/a/r-system" || multi.BackendRepo != "" {
		t.Errorf("monolith multirepo summary = %+v", multi)
	}
}

// With a JSON writer, printSummary writes the summary object to it (the
// result line goes to the log, which runInit routes to stderr).
func TestPrintSummaryJSONModeWritesOnlyJSON(t *testing.T) {
	cfg := &config.Config{SystemName: "S", FullRepo: "a/r"}
	var out bytes.Buffer
	printSummary(cfg, 0, time.Second, &out)
	var s initSummary
	if err := json.Unmarshal(out.Bytes(), &s); err != nil || s.System != "S" {
		t.Fatalf("JSON output = %q, err %v", out.String(), err)
	}
}

// Early exits print a JSON object with an error field so `| jq` never gets
// empty input.
func TestWriteInitErrorJSON(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{SystemName: "S", FullRepo: "a/r"}
	if err := writeInitErrorJSON(&buf, "dry-run: nothing was written", cfg); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %q: %v", buf.String(), err)
	}
	if got["error"] != "dry-run: nothing was written" || got["system"] != "S" || got["repository"] != "https://github.com/a/r" {
		t.Errorf("got %v", got)
	}
	buf.Reset()
	if err := writeInitErrorJSON(&buf, "boom", nil); err != nil || strings.TrimSpace(buf.String()) != `{"error":"boom"}` {
		t.Errorf("nil cfg: %q, %v", buf.String(), err)
	}
	if err := writeInitErrorJSON(nil, "x", nil); err != nil {
		t.Errorf("nil writer must be a no-op, got %v", err)
	}
}

func TestStderrColorEnabledHonoursEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if stderrColorEnabled(0, env(map[string]string{"NO_COLOR": "1"})) {
		t.Error("NO_COLOR must disable colour")
	}
	if stderrColorEnabled(0, env(map[string]string{"TERM": "dumb"})) {
		t.Error("TERM=dumb must disable colour")
	}
}

func TestInitJSONFlagBound(t *testing.T) {
	f := newRootCmd()
	initCmd, _, err := f.Find([]string{"init"})
	if err != nil {
		t.Fatal(err)
	}
	if initCmd.Flags().Lookup("json") == nil {
		t.Fatal("init has no --json flag")
	}
}

func TestInitJSONRequested(t *testing.T) {
	if !initJSONRequested([]string{"init", "--json", "--bogus"}) || !initJSONRequested([]string{"-c", "x", "init", "--json=true"}) {
		t.Error("init --json must be detected")
	}
	if initJSONRequested([]string{"init"}) || initJSONRequested([]string{"doctor", "--json"}) || initJSONRequested([]string{"config", "init", "--json"}) {
		t.Error("only init with --json counts")
	}
}

// armInitJSON must set the fatal hook before any exit path, and tests must
// restore the globals it touches.
func TestArmInitJSONSetsHookAndRestores(t *testing.T) {
	oldOut, oldColor, oldNoColor, oldHook, oldJSON := os.Stdout, color.Output, color.NoColor, log.FatalExitHook, jsonSummaryOut
	t.Cleanup(func() {
		os.Stdout, color.Output, color.NoColor, log.FatalExitHook, jsonSummaryOut = oldOut, oldColor, oldNoColor, oldHook, oldJSON
	})
	jsonSummaryOut = nil
	armInitJSON(&config.RawFlags{JSON: true})
	if log.FatalExitHook == nil || jsonSummaryOut == nil {
		t.Fatal("armInitJSON must set the hook and the JSON writer")
	}
}

// The summary names the pipeline-bug workflow of each repo that has one.
func TestInitSummaryNamesPipelineBugWorkflow(t *testing.T) {
	root, system := t.TempDir(), t.TempDir()
	for _, dir := range []string{root, system} {
		path := filepath.Join(dir, ".github", "workflows", "pipeline-bug.yml")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{FullRepo: "a/r", RepoDir: root, RepoStrategy: "multirepo", Arch: "monolith", SystemFullRepo: "a/r-system", SystemRepoDir: system}
	want := []string{
		"https://github.com/a/r/blob/main/.github/workflows/pipeline-bug.yml",
		"https://github.com/a/r-system/blob/main/.github/workflows/pipeline-bug.yml",
	}
	if got := buildInitSummary(cfg, 0, time.Second).PipelineBugWorkflows; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	printSummary(cfg, 0, time.Second, nil)
	os.Stdout = stdout
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil || !strings.Contains(string(out), ".github/workflows/pipeline-bug.yml files a P0 Bug (a/r, a/r-system)") {
		t.Errorf("summary = %q, %v", out, err)
	}
}
