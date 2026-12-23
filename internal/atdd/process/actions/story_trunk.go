package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// A story's tests on trunk (optivem/gh-optivem#392): the verified-red test
// side is pushed to trunk disabled, the ticket goes to Tests In Review and the
// person reviews the tests there. Approval is the status Tests Approved, read
// by story-stage and nothing else; rejection is a comment plus the status back
// to Tests In Progress, which the next run picks up with a "Picked up by"
// comment and fixes, the comments since the last push as its feedback.

// ActionPushStoryTests pushes the story's committed test side to trunk, records
// its tests in the ticket's Story tests comment, sets Acceptance Tests Drafted
// (the Developer Session checks the draft before In Review,
// optivem/gh-optivem#586) and ends
// the run waiting for test review.
const ActionPushStoryTests = "push-story-tests"

// storyCommenter is the tracker's comment capability, which the trunk path
// needs: a tracker without it cannot hold the Story tests comment.
func (a actions) storyCommenter() (tracker.Commenter, error) {
	c, ok := a.deps.Tracker.(tracker.Commenter)
	if !ok || a.deps.Tracker == nil {
		return nil, fmt.Errorf("the tracker cannot read or write ticket comments, which a story's test review needs")
	}
	return c, nil
}

// storyRef is the story's ticket as a person reads it: its URL, else its id.
func storyRef(ctx *statemachine.Context) string {
	if u := strings.TrimSpace(ctx.GetString("issue-url")); u != "" {
		return u
	}
	return ctx.GetString("ticket-id")
}

// storyTicketStatus reads the story's status from the tracker.
func (a actions) storyTicketStatus(ctx *statemachine.Context) (string, error) {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return "", fmt.Errorf("issue-handle not in Context: a story's stage follows its ticket status")
	}
	sr, ok := a.deps.Tracker.(tracker.StatusReader)
	if !ok || a.deps.Tracker == nil {
		return "", fmt.Errorf("the tracker cannot read a ticket's status, which a story's stage follows")
	}
	status, err := sr.Status(context.Background(), handle)
	if err != nil {
		return "", fmt.Errorf("read the story's status: %w", err)
	}
	return status, nil
}

// testSideStage stamps the test side's stage from the ticket status
// (optivem/gh-optivem#392). done is false for a status past the tests (Tests
// Approved and on): the code side reads its PRs as before.
//
//   - Backlog up to Ready (Acceptance Criteria Approved): write the tests (the
//     claim from Ready fails for the others);
//   - Tests In Progress: sent back (sentBack), or another run writes them;
//   - Acceptance Tests Drafted, Tests In Review: the run ends waiting for
//     test review.
func (a actions) testSideStage(ctx *statemachine.Context, status string) (done bool, err error) {
	switch status {
	case tracker.StatusBacklog, tracker.StatusSelected,
		tracker.StatusBusinessNeedsInPreparation, tracker.StatusBusinessNeedsPrepared,
		tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsDiscovered,
		tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusAcceptanceCriteriaDrafted,
		tracker.StatusAcceptanceCriteriaInReview, tracker.StatusReady:
		ctx.Set(CtxKeyStoryStage, prstep.StageTests)
		ctx.Set(CtxKeyStoryFixRun, false)
		fmt.Fprintf(a.deps.Out.Phase, "Story #%s: %s, tests stage.\n", strings.TrimPrefix(ctx.GetString("ticket-id"), "#"), status)
		return true, nil
	case tracker.StatusTestsInProgress:
		feedback, err := a.sentBack(ctx)
		if err != nil {
			return true, err
		}
		ctx.Set(CtxKeyStoryStage, prstep.StageTests)
		ctx.Set(CtxKeyStoryFixRun, true)
		ctx.Set("feedback", "The person sent the story's tests back with these comments on its ticket ("+storyRef(ctx)+") to address:\n\n- "+strings.Join(feedback, "\n- "))
		fmt.Fprintf(a.deps.Out.Phase, "Story #%s: tests sent back, fix run (%d comment(s)).\n", strings.TrimPrefix(ctx.GetString("ticket-id"), "#"), len(feedback))
		return true, nil
	case tracker.StatusAcceptanceTestsDrafted, tracker.StatusTestsInReview:
		fmt.Fprintf(a.deps.Out.Phase, "Story #%s: its tests wait for review (%s).\n", strings.TrimPrefix(ctx.GetString("ticket-id"), "#"), status)
		return true, &statemachine.WaitingForReviewError{Unit: prstep.StageTests, PR: storyRef(ctx), Status: status}
	}
	return false, nil
}

