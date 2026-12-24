package kickoff

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
)

// LegacyDiagramFile is where the use case diagram lived before it moved into
// the use cases folder (Layout.DiagramFile).
const LegacyDiagramFile = "docs/use-cases.md"

// MigrateLegacyDiagram moves a use case diagram left at LegacyDiagramFile by an
// earlier kickoff run to Layout.DiagramFile, so a repo in the middle of kickoff
// keeps its diagram. It does nothing when the legacy file is absent, the new
// file already exists, or both paths are the same. The move uses `git mv` when
// the file is tracked, so the history follows it. A diagram approval that
// matched the file before the move is re-recorded for the new path (same
// content, so it stays approved). A one-line notice goes to out.
func MigrateLegacyDiagram(l Layout, out io.Writer) error {
	legacy, target := l.Abs(LegacyDiagramFile), l.Abs(l.DiagramFile())
	if filepath.Clean(legacy) == filepath.Clean(target) {
		return nil
	}
	if _, err := os.Stat(legacy); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(target); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	prog, err := LoadProgress(l)
	if err != nil {
		return err
	}
	legacyFP, err := hashFiles(l, []string{legacy})
	if err != nil {
		return fmt.Errorf("fingerprint %s: %w", LegacyDiagramFile, err)
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := moveFile(l.Root, LegacyDiagramFile, l.DiagramFile()); err != nil {
		return fmt.Errorf("move %s to %s: %w", LegacyDiagramFile, l.DiagramFile(), err)
	}

	if a, ok := prog.Approvals[string(PhaseDiagram)]; ok && a.Fingerprint == legacyFP {
		fp, err := Fingerprint(l, PhaseDiagram)
		if err != nil {
			return err
		}
		a.Fingerprint = fp
		prog.Approvals[string(PhaseDiagram)] = a
		if err := prog.Save(l); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "Moved the use case diagram from %s to %s (it now lives in the use cases folder).\n", LegacyDiagramFile, l.DiagramFile())
	return nil
}

// moveFile moves a repo-relative file with `git mv` when it is tracked in a
// git repository at root, else with os.Rename.
func moveFile(root, from, to string) error {
	check := exec.Command("git", "-C", root, "ls-files", "--error-unmatch", "--", from)
	if check.Run() == nil {
		if out, err := exec.Command("git", "-C", root, "mv", "--", from, to).CombinedOutput(); err != nil {
			return fmt.Errorf("git mv: %w: %s", err, out)
		}
		return nil
	}
	return os.Rename(filepath.Join(root, filepath.FromSlash(from)), filepath.Join(root, filepath.FromSlash(to)))
}
