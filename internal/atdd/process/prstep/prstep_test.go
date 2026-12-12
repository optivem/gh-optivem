package prstep

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

type fakeHost struct {
	prs       map[string]PR // by head branch
	opened    []OpenRequest
	labelled  []string // "issue:label"
	prLabels  []string // "#number:label"
	commented []string // "#number:body"
}

func (h *fakeHost) FindPR(branch string) (PR, bool, error) {
	pr, ok := h.prs[branch]
	return pr, ok, nil
}

func (h *fakeHost) OpenPR(req OpenRequest) (PR, error) {
	h.opened = append(h.opened, req)
	pr := PR{Number: 9, URL: "https://github.com/o/r/pull/9", State: "OPEN", Head: req.Head, Base: req.Base}
	if h.prs == nil {
		h.prs = map[string]PR{}
	}
	h.prs[req.Head] = pr
	return pr, nil
}

func (h *fakeHost) LabelIssue(issue, label string) error {
	if !issueRef.MatchString(issue) {
		// As gh: `gh issue edit characterize` finds no issue.
		return errors.New("could not resolve to an issue: " + issue)
	}
	h.labelled = append(h.labelled, issue+":"+label)
	return nil
}

// LabelPR labels the PR found by number, as GitHub does, so a later FindPR
// sees the label.
func (h *fakeHost) LabelPR(number int, label string) error {
	h.prLabels = append(h.prLabels, fmt.Sprintf("#%d:%s", number, label))
	for head, pr := range h.prs {
		if pr.Number == number {
			pr.Labels = append(pr.Labels, label)
			h.prs[head] = pr
		}
	}
	return nil
}

func (h *fakeHost) CommentPR(number int, body string) error {
	h.commented = append(h.commented, fmt.Sprintf("#%d:%s", number, body))
	return nil
}

type fakeRepo struct {
	branch    string
	changes   bool
	remote    map[string]bool
	committed []string // "branch|base|message"
	synced    []string
}

func (r *fakeRepo) CurrentBranch() (string, error) { return r.branch, nil }
func (r *fakeRepo) HasChanges() (bool, error)      { return r.changes, nil }
func (r *fakeRepo) RemoteBranchExists(b string) (bool, error) {
	return r.remote[b], nil
}
func (r *fakeRepo) CommitOnBranch(branch, base, message string) error {
	r.committed = append(r.committed, branch+"|"+base+"|"+message)
	r.changes = false
	if r.remote == nil {
		r.remote = map[string]bool{}
	}
	r.remote[branch] = true
	return nil
}
func (r *fakeRepo) LocalBranchAhead(string, string) (bool, error) { return false, nil }
func (r *fakeRepo) DefaultBranch() (string, error)                { return "main", nil }
func (r *fakeRepo) PushBranch(branch, _ string) error {
	r.remote[branch] = true
	return nil
}
func (r *fakeRepo) CheckoutBranch(b string) error { r.branch = b; return nil }
func (r *fakeRepo) SyncBase(base string) error {
	r.synced = append(r.synced, base)
	return nil
}

func request() Request {
	return Request{
		Ticket: "42", Unit: "characterize@WRITE_SPEC@UC-1",
		Title: "Spec for UC-1", Body: "Please review", Label: "atdd-review",
		Trailers: []string{"Atdd-Ticket: 42", "Atdd-Unit: characterize@WRITE_SPEC@UC-1"},
	}
}

const wantBranch = "atdd/42/characterize--WRITE_SPEC--UC-1"

func TestBranchName(t *testing.T) {
	if got := BranchName("42", "characterize@WRITE_SPEC@UC-1"); got != wantBranch {
		t.Errorf("BranchName = %q, want %q", got, wantBranch)
	}
	if got := BranchName("42", "p@N x/{y}"); got != "atdd/42/p--N-x-y" {
		t.Errorf("BranchName sanitised = %q", got)
	}
}

func TestRun_OpensPRAndWaitsForReview(t *testing.T) {
	repo := &fakeRepo{branch: "main", changes: true}
	host := &fakeHost{}
	_, err := Step{Repo: repo, Host: host}.Run(request())

	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", err)
	}
	if waiting.PR != "https://github.com/o/r/pull/9" || waiting.Unit != request().Unit || !waiting.Opened {
		t.Errorf("waiting = %+v, want the opened PR (Opened) and the unit", waiting)
	}
	wantCommit := wantBranch + "|main|Spec for UC-1\n\nAtdd-Ticket: 42\nAtdd-Unit: characterize@WRITE_SPEC@UC-1"
	if !reflect.DeepEqual(repo.committed, []string{wantCommit}) {
		t.Errorf("committed = %q, want %q", repo.committed, wantCommit)
	}
	want := OpenRequest{Head: wantBranch, Base: "main", Title: "Spec for UC-1", Body: "Please review", Label: "atdd-review"}
	if !reflect.DeepEqual(host.opened, []OpenRequest{want}) {
		t.Errorf("opened = %+v, want %+v", host.opened, want)
	}
}

