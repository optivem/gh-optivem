package humansession

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// A session that ends after a failed push leaves a commit that never reached
// trunk: the next session's approve pushes it, and never approves the design
// while the push fails.
func TestApproveDesign_AfterARestartPushesThePendingCommit(t *testing.T) {
	w, b, r, tk := designRig(t)
	ctx := context.Background()
	job, err := w.Prepare(ctx, r, tk)
	if err != nil {
		t.Fatal(err)
	}
	fillDesign(t, w)
	origin := gitIn(t, w.dir, "remote", "get-url", "origin")
	gitIn(t, w.dir, "remote", "set-url", "origin", origin+"-gone")
	if err := w.Approve(ctx, r, job); err == nil {
		t.Fatal("the push must fail")
	}
	// A new session has a new job, twice: origin still gone, then back.
	if job, err = w.Prepare(ctx, r, tk); err != nil {
		t.Fatal(err)
	}
	if err := w.Approve(ctx, r, job); err == nil || !tracker.DesignPending(b.body) {
		t.Fatalf("approved with the ADR not on trunk: %v", err)
	}
	gitIn(t, w.dir, "remote", "set-url", "origin", origin)
	if job, err = w.Prepare(ctx, r, tk); err != nil {
		t.Fatal(err)
	}
	if err := w.Approve(ctx, r, job); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, w.dir, "ls-tree", "--name-only", "-r", "origin/main"); !strings.Contains(got, adr7) || tracker.DesignPending(b.body) {
		t.Errorf("the ADR is not on trunk (%q), or the design is not approved", got)
	}
}

// Not finished in a new session undoes the commit that never reached trunk.
func TestKeepDesign_AfterARestartUndoesThePendingCommit(t *testing.T) {
	w, b, r, tk := designRig(t)
	ctx := context.Background()
	job, err := w.Prepare(ctx, r, tk)
	if err != nil {
		t.Fatal(err)
	}
	fillDesign(t, w)
	head := gitIn(t, w.dir, "rev-parse", "HEAD")
	gitIn(t, w.dir, "remote", "set-url", "origin", "gone")
	if err := w.Approve(ctx, r, job); err == nil {
		t.Fatal("the push must fail")
	}
	if job, err = w.Prepare(ctx, r, tk); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Keep(ctx, r, job); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, w.dir, "rev-parse", "HEAD"); got != head || gitIn(t, w.dir, "status", "--porcelain") != "" || !strings.Contains(b.body, "A contract test.") {
		t.Errorf("HEAD %s, want %s and a clean checkout; ticket:\n%s", got, head, b.body)
	}
}

