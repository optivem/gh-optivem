package kickoff

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// LegacyPrototypeDir is where the generated mockups lived before the phase was
// renamed from prototype to mockup.
const LegacyPrototypeDir = "docs/prototype"

// MigrateLegacyPrototype moves the files of LegacyPrototypeDir into MockupsDir,
// so a repo in the middle of kickoff keeps its generated mockups. A file whose
// target already exists stays where it is and is named in the notice. The move
// uses `git mv` for tracked files. A mockup approval that matched the old
// folder is re-recorded for the new content (it was approved, so it stays
// approved). A one-line notice goes to out; nothing is printed when there is
// nothing to migrate.
func MigrateLegacyPrototype(l Layout, out io.Writer) error {
	files, err := walkFiles(l.Abs(LegacyPrototypeDir))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	prog, err := LoadProgress(l)
	if err != nil {
		return err
	}
	legacyFP, err := hashFiles(l, append([]string(nil), files...))
	if err != nil {
		return fmt.Errorf("fingerprint %s: %w", LegacyPrototypeDir, err)
	}
	var left []string
	for _, f := range files {
		rel, err := filepath.Rel(l.Abs(LegacyPrototypeDir), f)
		if err != nil {
			return err
		}
		from := LegacyPrototypeDir + "/" + filepath.ToSlash(rel)
		to := MockupsDir + "/" + filepath.ToSlash(rel)
		if _, err := os.Stat(l.Abs(to)); err == nil {
			left = append(left, from)
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(l.Abs(to)), 0o755); err != nil {
			return err
		}
		if err := moveFile(l.Root, from, to); err != nil {
			return fmt.Errorf("move %s to %s: %w", from, to, err)
		}
	}
	// Moved output is generated output, so the phase is not regenerated.
	prog.MockupGenerated = true
	if a, ok := prog.Approvals[string(PhaseMockup)]; ok && a.Fingerprint == legacyFP && len(left) == 0 {
		fp, err := Fingerprint(l, PhaseMockup)
		if err != nil {
			return err
		}
		a.Fingerprint = fp
		prog.Approvals[string(PhaseMockup)] = a
	}
	if err := prog.Save(l); err != nil {
		return err
	}
	fmt.Fprintf(out, "Moved the mockups from %s to %s (the phase is now called mockup).\n", LegacyPrototypeDir, MockupsDir)
	if len(left) > 0 {
		fmt.Fprintf(out, "Left in place because the target exists: %s\n", strings.Join(left, ", "))
	}
	return nil
}
