package humansession

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// The design review (optivem/gh-optivem#557). The design note lives on the
// ticket. While a person reviews it, it is a file in the checkout, the ADR it
// becomes: approve writes the note back to the ticket and commits and pushes
// the ADR; not finished writes the note back and takes the file away.

// adrDir holds the approved designs.
const adrDir = "docs/adr"

const (
	adrProposed = "Status: proposed"
	adrAccepted = "Status: accepted"
)

var (
	notSlugRE   = regexp.MustCompile(`[^a-z0-9]+`)
	adrStatusRE = regexp.MustCompile(`(?m)^Status: .*$`)
	topHeadRE   = regexp.MustCompile(`(?m)^#[ \t]`)
)

func issueOf(t orchestrate.Ticket) tracker.Issue {
	return tracker.Issue{ID: t.ID, Title: t.Title, Handle: t.Handle}
}

// adrPath is the ticket's ADR, repo-relative: docs/adr/<ticket>-<title>.md.
func adrPath(t orchestrate.Ticket) string {
	slug := strings.Trim(notSlugRE.ReplaceAllString(strings.ToLower(t.Title), "-"), "-")
	if len(slug) > 60 {
		slug = strings.Trim(slug[:60], "-")
	}
	name := t.ID
	if slug != "" {
		name += "-" + slug
	}
	return adrDir + "/" + name + ".md"
}

// formatADR is the ADR of the ticket's design note.
func formatADR(t orchestrate.Ticket, note string) string {
	title := t.Title
	if title == "" {
		title = "Design"
	}
	return fmt.Sprintf("# %s (#%s)\n\n%s\n\n%s\n", title, t.ID, adrProposed, strings.TrimSpace(tracker.PromoteHeadings(note)))
}

// noteOf is the design note of an ADR, as the ticket has it: everything from
// its first section on.
func noteOf(adr string) string {
	adr = strings.ReplaceAll(adr, "\r\n", "\n")
	i := strings.Index(adr, "\n## ")
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(tracker.DemoteHeadings(adr[i+1:]))
}

// prepareDesign writes the ticket's design note as its ADR, the one file the
// review may change. A file a stopped session left with changes is kept.
func (w *RealWork) prepareDesign(ctx context.Context, r Review, t orchestrate.Ticket) (*orchestrate.Job, error) {
	path := adrPath(t)
	job := &orchestrate.Job{Setting: orchestrate.Setting{Agent: r.Agent}, Ticket: t, Attempt: 1, Attempts: 1, MayChange: []string{path},
		Outputs: map[string][]string{}, Values: map[string]string{valueTicketStatus: r.Held}}
	tests, err := disabledtests.FindInDirs(w.testDirs(), disabledtests.Reason(t.ID))
	if err != nil {
		return nil, err
	}
	job.Values[orchestrate.OutputTestNames] = strings.Join(disabledtests.Names(tests), ",")
	changed, err := w.changed(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(changed, path) {
		return job, nil
	}
	body, err := w.tracker.ReadBody(ctx, issueOf(t))
	if err != nil {
		return nil, fmt.Errorf("read the design note of %s: %w", t.Ref(), err)
	}
	note, _ := tracker.DesignNote(body)
	if note == "" {
		note = tracker.NewDesignNote(nil)
	}
	file := w.file(path)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	return job, os.WriteFile(file, []byte(formatADR(t, note)), 0o644)
}

func (w *RealWork) file(path string) string {
	return filepath.Join(w.dir, filepath.FromSlash(path))
}

// approveDesign checks the note is complete, writes it to the ticket, commits
// and pushes the ADR and only then marks the note approved: a push that failed
// leaves the design to be approved again.
func (w *RealWork) approveDesign(ctx context.Context, r Review, job *orchestrate.Job) error {
	path := job.MayChange[0]
	raw, err := os.ReadFile(w.file(path))
	if errors.Is(err, os.ErrNotExist) {
		return orchestrate.Fail(CheckDesignNote, "the design note "+path+" is gone")
	}
	if err != nil {
		return err
	}
	note := noteOf(string(raw))
	checks := map[string]orchestrate.Step{CheckDesignNote: func(context.Context, *orchestrate.Job) error { return checkDesignNote(path, note) }}
	if err := w.run(ctx, checks, r.Checks, job); err != nil {
		return err
	}
	accepted := adrStatusRE.ReplaceAllLiteralString(string(raw), adrAccepted+" ("+time.Now().Format("2006-01-02")+")")
	if err := os.WriteFile(w.file(path), []byte(accepted), 0o644); err != nil {
		return err
	}
	if err := w.writeNote(ctx, job.Ticket, note, ""); err != nil {
		return err
	}
	changed, err := w.changed(ctx)
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		// Also after a commit whose push failed: what changed since is
		// committed too.
		delete(job.Values, valuePendingPush)
	}
	if len(changed) > 0 || job.Values[valuePendingPush] != "" {
		if err := w.succeed(ctx, r, job); err != nil {
			return err
		}
	}
	return w.writeNote(ctx, job.Ticket, note, path)
}