// Text before the note's first heading, or a note with no heading at all, is
// kept by both answers.
func TestDesign_KeepsFreeText(t *testing.T) {
	ctx := context.Background()
	t.Run("not finished, prose only", func(t *testing.T) {
		w, b, r, tk := designRig(t)
		b.body = tracker.SetDesignNote("## Description\n\nPay.\n", "Split payments out of orders.", "")
		job, err := w.Prepare(ctx, r, tk)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Keep(ctx, r, job); err != nil || !strings.Contains(b.body, "Split payments out of orders.") {
			t.Errorf("%v, ticket:\n%s", err, b.body)
		}
	})
	t.Run("approve, a lead before the headings", func(t *testing.T) {
		w, b, r, tk := designRig(t)
		note, _ := tracker.DesignNote(b.body)
		b.body = tracker.SetDesignNote(b.body, "Why now: the old provider stops.\n\nStatus: draft of Monday\n\n"+note, "")
		job, err := w.Prepare(ctx, r, tk)
		if err != nil {
			t.Fatal(err)
		}
		fillDesign(t, w)
		if err := w.Approve(ctx, r, job); err != nil {
			t.Fatal(err)
		}
		adr := gitIn(t, w.dir, "show", "origin/main:"+adr7)
		for _, want := range []string{"Why now: the old provider stops.", "Status: draft of Monday"} {
			if !strings.Contains(b.body, want) || !strings.Contains(adr, want) {
				t.Errorf("%q is lost; ticket:\n%s\nADR:\n%s", want, b.body, adr)
			}
		}
	})
	t.Run("not finished, a single # line stays in the section", func(t *testing.T) {
		w, b, r, tk := designRig(t)
		job, err := w.Prepare(ctx, r, tk)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(w.file(adr7))
		if err := os.WriteFile(w.file(adr7), append(raw, "\n# Later\n\nTwo providers.\n"...), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Keep(ctx, r, job); err != nil {
			t.Fatal(err)
		}
		if note, _ := tracker.DesignNote(b.body); !strings.Contains(note, "Two providers.") {
			t.Errorf("the section ends early:\n%s", b.body)
		}
	})
}

// drafts is a drafter that answers reply and keeps the prompts it got.
type drafts struct {
	reply   string
	err     error
	prompts []string
}

func (d *drafts) run(_ context.Context, prompt string) (string, error) {
	d.prompts = append(d.prompts, prompt)
	return d.reply, d.err
}

const draftReply = "Approved: `docs/adr/x.md`\n\n### Boundaries\n\nPayments owns the provider.\n\n### Dependencies\n\nOrders depends on payments.\n\n### Test strategy\n\nA contract test.\n"

// The note is drafted before the review opens, on the ticket and in the file,
// and it still waits for the person's approval (optivem/gh-optivem#563).
func TestPrepareDesign_DraftsTheNoteAndNeverApproves(t *testing.T) {
	w, b, r, tk := designRig(t)
	b.body = strings.Replace(b.body, "Pay.\n", "Pay ${amount} by card.\n", 1)
	d := &drafts{reply: draftReply}
	w.DraftDesign = d.run
	job, err := w.Prepare(context.Background(), r, tk)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.prompts) != 1 || !strings.Contains(d.prompts[0], "new module: payments") || !strings.Contains(d.prompts[0], "Pay ${amount} by card.") {
		t.Fatalf("prompts %q", d.prompts)
	}
	note, _ := tracker.DesignNote(b.body)
	if m := tracker.MissingDesignParts(note); len(m) != 0 || !tracker.DesignPending(b.body) {
		t.Errorf("missing %v, pending %v:\n%s", m, tracker.DesignPending(b.body), b.body)
	}
	raw, err := os.ReadFile(w.file(adr7))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{adrProposed, "- new module: payments", "Payments owns the provider.", "A contract test."} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the file lacks %q:\n%s", want, raw)
		}
	}
	if s := gitIn(t, w.dir, "log", "--format=%s"); s != "init" {
		t.Errorf("drafting committed something: %s", s)
	}

	// Not finished, then taken again: a complete note is not drafted again.
	if _, err := w.Keep(context.Background(), r, job); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Prepare(context.Background(), r, tk); err != nil || len(d.prompts) != 1 {
		t.Errorf("%v, drafted %d times, want 1", err, len(d.prompts))
	}
}

// A drafter that fails is reported and the review opens with the note as it
// is, which approve still refuses.
func TestPrepareDesign_AFailedDraftIsReported(t *testing.T) {
	w, b, r, tk := designRig(t)
	var out bytes.Buffer
	w.out, w.DraftDesign = &out, (&drafts{err: errors.New("no claude")}).run
	before := b.body
	job, err := w.Prepare(context.Background(), r, tk)
	if err != nil {
		t.Fatal(err)
	}
	if b.body != before || !strings.Contains(out.String(), "warning") || !strings.Contains(out.String(), "no claude") {
		t.Errorf("out %q, ticket:\n%s", out.String(), b.body)
	}
	if err := w.Approve(context.Background(), r, job); err == nil {
		t.Error("an empty note is not approved")
	}
}

