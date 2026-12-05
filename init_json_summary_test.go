package main

import (
	"bytes"
	"encoding/json"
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
	wantKeys := []string{"actions", "backend_repo", "debug_branch_url", "duration_seconds", "errors", "frontend_repo", "repository", "system", "system_repo"}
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
		"debug_branch_url": "",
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