func checkDesignNote(path, note string) error {
	if missing := tracker.MissingDesignParts(note); len(missing) > 0 {
		return orchestrate.Fail(CheckDesignNote, fmt.Sprintf("the design note %s says nothing under: %s", path, strings.Join(missing, ", ")))
	}
	if topHeadRE.MatchString(note) {
		return orchestrate.Fail(CheckDesignNote, "the design note "+path+" has a second line that starts with a single #: use ## or deeper")
	}
	return nil
}

// writeNote writes the design note to the ticket, approved as the ADR adr
// unless that is "".
func (w *RealWork) writeNote(ctx context.Context, t orchestrate.Ticket, note, adr string) error {
	body, err := w.tracker.ReadBody(ctx, issueOf(t))
	if err != nil {
		return fmt.Errorf("read the design note of %s: %w", t.Ref(), err)
	}
	updated := tracker.SetDesignNote(body, note, adr)
	if updated == body {
		return nil
	}
	if err := w.tracker.WriteBody(ctx, issueOf(t), updated); err != nil {
		return fmt.Errorf("write the design note of %s: %w", t.Ref(), err)
	}
	return nil
}

// keepDesign writes the unfinished note back to the ticket and takes its file
// out of the checkout; anything else that changed is parked as for the other
// reviews.
func (w *RealWork) keepDesign(ctx context.Context, job *orchestrate.Job) (string, error) {
	path := job.MayChange[0]
	raw, err := os.ReadFile(w.file(path))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	kept := ""
	if note := noteOf(string(raw)); note != "" {
		if err := w.writeNote(ctx, job.Ticket, note, ""); err != nil {
			return "", err
		}
		kept = "in the ticket's Design Note section"
	} else if strings.TrimSpace(string(raw)) != "" {
		return "", fmt.Errorf("the design note %s has no ## section, so it cannot be kept on the ticket: fix the file by hand", path)
	}
	if job.Values[valuePendingPush] != "" {
		// A commit whose push failed is undone: its text is on the ticket.
		if _, err := w.git(ctx, "reset", "--mixed", "-q", job.Values[orchestrate.ValueCommitBase]); err != nil {
			return "", err
		}
		delete(job.Values, valuePendingPush)
		delete(job.Values, orchestrate.ValueCommitted)
		delete(job.Values, orchestrate.ValueCommitBase)
	}
	tracked, err := w.git(ctx, "ls-files", "--", path)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(tracked) != "" {
		if _, err := w.git(ctx, "checkout", "HEAD", "--", path); err != nil {
			return "", err
		}
	} else if err := os.Remove(w.file(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parked, err := w.park(ctx, job)
	if err != nil {
		return "", err
	}
	if kept != "" && parked != "" {
		return kept + ", the other changed files " + parked, nil
	}
	return kept + parked, nil
}
