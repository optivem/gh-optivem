package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunWritesOutputs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "github_output")
	if err := os.WriteFile(out, []byte("earlier=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var report strings.Builder
	in := strings.NewReader("internal/atdd/a.go\nVERSION\n")
	if err := run(in, &report, out); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "earlier=1\ntrack=fast\ncore-changed=false\n"; string(got) != want {
		t.Errorf("output file = %q, want %q", got, want)
	}
	if !strings.Contains(report.String(), "`fast`") {
		t.Errorf("report missing track: %s", report.String())
	}
}

func TestRunRequiresOutput(t *testing.T) {
	if err := run(strings.NewReader(""), &strings.Builder{}, ""); err == nil {
		t.Fatal("run with empty -output: want error, got nil")
	}
}
