package kickoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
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

// States of a comment in MockupComments that the agent did not work on yet.
const (
	CommentNew     = "new"     // not sent
	CommentSending = "sending" // sent, and the round is not over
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
	// It is only written when needed, and at once: a check of what an agent
	// changed may be reading it.
	ignore := filepath.Join(dir, ".gitignore")
	if data, err := os.ReadFile(ignore); err == nil && string(data) == runDataIgnore {
		return nil
	}
	return replaceFile(ignore, []byte(runDataIgnore))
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

// RestoreMockupComments puts want (nil for no file) back when MockupComments
// holds something else after an agent ran, and moves what it holds to
// MockupCommentsAside. changed is true when it had to.
func RestoreMockupComments(l Layout, want []byte) (changed bool, err error) {
	data, err := ReadMockupComments(l)
	if err == nil && (data == nil) == (want == nil) && bytes.Equal(data, want) {
		return false, nil
	}
	// Moved, not read: it can be a link or a folder now.
	if err = makeRunDataDir(l); err == nil {
		err = os.RemoveAll(l.Abs(MockupCommentsAside))
	}
	if err == nil {
		err = os.Rename(l.Abs(MockupComments), l.Abs(MockupCommentsAside))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	if err == nil && want != nil {
		err = WriteMockupComments(l, want)
	}
	if err != nil {
		return true, fmt.Errorf("put back %s, which changed while the agent ran: %w", MockupComments, err)
	}
	return true, nil
}

type commentsGuardKey struct{}

// WithCommentsGuard gives the agent runner the review page's own check of
// MockupComments after a run. The page saves comments while the agent runs, so
// only the page can tell its own changes from others. guard puts the page's
// version back and returns true when something else changed the file.
func WithCommentsGuard(ctx context.Context, guard func() (changed bool, err error)) context.Context {
	return context.WithValue(ctx, commentsGuardKey{}, guard)
}

// guardComments returns the check of MockupComments to run after an agent.
// Without the review page, every change since now is the agent's.
func guardComments(ctx context.Context, l Layout) (func() (bool, error), error) {
	if guard, ok := ctx.Value(commentsGuardKey{}).(func() (bool, error)); ok {
		return guard, nil
	}
	before, err := ReadMockupComments(l)
	if err != nil {
		return nil, err
	}
	return func() (bool, error) { return RestoreMockupComments(l, before) }, nil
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

// unsentMockupComments counts the comments in MockupComments the agent did not
// work on.
func unsentMockupComments(l Layout) (int, error) {
	data, err := ReadMockupComments(l)
	if err != nil || data == nil {
		return 0, err
	}
	var f struct{ Comments []struct{ State string } }
	if err := json.Unmarshal(data, &f); err != nil {
		return 0, err
	}
	n := 0
	for _, c := range f.Comments {
		if c.State == CommentNew || c.State == CommentSending {
			n++
		}
	}
	return n, nil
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
