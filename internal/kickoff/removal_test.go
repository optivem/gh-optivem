package kickoff

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestRenumberGreetingSampleTargetErrors(t *testing.T) {
	setup := func(t *testing.T) Layout {
		root := t.TempDir()
		for rel, c := range greeterSample {
			write(t, root, rel, c)
		}
		return Layout{Root: root}
	}

	t.Run("the check fails", func(t *testing.T) {
		l := setup(t)
		cause := errors.New("permission denied")
		saved := sampleTargetExists
		sampleTargetExists = func(string) (bool, error) { return false, cause }
		defer func() { sampleTargetExists = saved }()

		err := renumberGreetingSample(l)
		if !errors.Is(err, cause) {
			t.Fatalf("want the cause wrapped, got %v", err)
		}
		if strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "check "+renumberedSampleFolder) {
			t.Fatalf("want the failed check named, got %v", err)
		}
	})

	t.Run("the folder exists", func(t *testing.T) {
		l := setup(t)
		if err := os.MkdirAll(l.Abs(l.UseCasesRel()+"/"+renumberedSampleFolder), 0o755); err != nil {
			t.Fatal(err)
		}
		err := renumberGreetingSample(l)
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("want an already-exists error, got %v", err)
		}
		if strings.Contains(err.Error(), "<nil>") {
			t.Fatalf("the error must not print a nil cause: %v", err)
		}
	})
}