func TestRun_OpenPRKeepsWaiting(t *testing.T) {
	repo := &fakeRepo{branch: "main"}
	host := &fakeHost{prs: map[string]PR{wantBranch: {URL: "https://github.com/o/r/pull/9", State: "OPEN", Base: "main"}}}
	_, err := Step{Repo: repo, Host: host}.Run(request())
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", err)
	}
	if waiting.Opened {
		t.Error("an already open PR: waiting.Opened = true, want false")
	}
	if len(repo.committed)+len(host.opened)+len(repo.synced) != 0 {
		t.Errorf("committed %q opened %v synced %q, want nothing", repo.committed, host.opened, repo.synced)
	}
}

func TestRun_ResumesAfterMerge(t *testing.T) {
	repo := &fakeRepo{branch: "main"}
	host := &fakeHost{prs: map[string]PR{wantBranch: {URL: "https://github.com/o/r/pull/9", State: "MERGED", Base: "main"}}}
	res, err := Step{Repo: repo, Host: host}.Run(request())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.PR != "https://github.com/o/r/pull/9" {
		t.Errorf("PR = %q", res.PR)
	}
	if !reflect.DeepEqual(repo.synced, []string{"main"}) {
		t.Errorf("synced = %q, want [main]", repo.synced)
	}
	if len(repo.committed)+len(host.opened) != 0 {
		t.Errorf("committed %q opened %v, want nothing", repo.committed, host.opened)
	}
}

func TestRun_ClosedUnmergedLabelsTicketHuman(t *testing.T) {
	repo := &fakeRepo{branch: "main", remote: map[string]bool{wantBranch: true}}
	host := &fakeHost{prs: map[string]PR{wantBranch: {URL: "https://github.com/o/r/pull/9", State: "CLOSED"}}}
	_, err := Step{Repo: repo, Host: host}.Run(request())
	var closed *statemachine.ReviewClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("err = %v, want ReviewClosedError", err)
	}
	if !reflect.DeepEqual(host.labelled, []string{"42:human"}) {
		t.Errorf("labelled = %q, want [42:human]", host.labelled)
	}
}

func TestRun_PushedBranchWithoutPRGetsItsPR(t *testing.T) {
	repo := &fakeRepo{branch: "main", remote: map[string]bool{wantBranch: true}}
	host := &fakeHost{}
	_, err := Step{Repo: repo, Host: host}.Run(request())
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", err)
	}
	if len(repo.committed) != 0 || len(host.opened) != 1 {
		t.Errorf("committed %q opened %v, want only a PR", repo.committed, host.opened)
	}
}

func TestRun_NothingToReviewGoesOn(t *testing.T) {
	repo := &fakeRepo{branch: "main"}
	host := &fakeHost{}
	res, err := Step{Repo: repo, Host: host}.Run(request())
	if err != nil || res.PR != "" || len(host.opened) != 0 {
		t.Errorf("res %+v err %v opened %v, want a no-op", res, err, host.opened)
	}
}

// A story's PR (optivem/gh-optivem#317) goes on its named branch,
// story/<issue>-tests, with its label, and the run waits for review.
func TestRun_StoryBranchOpensLabelledPR(t *testing.T) {
	if got := StoryBranch("#42", StoryTests); got != "story/42-tests" {
		t.Fatalf("StoryBranch = %q", got)
	}
	host := &fakeHost{}
	repo := &fakeRepo{branch: "main", changes: true}
	req := request()
	req.Unit, req.Branch, req.Label = "", StoryBranch("42", StoryTests), StoryTests
	_, err := (Step{Repo: repo, Host: host}).Run(req)
	var wait *statemachine.WaitingForReviewError
	if !errors.As(err, &wait) {
		t.Fatalf("Run = %v, want waiting for review", err)
	}
	if len(host.opened) != 1 || host.opened[0].Head != "story/42-tests" || host.opened[0].Label != "tests" || host.opened[0].Base != "main" {
		t.Fatalf("opened = %+v", host.opened)
	}
}

