package actions

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// fakeHandoff records the labels and comments.
type fakeHandoff struct {
	labels, comments []string
}

func (f *fakeHandoff) LabelIssue(issue, label string) error {
	f.labels = append(f.labels, issue+":"+label)
	return nil
}

func (f *fakeHandoff) CommentIssue(issue, body string) error {
	f.comments = append(f.comments, issue+":"+body)
	return nil
}

func handoffCtx(ticket string) *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "characterize")
	ctx.Set(CtxKeyUseCaseID, "UC-001")
	if ticket != "" {
		ctx.Set(CtxKeyHumanTicket, ticket)
	}
	ctx.Params["gate"] = "Verify tests pass (the characterization fixer's retry)"
	ctx.Params["decision"] = "is the test or the criterion wrong?"
	return ctx
}

// handoffRepo is a characterize repo (system + system-test) with a bare
// origin, its start commits recorded, on a use case's review branch.
func handoffRepo(t *testing.T) (root, base, review string, h *fakeHandoff, a actions, ctx *statemachine.Context) {
	t.Helper()
	root = gitRepo(t, baseRepoFiles)
	// hand-to-human commits through the real git (not runGit's -c identity),
	// so the repo needs its own identity: CI runners have none globally.
	runGit(t, root, "config", "user.name", "t")
	runGit(t, root, "config", "user.email", "t@example.com")
	runGit(t, root, "config", "commit.gpgsign", "false")
	base = strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"))
	origin := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, root, "init", "--bare", "-q", origin)
	runGit(t, root, "remote", "add", "origin", origin)
	runGit(t, root, "push", "-q", "origin", base)
	runGit(t, root, "remote", "set-head", "origin", base)
	h = &fakeHandoff{}
	a = newActions(Deps{Config: characterizeConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Handoff: h})
	ctx = recordedCtx(t, a)
	for k, v := range handoffCtx("https://github.com/o/r/issues/5").State {
		ctx.Set(k, v)
	}
	ctx.Params = handoffCtx("").Params
	ctx.Set(CtxKeyReviewBase, base)
	review = prstep.BranchName("characterize", CharacterizeTestsUnitPrefix+"UC-001")
	runGit(t, root, "switch", "-q", "-c", review)
	return root, base, review, h, a, ctx
}

// optivem/gh-optivem#289: hand-to-human labels the ticket human, comments the
// gate, the failure (masked) and the decision, parks only the test-side
// changes on a pushed branch (a stray file outside the write scope is left
// alone), switches back to the base and ends the call with
// HandedToHumanError; a second hand-off parks on a new branch.
func TestHandToHuman(t *testing.T) {
	root, base, _, h, a, ctx := handoffRepo(t)
	writeRepoFile(t, root, "system-test/at/UC001Test.java", "class UC001Test {}\n")
	writeRepoFile(t, root, "stray.txt", "not in scope\n")
	ctx.Set("verify_failure_output", "UC001Test.shouldX: expected 100 but was 90\nGH_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123")
	o := a.handToHuman(ctx)
	var handed *statemachine.HandedToHumanError
	if !errors.As(o.Err, &handed) {
		t.Fatalf("err = %v, want HandedToHumanError", o.Err)
	}
	if want := "https://github.com/o/r/issues/5:human"; len(h.labels) != 1 || h.labels[0] != want {
		t.Errorf("labels = %q, want [%q]", h.labels, want)
	}
	park := prstep.BranchName("characterize", "human@UC-001")
	if len(h.comments) != 1 {
		t.Fatalf("comments = %q, want one", h.comments)
	}
	for _, want := range []string{"Verify tests pass", "expected 100 but was 90", "is the test or the criterion wrong?", park, "Remove the `human` label"} {
		if !strings.Contains(h.comments[0], want) {
			t.Errorf("comment misses %q:\n%s", want, h.comments[0])
		}
	}
	if strings.Contains(h.comments[0], "ghp_abcdef") {
		t.Errorf("comment leaks a token:\n%s", h.comments[0])
	}
	if handed.Branch != park {
		t.Errorf("parked on %q, want %q", handed.Branch, park)
	}
	if got := strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD")); got != base {
		t.Errorf("checked out %q after the hand-off, want the base %q", got, base)
	}
	if files := runGit(t, root, "show", "--name-only", "--format=", park); !strings.Contains(files, "system-test/at/UC001Test.java") || strings.Contains(files, "stray.txt") {
		t.Errorf("parked files = %q, want the test only", files)
	}
	if out := runGit(t, root, "ls-remote", "origin", park); !strings.Contains(out, park) {
		t.Errorf("parking branch %s not pushed", park)
	}

	// A second hand-off for the same use case keeps the first branch.
	writeRepoFile(t, root, "system-test/at/UC001bTest.java", "class UC001bTest {}\n")
	if o := a.handToHuman(ctx); !errors.As(o.Err, &handed) || handed.Branch != park+"-2" {
		t.Errorf("second hand-off: err %v, branch %q; want %s-2", o.Err, handed.Branch, park)
	}
}

