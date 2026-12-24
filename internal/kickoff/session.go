package kickoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

// noFeedback is the prompt value when an agent runs without feedback.
const noFeedback = "(none)"

// mockupSession is the content of MockupsSession: the Claude session of the
// last finished round on the mockups, and the mockup files as that round left
// them (repo-relative path to hash).
type mockupSession struct {
	ID    string            `json:"session_id"`
	Files map[string]string `json:"files"`
}

// runMockupRound runs the mockup agent and returns the id of its session.
// Feedback on existing mockups continues the session of the last round; opts
// holds the full instructions, for a new session. Only a session that claude
// does not find is replaced by a new one: any other failure is returned, and
// the stored session stays for the next try.
func (r AgentRunner) runMockupRound(ctx context.Context, opts clauderun.RunOpts, feedback string) (string, error) {
	say := notices(ctx, r.Stdout)
	if feedback != noFeedback && mockupsVar(r.Layout) != mockupsNone {
		last, why := loadMockupSession(r.Layout)
		if last != nil {
			changed, err := last.changedFiles(r.Layout)
			if err != nil {
				return "", fmt.Errorf("compare the mockups with the last round: %w", err)
			}
			fmt.Fprintln(say, "It continues the Claude session of the last round.")
			round := opts
			round.Prompt, round.ResumeSession = continuedRound(feedback, changed), last.ID
			res, err := r.Claude.Run(ctx, round)
			switch {
			case err == nil:
				return sessionOf(res, last.ID), nil
			case !errors.Is(err, clauderun.ErrSessionNotFound):
				return "", fmt.Errorf("continue the Claude session of the last round: %w (if this keeps failing, `gh optivem kickoff --redo mockup` begins a new session)", err)
			}
			why = "The Claude session of the last round can't be continued: claude no longer has it on this computer."
		}
		fmt.Fprintf(say, "%s A new session starts with the full instructions and your feedback.\n", why)
	}
	// Dropped first: when the new session fails, the next round starts anew too.
	if err := dropMockupSession(r.Layout); err != nil {
		return "", err
	}
	opts.SessionID = uuid.NewString()
	res, err := r.Claude.Run(ctx, opts)
	if err != nil {
		return "", err
	}
	return sessionOf(res, opts.SessionID), nil
}

// sessionOf is the session a run reported, or the one it was asked to use.
func sessionOf(res clauderun.RunResult, asked string) string {
	if res.SessionID != "" {
		return res.SessionID
	}
	return asked
}

// continuedRound is the whole prompt of a round that continues a session. The
// agent has its instructions (ux-prototyper.md) from the session's first round.
func continuedRound(feedback string, changed []string) string {
	files := "None: every mockup file is as you left it."
	if len(changed) > 0 {
		files = "Read these again before you edit, and keep what was changed in them unless the feedback says otherwise:\n\n- " + strings.Join(changed, "\n- ")
	}
	return "The reviewer looked at the mockups and has new feedback. Apply it. All your earlier instructions still apply, also where you may write.\n\n" +
		"## Reviewer feedback\n\n" + strings.TrimSpace(feedback) + "\n\n" +
		"## Mockup files that changed since the end of your last round\n\n" + files + "\n"
}

// loadMockupSession reads the session of the last round. Without a usable one
// it returns nil and the reason, a sentence for the user.
func loadMockupSession(l Layout) (*mockupSession, string) {
	data, err := os.ReadFile(l.Abs(MockupsSession))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "There is no Claude session of an earlier round to continue on this computer."
	}
	var s mockupSession
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err == nil {
		err = uuid.Validate(s.ID)
	}
	if err != nil {
		return nil, fmt.Sprintf("The Claude session of the last round can't be continued: %s can't be read (%v).", MockupsSession, err)
	}
	return &s, ""
}

// keepMockupSession stores the session of a finished round. The round's work
// is done, so a failure to store is said and does not fail it.
func (r AgentRunner) keepMockupSession(ctx context.Context, id string) {
	if err := saveMockupSession(r.Layout, id); err != nil {
		fmt.Fprintf(notices(ctx, r.Stdout), "Warning: the Claude session of this round could not be stored, so the next round may start a new one: %v\n", err)
	}
}

func saveMockupSession(l Layout, id string) error {
	files, err := mockupHashes(l)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(mockupSession{ID: id, Files: files}, "", "  ")
	if err != nil {
		return err
	}
	path := l.Abs(MockupsSession)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// `init` ignores .gh-optivem/ in the repo's .gitignore; this keeps the
	// folder out of git where that line is missing, without changing the repo.
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		return err
	}
	return replaceFile(path, append(data, '\n'))
}

// dropMockupSession forgets the session, so the next round begins a new one.
func dropMockupSession(l Layout) error {
	if err := os.Remove(l.Abs(MockupsSession)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("forget the last Claude session: %w", err)
	}
	return nil
}

// mockupHashes maps every mockup file to a hash of its content. Like an
// approval, it ignores line endings.
func mockupHashes(l Layout) (map[string]string, error) {
	files, err := walkFiles(l.Abs(MockupsDir))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range files {
		rel, err := filepath.Rel(l.Root, f)
		if err != nil {
			return nil, err
		}
		if rel = filepath.ToSlash(rel); isSystemFile(rel) {
			continue
		}
		if out[rel], err = hashFiles(l, []string{f}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// changedFiles names the mockup files that are not as the last round left
// them, sorted.
func (s *mockupSession) changedFiles(l Layout) ([]string, error) {
	now, err := mockupHashes(l)
	if err != nil {
		return nil, err
	}
	var out []string
	for f, hash := range now {
		if s.Files[f] != hash {
			out = append(out, f)
		}
	}
	for f := range s.Files {
		if _, ok := now[f]; !ok {
			out = append(out, f+" (removed)")
		}
	}
	slices.Sort(out)
	return out, nil
}

type noticesKey struct{}

// withNotices gives the agent runner the flow's own output, which the review
// page shows too, for what the user must be told.
func withNotices(ctx context.Context, w io.Writer) context.Context {
	return context.WithValue(ctx, noticesKey{}, w)
}

// notices is the writer of withNotices, else fallback.
func notices(ctx context.Context, fallback io.Writer) io.Writer {
	if w, ok := ctx.Value(noticesKey{}).(io.Writer); ok && w != nil {
		return w
	}
	return fallback
}
