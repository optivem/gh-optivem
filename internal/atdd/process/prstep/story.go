package prstep

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// A story's two PRs (optivem/gh-optivem#317, #318): the tests PR on
// story/<issue>-tests, then the code PR on story/<issue>-code. Each run of the
// story asks where the story stands (StoryStage) from the PR state alone, so
// any machine resumes it.

// Story stages, as StoryStage reports them.
const (
	// StageTests: the test side is to be written (no tests PR yet), or
	// fixed (its PR is open and has review comments to address).
	StageTests = "tests"
	// StageCode: the tests PR is merged; the system side is to be written
	// (no code PR yet), or fixed (its PR is open with review comments).
	StageCode = "code"
	// StageDone: the code PR is merged (and trunk CI read, when the Host
	// is a CISource: green, or red after the one CI fix was spent).
	StageDone = "done"
	// StageCIFix: the code PR is merged but trunk CI is red on its merge
	// commit (optivem/gh-optivem#322): the story gets one fix attempt on
	// story/<issue>-ci-fix (or fixes it: its PR has review comments).
	StageCIFix = "ci-fix"
)

// StoryCIFix is the side of a story's one trunk CI fix PR
// (optivem/gh-optivem#322): story/<issue>-ci-fix.
const StoryCIFix = "ci-fix"

// StoryStatus is where a story stands.
type StoryStatus struct {
	Stage string
	// Feedback holds the review comments of the open PR a fix run addresses
	// (empty on a first run of a stage).
	Feedback []string
	// Branch is the branch the stage works on.
	Branch string
	// TrunkCI is CI on the code PR's merge commit, read once the code PR is
	// merged (StageDone) when the Host is a CISource; nil otherwise.
	TrunkCI *CIResult
	// CIFixSpent: the story's one trunk CI fix PR is merged
	// (optivem/gh-optivem#322); TrunkCI is then CI on its merge commit.
	CIFixSpent bool
}

// CIResult is how CI ended on a merged PR's merge commit
// (optivem/gh-optivem#346).
type CIResult struct {
	// Green: every run passed (or was skipped); also true when no run
	// started on the commit (nothing is red).
	Green bool
	// Runs counts the CI runs on the commit; Failed names the ones that did
	// not pass, as "<workflow> (<conclusion>)" text.
	Runs   int
	Failed []string
	// Workflows is each run on the commit with its workflow name and
	// conclusion apart (optivem/gh-optivem#363); FailedWorkflows names the
	// workflows of the runs in Failed, without the conclusion.
	Workflows       []CIRun
	FailedWorkflows []string
	// Commit is the commit CI was read on.
	Commit string
}

// CIRun is one CI run on a commit: its workflow name and how it ended.
type CIRun struct {
	ID         int64
	Workflow   string
	Conclusion string
}

// FailedRuns is the runs that did not pass (optivem/gh-optivem#361): their
// ids read the failed logs for the CI fixer.
func (r CIResult) FailedRuns() []CIRun {
	var failed []CIRun
	for _, run := range r.Workflows {
		switch strings.ToLower(run.Conclusion) {
		case "success", "skipped", "neutral":
		default:
			failed = append(failed, run)
		}
	}
	return failed
}

// succeeded reports whether workflow has a successful, non-skipped run in
// the result.
func (r CIResult) succeeded(workflow string) bool {
	for _, run := range r.Workflows {
		if run.Workflow == workflow && strings.EqualFold(run.Conclusion, "success") {
			return true
		}
	}
	return false
}

// CISource is the optional Host side that reads trunk CI after a merge.
// GhHost implements it.
type CISource interface {
	// MergeCommitCI waits for the CI runs of PR number's merge commit to
	// finish and reports how they ended.
	MergeCommitCI(number int) (CIResult, error)
}

// HeadCISource is the optional Host side that reads CI on the current head
// of the default branch (optivem/gh-optivem#322): a red merge commit that a
// later commit (a person's fix) made green again is not a red trunk. GhHost
// implements it.
type HeadCISource interface {
	// HeadCI waits for the CI runs of the default branch's head commit to
	// finish and reports how they ended.
	HeadCI() (CIResult, error)
}