// sentBack reads a story in Tests In Progress: its tests were pushed (a Story
// tests comment exists) and sent back, nobody picked it up since the last
// push, and the person said why (comments since the last push, the feedback).
// Anything else stops the run with the ticket as it is.
func (a actions) sentBack(ctx *statemachine.Context) ([]string, error) {
	commenter, err := a.storyCommenter()
	if err != nil {
		return nil, err
	}
	comments, err := commenter.Comments(context.Background(), ctx.GetString(CtxKeyIssueHandle))
	if err != nil {
		return nil, fmt.Errorf("read the story's comments: %w", err)
	}
	staleAfter, err := a.pickUpStaleAfter()
	if err != nil {
		return nil, err
	}
	sb := tracker.ReadSentBack(comments, storyNow(), staleAfter)
	ticket := storyRef(ctx)
	switch {
	case !sb.Pushed:
		return nil, fmt.Errorf("%w: %s is %s and its tests were never pushed (no Story tests comment): another run is writing them", tracker.ErrClaimLost, ticket, tracker.StatusTestsInProgress)
	case sb.PickedUp != "":
		return nil, sb.PickUpHeldError(ticket, staleAfter)
	case len(sb.Feedback) == 0:
		return nil, fmt.Errorf("%w: %s is back in %s with no comment since its tests were pushed (%s): comment on the ticket what to change in the tests, then run again", tracker.ErrNoRejectionReason, ticket, tracker.StatusTestsInProgress, sb.Since.Format(time.RFC3339))
	}
	out := make([]string, 0, len(sb.Feedback))
	for _, c := range sb.Feedback {
		out = append(out, strings.TrimSpace(c.Body))
	}
	return out, nil
}

// storyNow is the clock the pick-up staleness is read against; tests set it.
var storyNow = time.Now

// pickUpStaleAfter is stories.pick-up-stale-after (optivem/gh-optivem#398):
// how old a pick-up with no push after it gets before it counts as released.
// No config wired: the default.
func (a actions) pickUpStaleAfter() (time.Duration, error) {
	if a.deps.Config == nil {
		return projectconfig.DefaultPickUpStaleAfter, nil
	}
	return a.deps.Config.Stories.PickUpStaleAfterOrDefault()
}

// storyRunName names this run in its "Picked up by" comment: the machine, the
// process and the time, unique enough to tell two racing runs apart.
var storyRunName = func() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown-host"
	}
	return fmt.Sprintf("%s (pid %d, %s)", host, os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
}

// claimSentBack picks up a sent-back story (optivem/gh-optivem#392): it sits
// in Tests In Progress, which no claim move starts from, so the run comments
// "Picked up by <run>" and reads the comments again. The first pick-up after
// the last push wins (a stale one, stories.pick-up-stale-after, counts as
// released: optivem/gh-optivem#398); a run whose comment is not the first
// stops (tracker.ErrClaimLost), the same race tolerance as the claim move.
func (a actions) claimSentBack(ctx *statemachine.Context, handle string) statemachine.Outcome {
	commenter, err := a.storyCommenter()
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w", err)}
	}
	staleAfter, err := a.pickUpStaleAfter()
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w", err)}
	}
	run := storyRunName()
	posted, err := commenter.AddComment(context.Background(), handle, tracker.PickedUpBy(run))
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: pick up the sent-back story: %w", err)}
	}
	comments, err := commenter.Comments(context.Background(), handle)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: re-read the story's comments after picking it up: %w", err)}
	}
	// Staleness is judged at this run's own comment's time, the tracker's
	// clock, so a skewed local clock never makes the run's own pick-up stale.
	now := posted.Created
	if now.IsZero() {
		now = storyNow()
	}
	switch sb := tracker.ReadSentBack(comments, now, staleAfter); {
	case sb.PickedUp == "":
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w: %s: this run's pick-up comment %q is not among the story's comments after its last push", tracker.ErrClaimLost, storyRef(ctx), tracker.PickedUpBy(run))}
	case sb.PickedUp != run:
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: another run picked it up first: %w", sb.PickUpHeldError(storyRef(ctx), staleAfter))}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Picked up the sent-back story as %s.\n", run)
	return statemachine.Outcome{}
}

