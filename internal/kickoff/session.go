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

// prototypeSession is the content of PrototypeSession: the Claude session of the
// last finished round on the prototype, and the prototype files as that round left
// them (repo-relative path to hash), with the description it worked from.
type prototypeSession struct {
	ID      string            `json:"session_id"`
	UseCase string            `json:"use_case,omitempty"` // whose mockup it made; "" is the full prototype
	Files   map[string]string `json:"files"`
	Product string            `json:"product"`
}

// runPrototypeRound runs the prototype agent and returns the id of its session.
// Feedback on existing prototype continues the session of the last round; opts
// holds the full instructions, for a new session. Only a session that claude
// does not find is replaced by a new one: any other failure is returned, and
// the stored session stays for the next try. useCase is the one whose mockup it
// is, "" for the full prototype.
func (r AgentRunner) runPrototypeRound(ctx context.Context, opts clauderun.RunOpts, feedback, useCase string) (string, error) {
	say := notices(ctx, r.Stdout)
	toFix := ""
	if prototypeVar(r.Layout) != prototypeNone {
		var err error
		if toFix, err = routesToFix(r.Layout); err != nil {
			return "", err
		}
	}
	opts.Prompt += toFix
	if feedback != noFeedback && prototypeVar(r.Layout) != prototypeNone {
		last, why := loadPrototypeSession(r.Layout, useCase)
		if last != nil {
			changed, err := last.changedFiles(r.Layout)
			if err != nil {
				return "", fmt.Errorf("compare the prototype with the last round: %w", err)
			}
			product, err := productHash(r.Layout)
			if err != nil {
				return "", fmt.Errorf("compare %s with the last round: %w", ProductFile, err)
			}
			fmt.Fprintln(say, "It continues the Claude session of the last round.")
			round := opts
			round.Prompt, round.ResumeSession = continuedRound(feedback, changed, product != last.Product)+toFix, last.ID
			res, err := r.Claude.Run(ctx, round)
			switch {
			case err == nil:
				return sessionOf(res, last.ID), nil
			case !errors.Is(err, clauderun.ErrSessionNotFound):
				return "", fmt.Errorf("continue the Claude session of the last round: %w (if this keeps failing, `gh optivem kickoff --redo prototype` begins a new session)", err)
			}
			why = "The Claude session of the last round can't be continued: claude no longer has it on this computer."
		}
		fmt.Fprintf(say, "%s A new session starts with the full instructions and your feedback.\n", why)
	}
	// Dropped first: when the new session fails, the next round starts anew too.
	if err := dropPrototypeSession(r.Layout); err != nil {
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
func continuedRound(feedback string, changed []string, productChanged bool) string {
	files := "None: every prototype file is as you left it."
	if len(changed) > 0 {
		files = "Read these again before you edit, and keep what was changed in them unless the feedback says otherwise:\n\n- " + strings.Join(changed, "\n- ")
	}
	if productChanged {
		files += "\n\n## The product description changed\n\n" + ProductFile + " changed since you last read it. Read it again, and bring the prototype in line with it."
	}
	return "The reviewer looked at the prototype and has new feedback. Apply it. All your earlier instructions still apply, also where you may write.\n\n" +
		"Read the system context and the list of use cases again first: the users, external systems and use cases can be others now.\n\n" +
		"## Reviewer feedback\n\n" + strings.TrimSpace(feedback) + "\n\n" +
		"## Prototype files that changed since the end of your last round\n\n" + files + "\n"
}

// loadPrototypeSession reads the session of the last round. Without a usable one
// it returns nil and the reason, a sentence for the user. The instructions of a
// session are about one use case or about the full prototype.
func loadPrototypeSession(l Layout, useCase string) (*prototypeSession, string) {
	data, err := os.ReadFile(l.Abs(PrototypeSession))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "There is no Claude session of an earlier round to continue on this computer."
	}
	var s prototypeSession
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err == nil {
		err = uuid.Validate(s.ID)
	}
	if err != nil {
		return nil, fmt.Sprintf("The Claude session of the last round can't be continued: %s can't be read (%v).", PrototypeSession, err)
	}
	if s.UseCase != useCase {
		return nil, "The last round on the prototype was not about this, so its Claude session is not continued."
	}
	return &s, ""
}

// keepPrototypeSession stores the session of a finished round. The round's work
// is done, so a failure to store is said and does not fail it.
func (r AgentRunner) keepPrototypeSession(ctx context.Context, id, useCase string) {
	if err := savePrototypeSession(r.Layout, id, useCase); err != nil {
		fmt.Fprintf(notices(ctx, r.Stdout), "Warning: the Claude session of this round could not be stored, so the next round may start a new one: %v\n", err)
	}
}

func savePrototypeSession(l Layout, id, useCase string) error {
	files, err := prototypeHashes(l)
	if err != nil {
		return err
	}
	product, err := productHash(l)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(prototypeSession{ID: id, UseCase: useCase, Files: files, Product: product}, "", "  ")
	if err != nil {
		return err
	}
	return WriteRunData(l, PrototypeSession, append(data, '\n'))
}

// dropPrototypeSession forgets the session, so the next round begins a new one.
func dropPrototypeSession(l Layout) error {
	if err := os.Remove(l.Abs(PrototypeSession)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("forget the last Claude session: %w", err)
	}
	return nil
}

// prototypeHashes maps every prototype file to a hash of its content. Like an
// approval, it ignores line endings.
func prototypeHashes(l Layout) (map[string]string, error) {
	files, err := walkFiles(l.Abs(PrototypeDir))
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

// productHash is the hash of the description. Like an approval, it ignores line
// endings.
func productHash(l Layout) (string, error) {
	return hashFiles(l, []string{l.Abs(ProductFile)})
}

// changedFiles names the prototype files that are not as the last round left
// them, sorted.
func (s *prototypeSession) changedFiles(l Layout) ([]string, error) {
	now, err := prototypeHashes(l)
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
