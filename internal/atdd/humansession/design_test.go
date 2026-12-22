package humansession

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// A flagged story's design is reviewed right after its tests are approved,
// before its code; a story with no flag goes straight to the code's queue.
func TestDesign_OnlyAFlaggedStoryIsReviewed(t *testing.T) {
	tr := newFakeTracker().add("1", tracker.StatusAcceptanceTestsDrafted).add("2", tracker.StatusAcceptanceTestsDrafted)
	tr.design["1"] = true
	l := &fakeLauncher{}
	res, _ := run(t, tr, &fakeWork{}, l, &script{answers: []string{"a", "y", "a", "y", "a"}}, 0)
	if want := []string{"#1 review-acceptance-tests", "#1 review-design", "#2 review-acceptance-tests"}; !slices.Equal(l.opened, want) {
		t.Errorf("opened %v, want %v", l.opened, want)
	}
	want := []string{"#1 Acceptance Tests In Review", "#1 Acceptance Tests Approved", "#1 Design Drafted", "#1 Design In Review", "#1 Design Approved",
		"#2 Acceptance Tests In Review", "#2 Acceptance Tests Approved"}
	if !slices.Equal(tr.moves, want) {
		t.Errorf("moves %v, want %v", tr.moves, want)
	}
	if res.Tickets[0].To != tracker.StatusDesignDrafted {
		t.Errorf("result %+v", res.Tickets[0])
	}
}

func TestDesign_NotFinishedGoesBackToDesignDrafted(t *testing.T) {
	tr := newFakeTracker().add("1", tracker.StatusDesignDrafted)
	run(t, tr, &fakeWork{}, &fakeLauncher{}, &script{answers: []string{"n", ""}}, 0)
	if tr.status["1"] != tracker.StatusDesignDrafted {
		t.Errorf("status %q", tr.status["1"])
	}
}

// bodyBoard is a board whose ticket has a body.
type bodyBoard struct {
	storyTestsBoard
	body string
}

func (b *bodyBoard) ReadBody(context.Context, tracker.Issue) (string, error) { return b.body, nil }
func (b *bodyBoard) WriteBody(_ context.Context, _ tracker.Issue, body string) error {
	b.body = body
	return nil
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// designRig is the session's real work in a clone of a bare origin.
func designRig(t *testing.T) (*RealWork, *bodyBoard, Review, orchestrate.Ticket) {
	t.Helper()
	root := t.TempDir()
	origin, dir := filepath.Join(root, "origin.git"), filepath.Join(root, "repo")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", origin)
	gitIn(t, root, "init", "-q", "-b", "main", dir)
	for _, kv := range [][2]string{{"user.email", "t@example.com"}, {"user.name", "t"}, {"core.autocrlf", "false"}, {"commit.gpgsign", "false"}} {
		gitIn(t, dir, "config", kv[0], kv[1])
	}
	if err := os.MkdirAll(filepath.Join(dir, "st"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "st", "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	gitIn(t, dir, "remote", "add", "origin", origin)
	gitIn(t, dir, "push", "-q", "-u", "origin", "main")
	gitIn(t, dir, "remote", "set-head", "origin", "main")
	b := &bodyBoard{body: tracker.SetDesignNote("## Description\n\nPay.\n", tracker.NewDesignNote([]string{"new module: payments"}), "")}
	cfg := &projectconfig.Config{SystemTest: projectconfig.TierSpec{Path: "st"}}
	w, err := NewWork(&orchestrate.Real{Cfg: cfg, Dir: dir, Tracker: b, Exec: orchestrate.RunCommand, Out: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(Reviews(), func(r Review) bool { return r.Name == DesignReview })
	return w, b, Reviews()[i], orchestrate.Ticket{ID: "7", Title: "Pay by card!", Handle: "h7"}
}

const adr7 = "docs/adr/7-pay-by-card.md"

func fillDesign(t *testing.T, w *RealWork) {
	t.Helper()
	raw, err := os.ReadFile(w.file(adr7))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(raw), "## Dependencies\n", "## Dependencies\n\nOrders depends on payments.\n", 1)
	s = strings.Replace(s, "## Test strategy\n", "## Test strategy\n\nA contract test.\n", 1)
	if err := os.WriteFile(w.file(adr7), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestApproveDesign_CommitsTheNoteAsAnADR(t *testing.T) {
	w, b, r, tk := designRig(t)
	ctx := context.Background()
	job, err := w.Prepare(ctx, r, tk)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(job.MayChange, []string{adr7}) {
		t.Fatalf("may change %v", job.MayChange)
	}
	if err := w.Approve(ctx, r, job); err == nil || !strings.Contains(err.Error(), "Dependencies, Test strategy") {
		t.Fatalf("an incomplete note is not approved: %v", err)
	}
	fillDesign(t, w)
	if err := w.Approve(ctx, r, job); err != nil {
		t.Fatal(err)
	}
	got := gitIn(t, w.dir, "show", "origin/main:"+adr7)
	for _, want := range []string{"# Pay by card! (#7)", adrAccepted, "## Boundaries\n\n- new module: payments", "Orders depends on payments."} {
		if !strings.Contains(got, want) {
			t.Errorf("the pushed ADR misses %q:\n%s", want, got)
		}
	}
	if s := gitIn(t, w.dir, "log", "-1", "--format=%s"); s != "Design for #7 Pay by card!" {
		t.Errorf("commit %q", s)
	}
	if tracker.DesignPending(b.body) || !strings.Contains(b.body, adr7) || !strings.Contains(b.body, "### Dependencies\n\nOrders depends on payments.") {
		t.Errorf("the ticket's note is not the approved one:\n%s", b.body)
	}
	if s := gitIn(t, w.dir, "status", "--porcelain"); s != "" {
		t.Errorf("the checkout is not clean: %s", s)
	}
}

func TestApproveDesign_RefusesOtherFiles(t *testing.T) {
	w, b, r, tk := designRig(t)
	job, err := w.Prepare(context.Background(), r, tk)
	if err != nil {
		t.Fatal(err)
	}
	fillDesign(t, w)
	if err := os.WriteFile(w.file("st/a.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Approve(context.Background(), r, job); err == nil || !strings.Contains(err.Error(), "st/a.txt") || !tracker.DesignPending(b.body) {
		t.Errorf("err %v", err)
	}
}

// A push that failed leaves the design unapproved; not finished then keeps
// the text on the ticket and the checkout clean.
func TestKeepDesign_AfterAFailedPush(t *testing.T) {
	w, b, r, tk := designRig(t)
	ctx := context.Background()
	job, err := w.Prepare(ctx, r, tk)
	if err != nil {
		t.Fatal(err)
	}
	fillDesign(t, w)
	head, origin := gitIn(t, w.dir, "rev-parse", "HEAD"), gitIn(t, w.dir, "remote", "get-url", "origin")
	gitIn(t, w.dir, "remote", "set-url", "origin", origin+"-gone")
	if err := w.Approve(ctx, r, job); err == nil || !tracker.DesignPending(b.body) {
		t.Fatalf("a failed push does not approve the design: %v", err)
	}
	kept, err := w.Keep(ctx, r, job)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(kept, "Design Note") || !strings.Contains(b.body, "A contract test.") || !tracker.DesignPending(b.body) {
		t.Errorf("kept %q, ticket:\n%s", kept, b.body)
	}
	if s := gitIn(t, w.dir, "status", "--porcelain"); s != "" || gitIn(t, w.dir, "rev-parse", "HEAD") != head {
		t.Errorf("the checkout is not back where it was: %s", s)
	}
}