// pushStoryTests pushes the story's verified-red, disabled test side to trunk
// (optivem/gh-optivem#392): every commit since origin's default branch must
// name the story; they are rebased onto it (a conflict stops the run, the
// rebase aborted) and pushed. The story's tests then go into its Story tests
// comment (edited in place, never a second one), the ticket to Acceptance Tests
// Drafted, and the run ends waiting for test review. Not a story: nothing.
func (a actions) pushStoryTests(ctx *statemachine.Context) statemachine.Outcome {
	if ctx.GetString("ticket-kind") != "story" {
		return statemachine.Outcome{}
	}
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionPushStoryTests, err)}
	}
	ticket := strings.TrimPrefix(strings.TrimSpace(ctx.GetString("ticket-id")), "#")
	handle := ctx.GetString(CtxKeyIssueHandle)
	if ticket == "" || handle == "" {
		return fail(fmt.Errorf("ticket-id and issue-handle are required"))
	}
	commenter, err := a.storyCommenter()
	if err != nil {
		return fail(err)
	}
	commit, _, err := a.pushToTrunk(ticket, nil)
	if err != nil {
		return fail(err)
	}
	names, err := a.storyRecordedTests(ticket)
	if err != nil {
		return fail(err)
	}
	if len(names) == 0 {
		names = stateList(ctx.Get("test-names"))
	}
	if len(names) == 0 {
		return fail(fmt.Errorf("no test of story #%s found to record (none disabled for it, no test-names)", ticket))
	}
	if err := upsertStoryTests(commenter, handle, tracker.FormatStoryTests("#"+ticket, commit, names)); err != nil {
		return fail(err)
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, tracker.StatusAcceptanceTestsDrafted); err != nil {
		return fail(fmt.Errorf("the tests are on trunk, but the story could not be set to %s: %w", tracker.StatusAcceptanceTestsDrafted, err))
	}
	fmt.Fprintf(a.deps.Out.Phase, "Pushed the tests of story #%s to trunk (%s); moved card to %s.\n", ticket, commit, tracker.StatusAcceptanceTestsDrafted)
	return statemachine.Outcome{Err: &statemachine.WaitingForReviewError{Unit: prstep.StageTests, PR: storyRef(ctx), Status: tracker.StatusAcceptanceTestsDrafted}}
}

// storyRecordedTests returns the Story tests lines of the tests disabled for
// the story (optivem/gh-optivem#401): each with its class (Java / C#: the
// fully qualified class) or file (Playwright: the path under the acceptance
// test path, slash-separated), so acceptance matches a failing test on class
// and name, never on a method name two classes share.
func (a actions) storyRecordedTests(ticket string) ([]string, error) {
	if a.deps.Config == nil {
		return nil, nil
	}
	dir, err := a.atTestDir()
	if err != nil {
		return nil, err
	}
	found, err := disabledtests.FindInDirs([]string{dir}, disabledtests.Reason(ticket))
	if err != nil {
		return nil, err
	}
	return recordedTests(dir, found), nil
}