// A system-code edit during the failing loop: the safety check fails, so the
// run halts as before (no label, no comment, nothing pushed).
func TestHandToHuman_SystemChangeHaltsAndPushesNothing(t *testing.T) {
	root, _, _, h, a, ctx := handoffRepo(t)
	writeRepoFile(t, root, "system/monolith/App.java", "class App { int hacked; }\n")
	writeRepoFile(t, root, "system-test/at/UC001Test.java", "class UC001Test {}\n")
	if o := a.handToHuman(ctx); o.Err != nil {
		t.Fatalf("err = %v, want none (the halt follows)", o.Err)
	}
	if len(h.labels)+len(h.comments) != 0 {
		t.Errorf("labels %q comments %q, want none", h.labels, h.comments)
	}
	if out := strings.TrimSpace(runGit(t, root, "ls-remote", "--heads", "origin", "atdd/*")); out != "" {
		t.Errorf("pushed %q, want nothing", out)
	}
}

// With a clean tree, the review branch's committed layers are pushed and
// named in the comment.
func TestHandToHuman_CleanTreePushesTheReviewBranch(t *testing.T) {
	root, base, review, h, a, ctx := handoffRepo(t)
	writeRepoFile(t, root, "system-test/at/UC001Test.java", "class UC001Test {}\n")
	commitAll(t, root, "EXTERNAL SYSTEMS (UC-001)")
	o := a.handToHuman(ctx)
	var handed *statemachine.HandedToHumanError
	if !errors.As(o.Err, &handed) || handed.Branch != review {
		t.Fatalf("err = %v, want HandedToHumanError on %s", o.Err, review)
	}
	if out := runGit(t, root, "ls-remote", "origin", review); !strings.Contains(out, review) {
		t.Errorf("review branch %s not pushed", review)
	}
	if len(h.comments) != 1 || !strings.Contains(h.comments[0], review) {
		t.Errorf("comment = %q, want the review branch named", h.comments)
	}
	if got := strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD")); got != base {
		t.Errorf("checked out %q, want %q", got, base)
	}
}

func TestMaskFailure(t *testing.T) {
	t.Setenv("MY_API_KEY", "s3cr3tvalue")
	got := maskFailure("password: hunter22\nauth with s3cr3tvalue\nkey AKIAABCDEFGHIJKLMNOP\nok line")
	for _, leak := range []string{"hunter22", "s3cr3tvalue", "AKIAABCDEFGHIJKLMNOP"} {
		if strings.Contains(got, leak) {
			t.Errorf("masked = %q, leaks %q", got, leak)
		}
	}
	if !strings.Contains(got, "ok line") {
		t.Errorf("masked = %q, lost the plain line", got)
	}
}

// Without a ticket in State the hand-off does nothing: the flow goes on to
// its halt, as before.
func TestHandToHuman_NoTicketHalts(t *testing.T) {
	h := &fakeHandoff{}
	a := newActions(Deps{Stdout: &bytes.Buffer{}, Handoff: h})
	if o := a.handToHuman(handoffCtx("")); o.Err != nil {
		t.Fatalf("err = %v, want none (the halt follows)", o.Err)
	}
	if len(h.labels)+len(h.comments) != 0 {
		t.Errorf("labels %q comments %q, want none", h.labels, h.comments)
	}
	ctx := handoffCtx("5")
	delete(ctx.Params, "decision")
	if o := a.handToHuman(ctx); o.Err == nil {
		t.Error("no decision param: want an error")
	}
}