// CommentSource is the optional Host side of a fix run: the review comments
// of a PR made after its newest commit (comments the branch has not answered
// yet). GhHost implements it.
type CommentSource interface {
	// ReviewComments returns the new comments kept as feedback and how
	// many new ones were left out (not the repo's own people, or bots).
	ReviewComments(number int) (kept []string, ignored int, err error)
}

// StoryStage reports where the story of ticket stands. An open PR with no new
// review comment returns a *statemachine.WaitingForReviewError and a PR closed
// unmerged a *statemachine.ReviewClosedError (the ticket labelled `human`); a
// merged PR is brought into the current branch before the next stage.
func (s Step) StoryStage(ticket string) (StoryStatus, error) {
	return s.storyStage(ticket, StoryTests, StoryCode)
}

// CodeStage is StoryStage for a story whose tests are approved on its ticket
// (optivem/gh-optivem#392): the tests were pushed to trunk, not offered in a
// tests PR, so trunk is brought into the current checkout first (the code
// branch starts from it) and only the code side's PRs are read.
func (s Step) CodeStage(ticket string) (StoryStatus, error) {
	if strings.TrimSpace(ticket) == "" {
		return StoryStatus{}, fmt.Errorf("pr step: story stage: the ticket is required")
	}
	base, err := s.Repo.DefaultBranch()
	if err != nil {
		return StoryStatus{}, fmt.Errorf("pr step: %w", err)
	}
	if err := s.Repo.SyncBase(base); err != nil {
		return StoryStatus{}, fmt.Errorf("pr step: bring in origin/%s, which holds the story's approved tests: %w", base, err)
	}
	s.logf("pr step: the tests of %s are approved; brought in origin/%s", ticket, base)
	return s.storyStage(ticket, StoryCode)
}

func (s Step) storyStage(ticket string, sides ...string) (StoryStatus, error) {
	if strings.TrimSpace(ticket) == "" {
		return StoryStatus{}, fmt.Errorf("pr step: story stage: the ticket is required")
	}
	var codePR statemachine.Review
	for _, side := range sides {
		branch := StoryBranch(ticket, side)
		r, err := s.ReviewOn(branch)
		if err != nil {
			return StoryStatus{}, err
		}
		switch r.Status {
		case statemachine.ReviewNone:
			return StoryStatus{Stage: side, Branch: branch}, nil
		case statemachine.ReviewOpen:
			comments, err := s.reviewComments(r.Number)
			if err != nil {
				return StoryStatus{}, fmt.Errorf("pr step: read review comments of %s: %w", r.URL, err)
			}
			if len(comments) == 0 {
				s.logf("pr step: %s waits for review: %s", branch, r.URL)
				return StoryStatus{}, &statemachine.WaitingForReviewError{Unit: branch, PR: r.URL}
			}
			s.logf("pr step: %s has %d new review comment(s); fix run on %s", r.URL, len(comments), branch)
			return StoryStatus{Stage: side, Branch: branch, Feedback: comments}, nil
		case statemachine.ReviewClosed:
			if err := s.ClosedUnmerged(ticket, r); err != nil {
				return StoryStatus{}, err
			}
			return StoryStatus{}, &statemachine.ReviewClosedError{Unit: branch, PR: r.URL, Branch: branch}
		case statemachine.ReviewMerged:
			if err := s.Merged(ticket, r); err != nil {
				return StoryStatus{}, err
			}
			if side == StoryCode {
				codePR = r
			}
		}
	}
	st := StoryStatus{Stage: StageDone}
	// The code PR is merged: in the same PR-wait step, wait for CI on its
	// merge commit, so the ticket's status follows trunk CI (Done on green,
	// Todo on red).
	if src, ok := s.Host.(CISource); ok && codePR.Number != 0 {
		s.logf("pr step: %s merged; waiting for CI on its merge commit", codePR.URL)
		ci, err := src.MergeCommitCI(codePR.Number)
		if err != nil {
			return StoryStatus{}, fmt.Errorf("pr step: read trunk CI after %s: %w", codePR.URL, err)
		}
		switch {
		case ci.Green:
			s.logf("pr step: trunk CI is green on the merge commit of %s (%d run(s))", codePR.URL, ci.Runs)
		default:
			s.logf("pr step: trunk CI is red on the merge commit of %s: %s", codePR.URL, strings.Join(ci.Failed, ", "))
		}
		st.TrunkCI = &ci
		if !ci.Green {
			now, green, err := s.trunkGreenNow(ci)
			if err != nil {
				return StoryStatus{}, err
			}
			if green {
				st.TrunkCI = &now
				return st, nil
			}
			// Trunk is red after the merge (optivem/gh-optivem#322): one
			// fix attempt on the ci-fix branch, then a person.
			return s.ciFixStage(ticket, src, ci)
		}
	}
	return st, nil
}

