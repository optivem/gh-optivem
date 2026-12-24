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

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

// The largest replies and chat files kickoff reads, in bytes.
const (
	maxReplies = 1 << 20
	maxChat    = 128 << 20 // more than the review page can save
)

// States of a message in ChatFile that the agent has not worked on, or not to
// the end.
const (
	MessageNew     = "new"     // kept, but the agent doesn't get it before the user sends it
	MessageQueued  = "queued"  // sent, and not read by the agent
	MessageSending = "sending" // the agent has it, and its run is not over
)

// Unsent reports whether a message in state still needs the user before the
// approval: the agent did not work on it, and the user did not stop or ignore
// it.
func Unsent(state string) bool {
	return state == MessageNew || state == MessageQueued || state == MessageSending
}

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

// PrepareReplies makes the place for the agent's replies to the user's
// messages, and removes the replies of an earlier round: they must never be
// taken for the ones of the next.
func PrepareReplies(l Layout) error {
	if err := removeFile(l, AgentReplies); err != nil {
		return fmt.Errorf("remove the replies of the last round: %w", err)
	}
	return makeRunDataDir(l)
}

// ReadReplies returns what the agent wrote to AgentReplies and removes the
// file. A missing file is an fs.ErrNotExist error.
func ReadReplies(l Layout) ([]byte, error) {
	data, err := readRegular(l, AgentReplies, maxReplies)
	if err != nil {
		return nil, err
	}
	return data, removeFile(l, AgentReplies)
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

// ReadChat returns the content of ChatFile, nil when there is
// no such file. It can come from a clone, so its content is not trusted.
func ReadChat(l Layout) ([]byte, error) {
	data, err := readRegular(l, ChatFile, maxChat)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// WriteChat replaces ChatFile at once.
func WriteChat(l Layout, data []byte) error {
	return replaceFile(l.Abs(ChatFile), data)
}

// RestoreChat puts want (nil for no file) back when ChatFile
// holds something else after an agent ran, and moves what it holds to
// ChatAside. changed is true when it had to.
func RestoreChat(l Layout, want []byte) (changed bool, err error) {
	data, err := ReadChat(l)
	if err == nil && (data == nil) == (want == nil) && bytes.Equal(data, want) {
		return false, nil
	}
	// Moved, not read: it can be a link or a folder now.
	if err = makeRunDataDir(l); err == nil {
		err = os.RemoveAll(l.Abs(ChatAside))
	}
	if err == nil {
		err = os.Rename(l.Abs(ChatFile), l.Abs(ChatAside))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	if err == nil && want != nil {
		err = WriteChat(l, want)
	}
	if err != nil {
		return true, fmt.Errorf("put back %s, which changed while the agent ran: %w", ChatFile, err)
	}
	return true, nil
}

type inputKey struct{}

// WithInput gives the agent runner somebody who sends messages while the agent
// works: the chat of the review page.
func WithInput(ctx context.Context, in clauderun.Input) context.Context {
	return context.WithValue(ctx, inputKey{}, in)
}

// InputOf returns the input of WithInput, nil without one.
func InputOf(ctx context.Context) clauderun.Input {
	in, _ := ctx.Value(inputKey{}).(clauderun.Input)
	return in
}

type chatGuardKey struct{}

// WithChatGuard gives the agent runner the review page's own check of
// ChatFile after a run. The page saves messages while the agent runs, so
// only the page can tell its own changes from others. guard puts the page's
// version back and returns true when something else changed the file.
func WithChatGuard(ctx context.Context, guard func() (changed bool, err error)) context.Context {
	return context.WithValue(ctx, chatGuardKey{}, guard)
}

// guardChat returns the check of ChatFile to run after an agent.
// Without the review page, every change since now is the agent's.
func guardChat(ctx context.Context, l Layout) (func() (bool, error), error) {
	if guard, ok := ctx.Value(chatGuardKey{}).(func() (bool, error)); ok {
		return guard, nil
	}
	before, err := ReadChat(l)
	if err != nil {
		return nil, err
	}
	return func() (bool, error) { return RestoreChat(l, before) }, nil
}

// isChatFile reports whether rel is ChatFile or the temporary file
// it is written to.
func isChatFile(rel string) bool {
	return rel == ChatFile || strings.HasPrefix(rel, "."+ChatFile+"-")
}

// chatWithout returns ChatFile as it is now and without the messages about ph:
// rest is nil when the approval of ph leaves none.
func chatWithout(l Layout, ph Phase) (data, rest []byte, err error) {
	if data, err = ReadChat(l); err != nil || data == nil {
		return nil, nil, err
	}
	var f struct {
		Next     int               `json:"next"`
		Messages []json.RawMessage `json:"messages"`
	}
	unreadable := func(err error) error {
		return fmt.Errorf("read the messages to the agent: %w (repair %s, or delete it to go on without them)", err, ChatFile)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, nil, unreadable(err)
	}
	var kept []json.RawMessage
	for _, raw := range f.Messages {
		var m struct{ Step Phase }
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, nil, unreadable(err)
		}
		if m.Step != ph {
			kept = append(kept, raw)
		}
	}
	switch len(kept) {
	case 0:
		return data, nil, nil
	case len(f.Messages):
		return data, data, nil
	}
	f.Messages = kept
	if rest, err = json.MarshalIndent(f, "", "  "); err != nil {
		return nil, nil, err
	}
	return data, append(rest, '\n'), nil
}

// removeApprovedChat removes the messages about the step ph, which is approved
// now, and returns how to put them back. The other step's messages stay.
func removeApprovedChat(l Layout, ph Phase) (undo func() error, err error) {
	data, rest, err := chatWithout(l, ph)
	switch {
	case err != nil:
	case rest == nil:
		err = removeFile(l, ChatFile)
	case !bytes.Equal(rest, data):
		err = WriteChat(l, rest)
	}
	if err != nil {
		return nil, fmt.Errorf("remove the chat about the approved step: %w", err)
	}
	return func() error {
		if data == nil {
			return nil
		}
		return WriteChat(l, data)
	}, nil
}

// dropChat forgets the messages and the replies to them, because they are
// about a prototype that was replaced.
func dropChat(l Layout) error {
	if err := errors.Join(removeFile(l, ChatFile), removeFile(l, AgentReplies)); err != nil {
		return fmt.Errorf("forget the chat about the old prototype: %w", err)
	}
	return nil
}

// unsentMessages counts the messages in ChatFile that are Unsent.
func unsentMessages(l Layout) (int, error) {
	data, err := ReadChat(l)
	if err != nil || data == nil {
		return 0, err
	}
	var f struct{ Messages []struct{ State string } }
	if err := json.Unmarshal(data, &f); err != nil {
		return 0, err
	}
	n := 0
	for _, c := range f.Messages {
		if Unsent(c.State) {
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
