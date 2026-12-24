package kickoff

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// maxReplies is the largest replies file kickoff reads, in bytes.
const maxReplies = 1 << 20

// WriteRunData replaces a file of the kickoff run-data folder at once, so a
// failed write leaves the old one as it was.
func WriteRunData(l Layout, rel string, data []byte) error {
	if err := makeRunDataDir(l); err != nil {
		return err
	}
	return replaceFile(l.Abs(rel), data)
}

func makeRunDataDir(l Layout) error {
	dir := l.Abs(runDataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// `init` ignores .gh-optivem/ in the repo's .gitignore; this keeps the
	// folder out of git where that line is missing, without changing the repo.
	return os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(runDataIgnore), 0o644)
}

// PrepareReplies makes the place for the agent's replies to the comments on
// the mockups, and removes the replies of an earlier round: they must never be
// taken for the ones of the next.
func PrepareReplies(l Layout) error {
	if err := removeFile(l, MockupReplies); err != nil {
		return fmt.Errorf("remove the replies of the last round: %w", err)
	}
	return makeRunDataDir(l)
}

// ReadReplies returns what the agent wrote to MockupReplies and removes the
// file. A missing file is an fs.ErrNotExist error.
func ReadReplies(l Layout) ([]byte, error) {
	path := l.Abs(MockupReplies)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is a link or not a file", MockupReplies)
	}
	if info.Size() > maxReplies {
		return nil, fmt.Errorf("%s is larger than %d bytes", MockupReplies, maxReplies)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return data, removeFile(l, MockupReplies)
}

// dropMockupComments forgets the comments on the mockups and the replies to
// them, because they are about mockups that were replaced.
func dropMockupComments(l Layout) error {
	if err := errors.Join(removeFile(l, MockupComments), removeFile(l, MockupReplies)); err != nil {
		return fmt.Errorf("forget the comments on the old mockups: %w", err)
	}
	return nil
}

func removeFile(l Layout, rel string) error {
	if err := os.Remove(l.Abs(rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// addRunData replaces what git says about the run-data folder in snap with
// the folder itself: git ignores it, so an agent's change there would go
// unnoticed. MockupComments is left out: the review page saves comments while
// the agent runs, and saves its own copy again after the run.
func addRunData(root string, snap map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for p, sum := range snap {
		if !strings.HasPrefix(p, runDataDir+"/") {
			out[p] = sum
		}
	}
	files, err := walkFiles(filepath.Join(root, filepath.FromSlash(runDataDir)))
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", runDataDir, err)
	}
	comments := strings.TrimPrefix(MockupComments, runDataDir+"/")
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
		if name := strings.TrimPrefix(rel, runDataDir+"/"); name == comments || strings.HasPrefix(name, "."+comments+"-") {
			continue
		}
		info, err := os.Lstat(f)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() { // a link: its target is not run data
			out[rel] = info.Mode().String()
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if rel == runDataDir+"/.gitignore" && string(data) == runDataIgnore {
			continue // kickoff's own
		}
		out[rel] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	return out, nil
}