// ciFixStage is where a story whose code PR left trunk CI red stands, from
// its one ci-fix PR: none yet is StageCIFix (the fix attempt); an open PR
// waits for review (or is fixed: it has review comments); one closed
// unmerged labels the ticket `human`; a merged one is StageDone with CI on
// its own merge commit (red: the fix was spent, the flow hands the ticket to
// a person). Done is never reported green while trunk is red.
func (s Step) ciFixStage(ticket string, src CISource, red CIResult) (StoryStatus, error) {
	branch := StoryBranch(ticket, StoryCIFix)
	r, err := s.ReviewOn(branch)
	if err != nil {
		return StoryStatus{}, err
	}
	switch r.Status {
	case statemachine.ReviewOpen:
		comments, err := s.reviewComments(r.Number)
		if err != nil {
			return StoryStatus{}, fmt.Errorf("pr step: read review comments of %s: %w", r.URL, err)
		}
		if len(comments) == 0 {
			s.logf("pr step: %s waits for review: %s", branch, r.URL)
			return StoryStatus{}, &statemachine.WaitingForReviewError{Unit: branch, PR: r.URL}
		}
		s.logf("pr step: %s has %d new review comment(s); fix run on %s", r.URL, len(comments), branch)
		return StoryStatus{Stage: StageCIFix, Branch: branch, Feedback: comments, TrunkCI: &red}, nil
	case statemachine.ReviewClosed:
		if err := s.ClosedUnmerged(ticket, r); err != nil {
			return StoryStatus{}, err
		}
		return StoryStatus{}, &statemachine.ReviewClosedError{Unit: branch, PR: r.URL, Branch: branch}
	case statemachine.ReviewMerged:
		if err := s.Merged(ticket, r); err != nil {
			return StoryStatus{}, err
		}
		s.logf("pr step: %s merged; waiting for CI on its merge commit", r.URL)
		ci, err := src.MergeCommitCI(r.Number)
		if err != nil {
			return StoryStatus{}, fmt.Errorf("pr step: read trunk CI after %s: %w", r.URL, err)
		}
		if ci.Green {
			s.logf("pr step: trunk CI is green on the merge commit of %s (%d run(s))", r.URL, ci.Runs)
		} else {
			s.logf("pr step: trunk CI is red on the merge commit of the CI fix %s: %s", r.URL, strings.Join(ci.Failed, ", "))
			now, green, err := s.trunkGreenNow(ci)
			if err != nil {
				return StoryStatus{}, err
			}
			if green {
				ci = now
			}
		}
		return StoryStatus{Stage: StageDone, TrunkCI: &ci, CIFixSpent: true}, nil
	}
	s.logf("pr step: trunk CI is red; one fix attempt on %s", branch)
	return StoryStatus{Stage: StageCIFix, Branch: branch, TrunkCI: &red}, nil
}

// ciAppearTries and ciPoll bound the wait for a CI run to start on a merge
// commit: GitHub queues workflow runs a little after the merge.
const (
	ciAppearTries = 18
	ciPoll        = 10 * time.Second
)

