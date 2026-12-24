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

// The largest replies and comments files kickoff reads, in bytes.
const (
	maxReplies  = 1 << 20
	maxComments = 128 << 20 // more than the review page can save
)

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
	data, err := readRegular(l, MockupReplies, maxReplies)
	if err != nil {
		return nil, err
	}
	return data, removeFile(l, MockupReplies)
}

func readRegular(l Layout, rel string, limit int64) ([]byte, error) {
	info, err := os.Lstat(l.Abs(rel))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is a link or not a file", rel)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", rel, limit)
	}
	return os.ReadFile(l.Abs(rel))
}

// ReadMockupComments returns the content of MockupComments, nil when there is
// no such file. It can come from a clone, so its content is not trusted.
func ReadMockupComments(l Layout) ([]byte, error) {
	data, err := readRegular(l, MockupComments, maxComments)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// WriteMockupComments replaces MockupComments at once.
func WriteMockupComments(l Layout, data []byte) error {
	return replaceFile(l.Abs(MockupComments), data)
}

// isMockupComments reports whether rel is MockupComments or the temporary file
// it is written to.
func isMockupComments(rel string) bool {
	return rel == MockupComments || strings.HasPrefix(rel, "."+MockupComments+"-")
}

// removeApprovedComments removes the comments on the mockups, which are
// approved now, and returns how to put them back.
func removeApprovedComments(l Layout) (undo func() error, err error) {
	data, err := ReadMockupComments(l)
	if err == nil {
		err = removeFile(l, MockupComments)
	}
	if err != nil {
		return nil, fmt.Errorf("remove the comments on the approved mockups: %w", err)
	}
	return func() error {
		if data == nil {
			return nil
		}
		return WriteMockupComments(l, data)
	}, nil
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
// unnoticed.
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
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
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