func TestRun_RequiresTicketUnitAndTitle(t *testing.T) {
	for _, mut := range []func(*Request){
		func(r *Request) { r.Ticket = "" },
		func(r *Request) { r.Unit = "" },
		func(r *Request) { r.Title = " " },
	} {
		req := request()
		mut(&req)
		if _, err := (Step{Repo: &fakeRepo{}, Host: &fakeHost{}}).Run(req); err == nil {
			t.Errorf("Run(%+v) = nil error, want a refusal", req)
		}
	}
}

// recRunner records argv and answers by the first matching argv prefix.
type recRunner struct {
	calls   []string
	answers map[string]string
	fail    map[string]bool
}

func (r *recRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	r.calls = append(r.calls, line)
	for prefix := range r.fail {
		if strings.HasPrefix(line, prefix) {
			return nil, errors.New("exit 1")
		}
	}
	for prefix, out := range r.answers {
		if strings.HasPrefix(line, prefix) {
			return []byte(out), nil
		}
	}
	return nil, nil
}

func TestGitRepo_CommitOnBranch(t *testing.T) {
	git := &recRunner{
		answers: map[string]string{"-C /repo rev-parse --abbrev-ref HEAD": "main"},
		fail:    map[string]bool{"-C /repo rev-parse --verify": true},
	}
	if err := (GitRepo{Git: git, Dir: "/repo"}).CommitOnBranch("atdd/42/u", "main", "msg"); err != nil {
		t.Fatalf("CommitOnBranch: %v", err)
	}
	want := []string{
		"-C /repo rev-parse --abbrev-ref HEAD",
		"-C /repo rev-parse --verify --quiet refs/heads/atdd/42/u",
		"-C /repo switch -c atdd/42/u",
		"-C /repo add --all",
		"-C /repo commit --message msg",
		"-C /repo push --set-upstream origin atdd/42/u",
		// Back to base: the fake still answers main, so no switch.
		"-C /repo rev-parse --abbrev-ref HEAD",
	}
	if !reflect.DeepEqual(git.calls, want) {
		t.Errorf("calls =\n%q\nwant\n%q", git.calls, want)
	}
}

func TestGitRepo_SyncBaseAndQueries(t *testing.T) {
	git := &recRunner{answers: map[string]string{
		"rev-parse --abbrev-ref": "main\n",
		"status":                 " M a.go\n",
		"ls-remote":              "abc\trefs/heads/x\n",
	}}
	repo := GitRepo{Git: git}
	if b, err := repo.CurrentBranch(); err != nil || b != "main" {
		t.Errorf("CurrentBranch = %q, %v", b, err)
	}
	if c, err := repo.HasChanges(); err != nil || !c {
		t.Errorf("HasChanges = %v, %v", c, err)
	}
	if e, err := repo.RemoteBranchExists("x"); err != nil || !e {
		t.Errorf("RemoteBranchExists = %v, %v", e, err)
	}
	git.calls = nil
	if err := repo.SyncBase("main"); err != nil {
		t.Fatalf("SyncBase: %v", err)
	}
	if want := []string{"fetch origin main", "merge --ff-only FETCH_HEAD"}; !reflect.DeepEqual(git.calls, want) {
		t.Errorf("calls = %q, want %q", git.calls, want)
	}
}

func TestGhHost(t *testing.T) {
	gh := &recRunner{answers: map[string]string{
		"pr list":   `[{"number":7,"url":"https://github.com/o/r/pull/7","state":"MERGED","headRefName":"atdd/42/u","baseRefName":"main"}]`,
		"pr create": "Creating pull request\nhttps://github.com/o/r/pull/8\n",
	}}
	host := GhHost{Gh: gh}
	pr, found, err := host.FindPR("atdd/42/u")
	if err != nil || !found || pr.Number != 7 || pr.State != "MERGED" || pr.Base != "main" {
		t.Errorf("FindPR = %+v, %v, %v", pr, found, err)
	}
	opened, err := host.OpenPR(OpenRequest{Head: "atdd/42/u", Base: "main", Title: "T", Body: "B", Label: "L"})
	if err != nil || opened.URL != "https://github.com/o/r/pull/8" || opened.Number != 8 {
		t.Errorf("OpenPR = %+v, %v", opened, err)
	}
	if err := host.LabelIssue("42", "human"); err != nil {
		t.Fatalf("LabelIssue: %v", err)
	}
	if err := host.LabelPR(7, "human"); err != nil {
		t.Fatalf("LabelPR: %v", err)
	}
	if err := host.CommentPR(7, "decide"); err != nil {
		t.Fatalf("CommentPR: %v", err)
	}
	want := []string{
		"pr list --head atdd/42/u --state all --limit 1 --json number,url,state,headRefName,baseRefName,labels",
		"label create L",
		"pr create --head atdd/42/u --base main --title T --body B --label L",
		"issue edit 42 --add-label human",
		"pr edit 7 --add-label human",
		"pr comment 7 --body decide",
	}
	if !reflect.DeepEqual(gh.calls, want) {
		t.Errorf("calls =\n%q\nwant\n%q", gh.calls, want)
	}
	empty := &recRunner{answers: map[string]string{"pr list": "[]"}}
	if _, found, err := (GhHost{Gh: empty}).FindPR("x"); found || err != nil {
		t.Errorf("FindPR on no PR = found %v err %v", found, err)
	}
}