// The whole failure is masked before its tail is taken: a PEM block whose
// BEGIN line falls outside the tail, a dangling one, JSON-quoted secrets and
// Authorization header values never reach the comment.
func TestMaskFailure_MasksBeforeTheTail(t *testing.T) {
	keyLines := []string{"MIIEvQIBADANBgkqhkiG9w0BAQEFAASC", "BKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj", "MqzD6xJ1rN0wyVqP8sS3kQ4mQ2sQ9a8Z"}
	var b strings.Builder
	b.WriteString("-----BEGIN PRIVATE KEY-----\n")
	for i := 0; i < handoffFailureMaxLines; i++ {
		b.WriteString(keyLines[i%len(keyLines)] + "\n")
	}
	b.WriteString("-----END PRIVATE KEY-----\nafter the key\n")
	for name, tc := range map[string]struct {
		in    string
		leaks []string
		keeps string
	}{
		"PEM block cut by the tail": {b.String(), keyLines, "after the key"},
		"dangling PEM, no BEGIN":    {"log line\n" + strings.Join(keyLines, "\n") + "\n-----END RSA PRIVATE KEY-----\nnext", keyLines, "log line"},
		"certificate PEM":           {"-----BEGIN CERTIFICATE-----\n" + keyLines[0] + "\n-----END CERTIFICATE-----\nok", keyLines[:1], "ok"},
		"JSON-quoted secrets":       {`{"password":"hunter22","api_token": "tok-abc123", "Secret": 12345678, "name":"keep"}`, []string{"hunter22", "tok-abc123", "12345678"}, `"name":"keep"`},
		"Authorization headers":     {"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig\nauthorization: Basic dXNlcjpwYXNzd29yZA==\nplain", []string{"eyJhbGciOiJIUzI1NiJ9", "dXNlcjpwYXNzd29yZA=="}, "plain"},
		"bare bearer token":         {`curl -H "X: Bearer abcdefgh12345678" failed`, []string{"abcdefgh12345678"}, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			got := maskFailure(tc.in)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("masked = %q, leaks %q", got, leak)
				}
			}
			if !strings.Contains(got, tc.keeps) {
				t.Errorf("masked = %q, lost %q", got, tc.keeps)
			}
		})
	}
}

// optivem/gh-optivem#322: a story changes the system code by design, so its
// hand-off skips the characterize safety checks, parks every changed file of
// the story (worked on the current branch, optivem/gh-optivem#397: no story
// branch) on a parking branch and stays on the base.
func TestHandToHuman_StoryParksItsWork(t *testing.T) {
	root, base, _, h, a, ctx := handoffRepo(t)
	ctx.Set("ticket-kind", "story")
	ctx.Set("ticket-id", "42")
	ctx.Set(CtxKeyUseCaseID, "")
	writeRepoFile(t, root, "system/monolith/App.java", "class App { int gift; }\n")
	o := a.handToHuman(ctx)
	var handed *statemachine.HandedToHumanError
	if !errors.As(o.Err, &handed) {
		t.Fatalf("err = %v, want HandedToHumanError", o.Err)
	}
	if len(h.labels) != 1 {
		t.Errorf("labels = %q, want the story's ticket labelled human", h.labels)
	}
	park := prstep.BranchName("42", "human@ticket")
	if handed.Branch != park {
		t.Errorf("parked on %q, want %q", handed.Branch, park)
	}
	if files := runGit(t, root, "show", "--name-only", "--format=", park); !strings.Contains(files, "system/monolith/App.java") {
		t.Errorf("parked files = %q, want the system change", files)
	}
	if got := strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD")); got != base {
		t.Errorf("checked out %q after the hand-off, want the base %q", got, base)
	}
}