// recordedTests turns the tests found under dir into distinct Story tests
// lines, in order.
func recordedTests(dir string, found []disabledtests.Test) []string {
	var out []string
	for _, t := range found {
		if t.Name == "" {
			continue
		}
		st := tracker.StoryTest{Class: t.Class, Name: t.Name}
		if lang, _ := disabledtests.LangOf(t.File); lang == disabledtests.TypeScript {
			st.Class = filepath.ToSlash(t.File)
			if rel, err := filepath.Rel(dir, t.File); err == nil && !strings.HasPrefix(rel, "..") {
				st.Class = filepath.ToSlash(rel)
			}
		}
		if line := st.String(); !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

// stateList reads a State list ([]string, or a comma-separated string).
func stateList(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case string:
		var out []string
		for _, s := range strings.Split(t, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// upsertStoryTests writes body as the ticket's Story tests comment: the one
// there is edited in place, else it is posted.
func upsertStoryTests(c tracker.Commenter, handle, body string) error {
	comments, err := c.Comments(context.Background(), handle)
	if err != nil {
		return fmt.Errorf("read the story's comments: %w", err)
	}
	if st, ok := tracker.FindStoryTests(comments); ok {
		if _, err := c.EditComment(context.Background(), handle, st.ID, body); err != nil {
			return fmt.Errorf("edit the Story tests comment: %w", err)
		}
		return nil
	}
	if _, err := c.AddComment(context.Background(), handle, body); err != nil {
		return fmt.Errorf("post the Story tests comment: %w", err)
	}
	return nil
}

// pushToTrunk rebases the run's own unpushed commits onto origin's default
// branch and pushes them there, returning the pushed commit and the trunk
// commit it was pushed onto. Each commit must name story #ticket: a commit
// that does not is not the run's, and nothing is pushed. check, when set,
// runs once the commits are known and before anything is rebased (the code
// side's test side check, optivem/gh-optivem#393); its error stops the push.
// A failed rebase (a conflict) is aborted and stops the run.
func (a actions) pushToTrunk(ticket string, check func(remote string) error) (head, base string, err error) {
	dir := a.deps.RepoPath
	trunk, err := (prstep.GitRepo{Git: a.deps.Git, Dir: dir}).DefaultBranch()
	if err != nil {
		return "", "", err
	}
	remote := "origin/" + trunk
	if out, err := a.gitIn(dir, "fetch", "origin", "+refs/heads/"+trunk+":refs/remotes/"+remote); err != nil {
		return "", "", fmt.Errorf("fetch %s: %w (%s)", remote, err, strings.TrimSpace(string(out)))
	}
	out, err := a.gitIn(dir, "log", "--format=%H%x00%B%x1e", remote+"..HEAD")
	if err != nil {
		return "", "", fmt.Errorf("list the commits to push: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	mention := tracker.MentionRE("#" + ticket)
	n := 0
	for _, rec := range strings.Split(string(out), "\x1e") {
		sha, msg, ok := strings.Cut(strings.TrimSpace(rec), "\x00")
		if !ok {
			continue
		}
		if !mention.MatchString(msg) {
			return "", "", fmt.Errorf("commit %s does not name story #%s (%q): only the story's own commits go to trunk, so nothing was pushed", sha, ticket, firstLine(msg))
		}
		n++
	}
	if check != nil {
		if err := check(remote); err != nil {
			return "", "", err
		}
	}
	if n > 0 {
		if out, err := a.gitIn(dir, "rebase", remote); err != nil {
			_, abortErr := a.gitIn(dir, "rebase", "--abort")
			return "", "", errors.Join(fmt.Errorf("rebase the story's %d commit(s) onto %s failed (a conflict with trunk?): the rebase was aborted and nothing was pushed; rebase by hand and run again: %w (%s)", n, remote, err, strings.TrimSpace(string(out))), abortErr)
		}
		if check != nil {
			// The trunk commit the story's commits now sit on: the
			// commit stage fix diffs the pushed change against it.
			out, err := a.gitIn(dir, "rev-parse", remote)
			if err != nil {
				return "", "", fmt.Errorf("read %s: %w (%s)", remote, err, strings.TrimSpace(string(out)))
			}
			base = strings.TrimSpace(string(out))
		}
		if out, err := a.gitIn(dir, "push", "origin", "HEAD:refs/heads/"+trunk); err != nil {
			return "", "", fmt.Errorf("push the story's %d commit(s) to %s: %w (%s)", n, trunk, err, strings.TrimSpace(string(out)))
		}
	}
	out, err = a.gitIn(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("read the pushed commit: %w", err)
	}
	return strings.TrimSpace(string(out)), base, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