type ghRun struct {
	DatabaseID int64  `json:"databaseId"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// MergeCommitCI implements CISource: it reads the PR's merge commit, waits
// for a CI run to start on it (up to ciAppearTries polls), watches each run
// still in progress with `gh run watch`, and reports green when every run
// ended success, skipped or neutral.
func (h GhHost) MergeCommitCI(number int) (CIResult, error) {
	out, err := h.run("pr", "view", strconv.Itoa(number), "--json", "mergeCommit")
	if err != nil {
		return CIResult{}, fmt.Errorf("read the merge commit of PR %d: %w", number, err)
	}
	var pr struct {
		MergeCommit struct {
			Oid string `json:"oid"`
		} `json:"mergeCommit"`
	}
	if err := json.Unmarshal(out, &pr); err != nil {
		return CIResult{}, fmt.Errorf("parse the merge commit of PR %d: %w", number, err)
	}
	if pr.MergeCommit.Oid == "" {
		return CIResult{}, fmt.Errorf("PR %d has no merge commit", number)
	}
	return h.commitCI(pr.MergeCommit.Oid, fmt.Sprintf("merge commit %s of PR %d", pr.MergeCommit.Oid, number))
}

// HeadCI implements HeadCISource: CI on the default branch's head commit.
func (h GhHost) HeadCI() (CIResult, error) {
	out, err := h.run("repo", "view", "--json", "defaultBranchRef")
	if err != nil {
		return CIResult{}, fmt.Errorf("read the default branch: %w", err)
	}
	var repo struct {
		DefaultBranchRef struct {
			Name string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err := json.Unmarshal(out, &repo); err != nil || repo.DefaultBranchRef.Name == "" {
		return CIResult{}, fmt.Errorf("parse the default branch: %q: %v", strings.TrimSpace(string(out)), err)
	}
	out, err = h.run("api", "repos/{owner}/{repo}/commits/"+repo.DefaultBranchRef.Name, "--jq", ".sha")
	if err != nil {
		return CIResult{}, fmt.Errorf("read the head of %s: %w", repo.DefaultBranchRef.Name, err)
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return CIResult{}, fmt.Errorf("the head of %s has no commit", repo.DefaultBranchRef.Name)
	}
	return h.commitCI(sha, fmt.Sprintf("head %s of %s", sha, repo.DefaultBranchRef.Name))
}

// commitCI waits for the CI runs of commit oid (what names it in errors) and
// reports how they ended.
func (h GhHost) commitCI(oid, what string) (CIResult, error) {
	wait := h.Wait
	if wait == nil {
		wait = time.Sleep
	}
	settledAt := -1
	for attempt := 1; ; attempt++ {
		out, err := h.run("run", "list", "--commit", oid, "--json", "databaseId,name,status,conclusion", "--limit", "100")
		if err != nil {
			return CIResult{}, fmt.Errorf("list the CI runs of %s: %w", oid, err)
		}
		var runs []ghRun
		if err := json.Unmarshal(out, &runs); err != nil {
			return CIResult{}, fmt.Errorf("parse the CI runs of %s: %w", oid, err)
		}
		if len(runs) == 0 {
			if attempt >= ciAppearTries {
				return CIResult{}, fmt.Errorf("no CI run started on %s after %d checks: trunk CI is unknown, so the story is not moved to Done; re-run once CI has run", what, ciAppearTries)
			}
			wait(ciPoll)
			continue
		}
		var pending *ghRun
		for i := range runs {
			if !strings.EqualFold(runs[i].Status, "completed") {
				pending = &runs[i]
				break
			}
		}
		if pending != nil {
			if _, err := h.run("run", "watch", strconv.FormatInt(pending.DatabaseID, 10), "--interval", "30"); err != nil {
				return CIResult{}, fmt.Errorf("watch CI run %d (%s): %w", pending.DatabaseID, pending.Name, err)
			}
			settledAt = -1
			continue
		}
		// Every listed run is done. A workflow that starts a little later
		// (a workflow_run chain, a slower trigger) is not listed yet, so
		// list once more after a poll before reading the result.
		if settledAt != len(runs) {
			settledAt = len(runs)
			wait(ciPoll)
			continue
		}
		res := CIResult{Green: true, Runs: len(runs), Commit: oid}
		for _, r := range runs {
			res.Workflows = append(res.Workflows, CIRun{ID: r.DatabaseID, Workflow: r.Name, Conclusion: r.Conclusion})
			switch strings.ToLower(r.Conclusion) {
			case "success", "skipped", "neutral":
			default:
				res.Green = false
				res.Failed = append(res.Failed, r.Name+" ("+r.Conclusion+")")
				res.FailedWorkflows = append(res.FailedWorkflows, r.Name)
			}
		}
		return res, nil
	}
}

// trunkGreenNow reads CI on the default branch's current head when a merge
// commit's CI is red (optivem/gh-optivem#322): a person may have fixed trunk
// since, and a historic red commit must not hand the story off again. It
// reports the head's result and whether it is green (a newer commit than the
// red one); a Host without HeadCISource keeps the merge commit's red. A read
// error is an error, never green. When the red result names the workflows
// that failed, each must have a successful, non-skipped run on the head
// (optivem/gh-optivem#363): a head that ran only another workflow, or only
// skipped runs, keeps trunk red, so the story goes to the CI fix.
func (s Step) trunkGreenNow(red CIResult) (CIResult, bool, error) {
	src, ok := s.Host.(HeadCISource)
	if !ok {
		return red, false, nil
	}
	now, err := src.HeadCI()
	if err != nil {
		return CIResult{}, false, fmt.Errorf("pr step: read CI on the default branch's head: %w", err)
	}
	if !now.Green || (now.Commit != "" && now.Commit == red.Commit) {
		s.logf("pr step: trunk CI is red on the default branch's head too")
		return red, false, nil
	}
	var missing []string
	for _, wf := range red.FailedWorkflows {
		if !now.succeeded(wf) && !slices.Contains(missing, wf) {
			missing = append(missing, wf)
		}
	}
	if len(missing) > 0 {
		s.logf("pr step: trunk CI stays red: %s failed on the merge commit and has no successful run on the default branch's head %s", strings.Join(missing, ", "), now.Commit)
		return red, false, nil
	}
	s.logf("pr step: trunk CI is green on the default branch's head %s (%d run(s)); trunk was fixed after the merge", now.Commit, now.Runs)
	return now, true, nil
}

// FailedLog reads the failed steps' log of CI run id (gh run view
// --log-failed, optivem/gh-optivem#361), unmasked and whole: the caller masks
// and bounds it before it goes into a prompt.
func (h GhHost) FailedLog(id int64) (string, error) {
	out, err := h.run("run", "view", strconv.FormatInt(id, 10), "--log-failed")
	if err != nil {
		return "", fmt.Errorf("read the failed log of CI run %d: %w", id, err)
	}
	return string(out), nil
}

func (s Step) reviewComments(number int) ([]string, error) {
	src, ok := s.Host.(CommentSource)
	if !ok || number == 0 {
		return nil, nil
	}
	kept, ignored, err := src.ReviewComments(number)
	if err != nil {
		return nil, err
	}
	if ignored > 0 {
		s.logf("pr step: left out %d new comment(s) on PR %d from outside the repo's people or from bots", ignored, number)
	}
	return kept, nil
}

// ReviewComments implements CommentSource: the PR's conversation comments,
// review bodies and inline (line) review comments made after its newest
// commit by the repo's own people (author association OWNER, MEMBER or
// COLLABORATOR, not a bot). Others are left out (and counted in the log), so
// an outside commenter cannot write into an agent's prompt and a bot comment
// never starts a fix run. A failed read is an error, never "no comments".
func (h GhHost) ReviewComments(number int) ([]string, int, error) {
	view, err := h.run("pr", "view", strconv.Itoa(number), "--json", "comments,reviews,commits")
	if err != nil {
		return nil, 0, fmt.Errorf("read PR %d comments: %w", number, err)
	}
	// --paginate: the list is oldest first, so one page would drop the newest
	// comments, the only ones that count. gh prints one JSON array per page.
	inline, err := h.run("api", "--paginate", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments?per_page=100", number))
	if err != nil {
		return nil, 0, fmt.Errorf("read PR %d inline comments: %w", number, err)
	}
	got, err := newReviewComments(view, inline)
	if err != nil {
		return nil, 0, err
	}
	return got.Kept, got.Ignored, nil
}

// reviewFeedback is the outcome of newReviewComments: the comments kept as
// feedback and how many new ones were left out (outsiders, bots).
type reviewFeedback struct {
	Kept    []string
	Ignored int
}

type ghAuthor struct {
	Login string `json:"login"`
	IsBot bool   `json:"is_bot"`
}

type ghReviewView struct {
	Comments []struct {
		Body              string    `json:"body"`
		CreatedAt         time.Time `json:"createdAt"`
		Author            ghAuthor  `json:"author"`
		AuthorAssociation string    `json:"authorAssociation"`
	} `json:"comments"`
	Reviews []struct {
		Body              string    `json:"body"`
		SubmittedAt       time.Time `json:"submittedAt"`
		Author            ghAuthor  `json:"author"`
		AuthorAssociation string    `json:"authorAssociation"`
	} `json:"reviews"`
	Commits []struct {
		CommittedDate time.Time `json:"committedDate"`
	} `json:"commits"`
}

type ghInlineComment struct {
	Body              string    `json:"body"`
	Path              string    `json:"path"`
	Line              int       `json:"line"`
	OriginalLine      int       `json:"original_line"`
	CreatedAt         time.Time `json:"created_at"`
	AuthorAssociation string    `json:"author_association"`
	User              struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

// trustedAssociations are the author associations whose comments count.
var trustedAssociations = map[string]bool{"OWNER": true, "MEMBER": true, "COLLABORATOR": true}

func isBot(login string, flagged bool) bool {
	return flagged || strings.HasSuffix(login, "[bot]") || strings.HasPrefix(login, "app/")
}

// newReviewComments parses `gh pr view --json comments,reviews,commits` and
// the REST list of the PR's inline review comments, and keeps the non-empty
// bodies newer than the newest commit written by the repo's own people.
// Inline comments carry their file:line.
func newReviewComments(view, inline []byte) (reviewFeedback, error) {
	var v ghReviewView
	if err := json.Unmarshal(view, &v); err != nil {
		return reviewFeedback{}, fmt.Errorf("parse gh pr view: %w", err)
	}
	// inline is the paginated REST list: one JSON array per page, back to back.
	var lines []ghInlineComment
	dec := json.NewDecoder(bytes.NewReader(inline))
	for {
		var page []ghInlineComment
		err := dec.Decode(&page)
		if err == io.EOF {
			break
		}
		if err != nil {
			return reviewFeedback{}, fmt.Errorf("parse PR inline comments: %w", err)
		}
		lines = append(lines, page...)
	}
	var last time.Time
	for _, c := range v.Commits {
		if c.CommittedDate.After(last) {
			last = c.CommittedDate
		}
	}
	var out reviewFeedback
	add := func(body string, at time.Time, assoc string, bot bool) {
		b := strings.TrimSpace(body)
		if b == "" || !at.After(last) {
			return
		}
		if bot || !trustedAssociations[strings.ToUpper(assoc)] {
			out.Ignored++
			return
		}
		out.Kept = append(out.Kept, b)
	}
	for _, c := range v.Comments {
		add(c.Body, c.CreatedAt, c.AuthorAssociation, isBot(c.Author.Login, c.Author.IsBot))
	}
	for _, r := range v.Reviews {
		add(r.Body, r.SubmittedAt, r.AuthorAssociation, isBot(r.Author.Login, r.Author.IsBot))
	}
	for _, c := range lines {
		line := c.Line
		if line == 0 {
			line = c.OriginalLine
		}
		body := c.Body
		if c.Path != "" {
			body = fmt.Sprintf("%s:%d: %s", c.Path, line, strings.TrimSpace(c.Body))
		}
		add(body, c.CreatedAt, c.AuthorAssociation, isBot(c.User.Login, strings.EqualFold(c.User.Type, "Bot")))
	}
	return out, nil
}