// characterize has no issue (ticket-id "characterize"): a diagram PR closed
// unmerged labels the PR itself human and comments what to decide, once; the
// next call reports the hand-off with how to redo it, and once the review
// branch is deleted the unit runs again and opens a new PR.
func TestRun_ClosedUnmergedWithoutIssueHandsPRToHuman(t *testing.T) {
	const unit = "characterize@USE_CASE_DIAGRAM"
	branch := BranchName("characterize", unit)
	req := Request{Ticket: "characterize", Unit: unit, Title: "Use case diagram"}
	repo := &fakeRepo{branch: "main", remote: map[string]bool{branch: true}}
	host := &fakeHost{prs: map[string]PR{branch: {Number: 7, URL: "https://github.com/o/r/pull/7", State: "CLOSED", Head: branch, Base: "main"}}}
	step := Step{Repo: repo, Host: host}

	// The engine's resume check: probe, then hand off.
	r, err := step.UnitReview(req.Ticket, unit)
	if err != nil || r.Status != statemachine.ReviewClosed {
		t.Fatalf("UnitReview = %+v, %v; want closed", r, err)
	}
	if err := step.ClosedUnmerged(req.Ticket, r); err != nil {
		t.Fatalf("ClosedUnmerged: %v", err)
	}
	if len(host.labelled) != 0 {
		t.Errorf("issue labelled %q, want none (no issue)", host.labelled)
	}
	if !reflect.DeepEqual(host.prLabels, []string{"#7:human"}) {
		t.Errorf("PR labels = %q, want [#7:human]", host.prLabels)
	}
	if len(host.commented) != 1 || !strings.Contains(host.commented[0], "git push origin --delete "+branch) {
		t.Errorf("comments = %q, want one naming the branch to delete", host.commented)
	}

	// The next call: already handed off, no second label or comment; the
	// error says how to redo it.
	_, err = step.Run(req)
	var closed *statemachine.ReviewClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("err = %v, want ReviewClosedError", err)
	}
	if !strings.Contains(err.Error(), "git push origin --delete "+branch) {
		t.Errorf("err = %q, want the branch to delete", err)
	}
	if len(host.prLabels) != 1 || len(host.commented) != 1 {
		t.Errorf("labels %q comments %q, want one each (handed off once)", host.prLabels, host.commented)
	}

	// The branch deleted: the unit runs again and opens a new PR.
	delete(repo.remote, branch)
	repo.changes = true
	_, err = step.Run(req)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError (a new PR)", err)
	}
	if len(repo.committed) != 1 || len(host.opened) != 1 {
		t.Errorf("committed %q opened %v, want a new commit and PR", repo.committed, host.opened)
	}
}

// A story run resumed on a machine without the local review branch (a code PR,
// or a fix run from review comments) continues origin's branch: the new commit
// lands on top of it and the push fast-forwards the PR branch.
func TestGitRepo_CheckoutBranch_MissingLocalBranchTracksOrigin(t *testing.T) {
	r := newGitRig(t)
	const branch = "story/42-tests"
	// Another machine pushed the review branch with one commit.
	r.git(r.dir, "switch", "-c", branch)
	r.write("tests.txt", "first\n")
	r.git(r.dir, "add", "--all")
	r.git(r.dir, "commit", "--message", "first")
	r.git(r.dir, "push", "--set-upstream", "origin", branch)
	remoteTip := r.git(r.dir, "rev-parse", "HEAD")
	// This machine has no local branch of that name.
	r.git(r.dir, "switch", "main")
	r.git(r.dir, "branch", "-D", branch)
	r.git(r.dir, "update-ref", "-d", "refs/remotes/origin/"+branch)

	if err := r.repo.CheckoutBranch(branch); err != nil {
		t.Fatalf("CheckoutBranch: %v", err)
	}
	if got := r.git(r.dir, "rev-parse", "HEAD"); got != remoteTip {
		t.Fatalf("HEAD = %s, want origin's tip %s", got, remoteTip)
	}
	r.write("tests.txt", "fixed\n")
	r.git(r.dir, "add", "--all")
	r.git(r.dir, "commit", "--message", "fix")
	if err := r.repo.PushBranch(branch, "main"); err != nil {
		t.Fatalf("PushBranch: %v", err)
	}
	if n := r.git(r.origin, "rev-list", "--count", remoteTip+".."+branch); n != "1" {
		t.Errorf("origin's %s is %s commits past the old tip, want 1 (a fast-forward)", branch, n)
	}
}

