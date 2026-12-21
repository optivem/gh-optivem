package kickoff

import (
	"os"
	"path/filepath"
	"testing"
)

// A rewrite that fails after the folder is renumbered must not leave the
// rest of the renumbering undone: the re-run finishes it.
func TestRenumberGreetingSampleResumesAfterFailedRewrite(t *testing.T) {
	root := t.TempDir()
	for rel, c := range greeterSample {
		write(t, root, rel, c)
	}
	l := Layout{Root: root}

	// The index cannot be read as a file, so the rewrite fails.
	index := filepath.Join(root, "docs", "use-cases", "README.md")
	saved, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(index, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := renumberGreetingSample(l); err == nil {
		t.Fatal("the failed index rewrite must be reported")
	}

	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, saved, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := renumberGreetingSample(l); err != nil {
		t.Fatal(err)
	}
	assertFiles(t, root, greeterRenumbered)
}
