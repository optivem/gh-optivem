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
// becomes. An agent drafts its empty parts before the review opens
// (draft.go); only the person approves it: approve writes the note back to the
// ticket and commits and pushes the ADR; not finished writes the note back and
// takes the file away.

// adrDir holds the approved designs.
const adrDir = "docs/adr"

const (
	adrProposed = "Status: proposed"
	adrAccepted = "Status: accepted"
)

var (
	notSlugRE = regexp.MustCompile(`[^a-z0-9]+`)
	// adrStatusRE matches the first status line this file writes, no other
	// line that starts with "Status:".
	adrStatusRE = regexp.MustCompile(`(?m)^Status: (proposed|accepted \([0-9-]+\))[ \t]*$`)
	// topHeadRE matches a single-# line, which would end the ticket's section.
	topHeadRE = regexp.MustCompile(`(?m)^([ \t]*)#([^#\n]|$)`)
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

// adrTitle is the title line of the ticket's ADR.
func adrTitle(t orchestrate.Ticket) string {
	title := t.Title
	if title == "" {
		title = "Design"
	}
	return fmt.Sprintf("# %s (#%s)", title, t.ID)
}

// formatADR is an ADR: its title line, its status line, then its text.
func formatADR(title, status, text string) string {
	return title + "\n\n" + status + "\n\n" + strings.TrimSpace(text) + "\n"
}

// splitADR returns an ADR's title line ("" when it was removed) and everything
// after its title and status line, so no text a person wrote is dropped.
func splitADR(adr string) (title, text string) {
	text = strings.TrimSpace(strings.ReplaceAll(adr, "\r\n", "\n"))
	if strings.HasPrefix(text, "# ") {
		title, text, _ = strings.Cut(text, "\n")
	}
	if loc := adrStatusRE.FindStringIndex(text); loc != nil {
		text = text[:loc[0]] + strings.TrimLeft(text[loc[1]:], "\n")
	}
	return title, strings.TrimSpace(text)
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
	if note, err = w.draftDesign(ctx, t, body, note, job.Values[orchestrate.OutputTestNames]); err != nil {
		return nil, err
	}
	file := w.file(path)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	return job, os.WriteFile(file, []byte(formatADR(adrTitle(t), adrProposed, tracker.PromoteHeadings(note))), 0o644)
}

func (w *RealWork) file(path string) string {
	return filepath.Join(w.dir, filepath.FromSlash(path))
}

// approveDesign checks the note is complete, writes it to the ticket, commits
// and pushes the ADR and marks the note approved only once git shows the ADR on
// trunk: a commit an earlier session could not push is pushed now, and a push
// that fails leaves the design to be approved again.
func (w *RealWork) approveDesign(ctx context.Context, r Review, job *orchestrate.Job) error {
	path := job.MayChange[0]
	raw, err := os.ReadFile(w.file(path))
	if errors.Is(err, os.ErrNotExist) {
		return orchestrate.Fail(CheckDesignNote, "the design note "+path+" is gone")
	}
	if err != nil {
		return err
	}
	title, text := splitADR(string(raw))
	note := tracker.DemoteHeadings(text)
	checks := map[string]orchestrate.Step{CheckDesignNote: func(context.Context, *orchestrate.Job) error { return checkDesignNote(path, note) }}
	if err := w.run(ctx, checks, r.Checks, job); err != nil {
		return err
	}
	if title == "" {
		title = adrTitle(job.Ticket)
	}
	accepted := formatADR(title, adrAccepted+" ("+time.Now().Format("2006-01-02")+")", text)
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
		if err := w.run(ctx, w.deps.Actions, []string{orchestrate.ActionCommit}, job); err != nil {
			return err
		}
	}
	remote, err := w.fetchTrunk(ctx)
	if err != nil {
		return notOnTrunk(path, err)
	}
	if !w.onTrunk(ctx, remote, path) {
		if err := w.run(ctx, w.deps.Actions, []string{orchestrate.ActionPush}, job); err != nil {
			return notOnTrunk(path, err)
		}
		if !w.onTrunk(ctx, remote, path) {
			return notOnTrunk(path, errors.New(remote+" does not have it after the push"))
		}
	}
	return w.writeNote(ctx, job.Ticket, note, path)
}

func notOnTrunk(path string, err error) error {
	return fmt.Errorf("the design is not approved: %s is committed here but could not be pushed to trunk; approve again to retry: %w", path, err)
}

// fetchTrunk fetches trunk and returns its remote branch ("origin/main").
func (w *RealWork) fetchTrunk(ctx context.Context) (string, error) {
	out, err := w.git(ctx, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", fmt.Errorf("find the default branch (run `git remote set-head origin --auto`): %w", err)
	}
	remote := strings.TrimSpace(out)
	_, err = w.git(ctx, "fetch", "origin", "+refs/heads/"+strings.TrimPrefix(remote, "origin/")+":refs/remotes/"+remote)
	return remote, err
}

// onTrunk tells whether remote holds the file as HEAD has it.
func (w *RealWork) onTrunk(ctx context.Context, remote, path string) bool {
	here, err := w.git(ctx, "rev-parse", "HEAD:"+path)
	if err != nil {
		return false
	}
	there, err := w.git(ctx, "rev-parse", remote+":"+path)
	return err == nil && here == there
}

// undoUnpushed undoes the ticket's design commits on top of HEAD that never
// reached trunk, whichever session made them: their text is on the ticket.
func (w *RealWork) undoUnpushed(ctx context.Context, t orchestrate.Ticket) error {
	out, err := w.git(ctx, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return err
	}
	log, err := w.git(ctx, "log", "--format=%s", strings.TrimSpace(out)+"..HEAD")
	if err != nil {
		return err
	}
	n, subject := 0, "Design for #"+t.ID
	for _, s := range strings.Split(strings.TrimSpace(log), "\n") {
		if s != subject && !strings.HasPrefix(s, subject+" ") {
			break
		}
		n++
	}
	if n == 0 {
		return nil
	}
	_, err = w.git(ctx, "reset", "--mixed", "-q", fmt.Sprintf("HEAD~%d", n))
	return err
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
	if _, text := splitADR(string(raw)); text != "" {
		// A single-# line would end the ticket's section early.
		note := topHeadRE.ReplaceAllString(tracker.DemoteHeadings(text), "$1###$2")
		if err := w.writeNote(ctx, job.Ticket, note, ""); err != nil {
			return "", err
		}
		kept = "in the ticket's Design Note section"
	}
	if err := w.undoUnpushed(ctx, job.Ticket); err != nil {
		return "", err
	}
	delete(job.Values, orchestrate.ValueCommitted)
	delete(job.Values, orchestrate.ValueCommitBase)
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