// With neither a local nor an origin branch, CheckoutBranch creates it from HEAD.
func TestGitRepo_CheckoutBranch_NewBranchFromHead(t *testing.T) {
	git := &recRunner{fail: map[string]bool{"rev-parse --verify": true}}
	if err := (GitRepo{Git: git}).CheckoutBranch("story/42-code"); err != nil {
		t.Fatalf("CheckoutBranch: %v", err)
	}
	want := []string{
		"rev-parse --verify --quiet refs/heads/story/42-code",
		"ls-remote --heads origin refs/heads/story/42-code",
		"switch -c story/42-code",
	}
	if !reflect.DeepEqual(git.calls, want) {
		t.Errorf("calls =\n%q\nwant\n%q", git.calls, want)
	}
}

// dirRunner records the directory each gh call runs in.
type dirRunner struct {
	recRunner
	dirs []string
}

func (d *dirRunner) RunIn(ctx context.Context, dir string, args ...string) ([]byte, error) {
	d.dirs = append(d.dirs, dir)
	return d.Run(ctx, args...)
}

func TestGhHostRunsInTheClone(t *testing.T) {
	gh := &dirRunner{recRunner: recRunner{answers: map[string]string{"pr list": "[]"}}}
	if _, _, err := (GhHost{Gh: gh, Dir: "/the/clone"}).FindPR("x"); err != nil {
		t.Fatalf("FindPR: %v", err)
	}
	if !reflect.DeepEqual(gh.dirs, []string{"/the/clone"}) {
		t.Errorf("gh ran in %q, want the clone", gh.dirs)
	}
}

func TestGhHostRefusesARunnerThatCannotSetTheDir(t *testing.T) {
	gh := &recRunner{answers: map[string]string{"pr list": "[]"}}
	if _, _, err := (GhHost{Gh: gh, Dir: "/the/clone"}).FindPR("x"); err == nil {
		t.Fatal("FindPR: want an error, gh would run in the process cwd instead of the clone")
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran %q, want no call", gh.calls)
	}
}

// optivem/gh-optivem#312: a characterize use case PR closed unmerged labels
// the use case's ticket (Request.Issue, or Review.Issue on the engine's resume
// check), not the run's ticket id "characterize" and not the PR.
func TestRun_ClosedUnmergedLabelsTheUseCaseTicket(t *testing.T) {
	const unit = "characterize-use-case@USE_CASE_SPEC@UC-001"
	branch := BranchName("characterize", unit)
	repo := &fakeRepo{branch: "main", remote: map[string]bool{branch: true}}
	host := &fakeHost{prs: map[string]PR{branch: {Number: 7, URL: "https://github.com/o/r/pull/7", State: "CLOSED", Head: branch}}}
	step := Step{Repo: repo, Host: host}
	_, err := step.Run(Request{Ticket: "characterize", Issue: "12", Unit: unit, Title: "Characterize UC-001: spec"})
	var closed *statemachine.ReviewClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("err = %v, want ReviewClosedError", err)
	}
	r, err := step.UnitReview("characterize", unit)
	if err != nil {
		t.Fatal(err)
	}
	r.Issue = "https://github.com/o/r/issues/12"
	if err := step.ClosedUnmerged("characterize", r); err != nil {
		t.Fatal(err)
	}
	if want := []string{"12:human", "https://github.com/o/r/issues/12:human"}; !reflect.DeepEqual(host.labelled, want) {
		t.Errorf("labelled = %q, want %q", host.labelled, want)
	}
	if len(host.prLabels) != 0 {
		t.Errorf("PR labels = %q, want none (the ticket is labelled)", host.prLabels)
	}
}