// The drafter can read and nothing else.
func TestDrafterArgs_ReadOnly(t *testing.T) {
	args := DrafterArgs()
	// --allowedTools would approve reads outside the checkout too.
	if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--allowed") }) {
		t.Errorf("args %v", args)
	}
	if !slices.Contains(args, "--tools=Read,Glob,Grep") || !slices.Contains(args, "dontAsk") || !slices.Contains(args, "-p") {
		t.Errorf("args %v", args)
	}
}

// What a person writes on the ticket while the drafter runs stays, whether it
// answers or fails (optivem/gh-optivem#563).
func TestPrepareDesign_KeepsWhatAPersonWroteMeanwhile(t *testing.T) {
	for name, draftErr := range map[string]error{"drafted": nil, "failed": errors.New("no claude")} {
		t.Run(name, func(t *testing.T) {
			w, b, r, tk := designRig(t)
			w.DraftDesign = func(context.Context, string) (string, error) {
				b.body = strings.Replace(b.body, "- new module: payments\n", "- new module: payments, mine\n", 1)
				b.body = strings.Replace(b.body, "### Dependencies\n", "### Dependencies\n\nMy own dependency.\n", 1)
				return draftReply, draftErr
			}
			if _, err := w.Prepare(context.Background(), r, tk); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(w.file(adr7))
			if err != nil {
				t.Fatal(err)
			}
			for where, text := range map[string]string{"ticket": b.body, "file": string(raw)} {
				for _, want := range []string{"payments, mine", "My own dependency."} {
					if !strings.Contains(text, want) {
						t.Errorf("the %s lost %q:\n%s", where, want, text)
					}
				}
				if strings.Contains(text, "Orders depends") || strings.Contains(text, "Payments owns") || strings.Contains(text, "A contract test.") != (draftErr == nil) {
					t.Errorf("the %s: only the empty part is drafted:\n%s", where, text)
				}
			}
		})
	}
	t.Run("approved or cleared", func(t *testing.T) {
		for _, body := range []string{"## Description\n\nPay.\n", "## Description\n\nPay.\n\n## Design Note\n\nApproved: `docs/adr/7.md`\n\n### Boundaries\n\nmine\n"} {
			w, b, r, tk := designRig(t)
			w.DraftDesign = func(context.Context, string) (string, error) { b.body = body; return draftReply, nil }
			if _, err := w.Prepare(context.Background(), r, tk); err != nil {
				t.Fatal(err)
			}
			if b.body != body {
				t.Errorf("the ticket changed:\n%s", b.body)
			}
		}
	})
}

// A drafter that hangs is stopped at the limit and reported, and the review
// still opens (optivem/gh-optivem#563).
func TestPrepareDesign_AHungDrafterIsStopped(t *testing.T) {
	w, b, r, tk := designRig(t)
	var out bytes.Buffer
	w.out, w.draftLimit = &out, 20*time.Millisecond
	w.DraftDesign = func(ctx context.Context, _ string) (string, error) {
		select {
		case <-ctx.Done():
			return "", errors.New("killed")
		case <-time.After(time.Minute):
			return draftReply, nil
		}
	}
	before := b.body
	if _, err := w.Prepare(context.Background(), r, tk); err != nil {
		t.Fatal(err)
	}
	if b.body != before || !strings.Contains(out.String(), "warning") || !strings.Contains(out.String(), "no draft within 20ms") {
		t.Errorf("out %q, ticket:\n%s", out.String(), b.body)
	}
}

func TestDrafterFailed_SaysWhatClaudeSaid(t *testing.T) {
	exit := errors.New("exit status 1")
	for _, tc := range [][3]string{{"on stdout", "", "on stdout"}, {"half a draft", "on stderr", "on stderr"}} {
		if err := drafterFailed(exit, tc[0], tc[1]); !errors.Is(err, exit) || !strings.Contains(err.Error(), tc[2]) {
			t.Errorf("%q: %v", tc, err)
		}
	}
}
