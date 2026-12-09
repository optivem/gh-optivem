package kickoff

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// approveLegacyDiagram writes a diagram at the legacy path and records an
// approval with the fingerprint an earlier build stored for it.
func approveLegacyDiagram(t *testing.T, l Layout) {
	t.Helper()
	write(t, l.Root, LegacyDiagramFile, "diagram\n")
	fp, err := hashFiles(l, []string{l.Abs(LegacyDiagramFile)})
	if err != nil {
		t.Fatal(err)
	}
	prog := &Progress{Approvals: map[string]Approval{string(PhaseDiagram): {By: "ann", At: "2026-12-01T00:00:00Z", Fingerprint: fp}}}
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
}

func assertMigrated(t *testing.T, l Layout, out string) {
	t.Helper()
	if _, err := os.Stat(l.Abs(LegacyDiagramFile)); !os.IsNotExist(err) {
		t.Fatalf("legacy diagram must be moved, stat err = %v", err)
	}
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if err != nil || string(data) != "diagram\n" {
		t.Fatalf("diagram at %s = %q, %v", l.DiagramFile(), data, err)
	}
	prog, err := LoadProgress(l)
	if err != nil {
		t.Fatal(err)
	}
	ok, detail, err := approvedCurrent(l, prog, PhaseDiagram)
	if err != nil || !ok {
		t.Fatalf("diagram approval lost after the move: %v %q %v", ok, detail, err)
	}
	if prog.Approvals[string(PhaseDiagram)].By != "ann" {
		t.Errorf("approval author changed: %+v", prog.Approvals)
	}
	if !strings.Contains(out, "Moved the use case diagram") {
		t.Errorf("notice = %q", out)
	}
}

func TestMigrateLegacyDiagramKeepsApproval(t *testing.T) {
	l := Layout{Root: t.TempDir(), UseCases: "docs/shared/specs/use-cases"}
	approveLegacyDiagram(t, l)
	var out bytes.Buffer
	if err := MigrateLegacyDiagram(l, &out); err != nil {
		t.Fatal(err)
	}
	assertMigrated(t, l, out.String())

	// A second run is a no-op.
	out.Reset()
	if err := MigrateLegacyDiagram(l, &out); err != nil || out.Len() != 0 {
		t.Fatalf("second run: %v, %q", err, out.String())
	}
}

func TestMigrateLegacyDiagramUsesGitMvWhenTracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	l := Layout{Root: t.TempDir()}
	approveLegacyDiagram(t, l)
	for _, args := range [][]string{{"init", "-q"}, {"add", LegacyDiagramFile}} {
		if out, err := exec.Command("git", append([]string{"-C", l.Root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	var out bytes.Buffer
	if err := MigrateLegacyDiagram(l, &out); err != nil {
		t.Fatal(err)
	}
	assertMigrated(t, l, out.String())
	staged, err := exec.Command("git", "-C", l.Root, "diff", "--cached", "--name-status").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(staged), "docs/use-cases/use-cases.md") || strings.Contains(string(staged), "A\tdocs/use-cases.md") {
		t.Errorf("want the move staged by git mv, got %q", staged)
	}
}

func TestMigrateLegacyDiagramLeavesExistingTarget(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, LegacyDiagramFile, "old")
	write(t, l.Root, l.DiagramFile(), "new")
	var out bytes.Buffer
	if err := MigrateLegacyDiagram(l, &out); err != nil || out.Len() != 0 {
		t.Fatalf("%v, %q", err, out.String())
	}
	if data, _ := os.ReadFile(l.Abs(l.DiagramFile())); string(data) != "new" {
		t.Errorf("existing diagram overwritten: %q", data)
	}
}

func TestMigrateLegacyPrototypeKeepsApproval(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	write(t, root, "docs/prototype/index.html", "<a>")
	fp, err := hashFiles(l, []string{l.Abs("docs/prototype/index.html")})
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, ProgressFile, "approvals:\n  prototype:\n    by: me\n    at: now\n    fingerprint: "+fp+"\n")
	var out bytes.Buffer
	if err := MigrateLegacyPrototype(l, &out); err != nil {
		t.Fatal(err)
	}
	if fileExistsT(l.Abs("docs/prototype/index.html")) || !fileExistsT(l.Abs("docs/mockups/index.html")) {
		t.Fatal("index.html was not moved")
	}
	prog, err := LoadProgress(l)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, _ := approvedCurrent(l, prog, PhaseMockup); !ok {
		t.Fatal("approval not kept after the move")
	}
	if _, err := ParseRedoPhase("prototype"); err != nil {
		t.Fatalf("--redo prototype alias: %v", err)
	}
	out.Reset()
	if err := MigrateLegacyPrototype(l, &out); err != nil || out.Len() != 0 {
		t.Fatalf("second run: err=%v out=%q", err, out.String())
	}
}

func fileExistsT(p string) bool { _, err := os.Stat(p); return err == nil }
