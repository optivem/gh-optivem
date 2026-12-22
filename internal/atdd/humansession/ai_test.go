package humansession

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// replies returns a fake claude run that answers with each reply in turn and
// records the prompts.
func replies(prompts *[]string, rs ...string) func(context.Context, string, []string, []string) (string, error) {
	return func(_ context.Context, _ string, _ []string, args []string) (string, error) {
		*prompts = append(*prompts, args[len(args)-1])
		if args[1] != "-p" {
			return "", os.ErrInvalid
		}
		r := rs[0]
		if len(rs) > 1 {
			rs = rs[1:]
		}
		return r, nil
	}
}

func aiRun(t *testing.T, tr *fakeTracker, w *fakeWork, ai *AIReviewer) (Result, string) {
	t.Helper()
	var out bytes.Buffer
	ai.Person, ai.Out = AIReviewerPerson("ann"), &out
	res, err := New(Deps{Tracker: tr, Work: w, Launcher: ai, Prompter: ai, Person: ai.Person, Out: &out}, Options{}).Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	return res, out.String()
}

func TestAIReviewer_ApprovesAndTheTicketSaysItWasTheAI(t *testing.T) {
	tr := newFakeTracker().add("7", tracker.StatusAcceptanceTestsDrafted).add("8", tracker.StatusAcceptanceTestsDrafted)
	w := &fakeWork{}
	var prompts []string
	dir := t.TempDir()
	ai := &AIReviewer{LogDir: dir, run: replies(&prompts, "Looks right.\nVERDICT: approve")}
	res, _ := aiRun(t, tr, w, ai)
	if len(res.Tickets) != 2 || tr.status["7"] != tracker.StatusAcceptanceTestsApproved || tr.status["8"] != tracker.StatusAcceptanceTestsApproved {
		t.Fatalf("both tickets approved without a person: %+v %v", res.Tickets, tr.status)
	}
	if !strings.Contains(prompts[0], "You are the AI reviewer") || !strings.Contains(prompts[0], "VERDICT: approve") {
		t.Errorf("the prompt tells the AI it reviews alone:\n%s", prompts[0])
	}
	if !strings.Contains(strings.Join(tr.comments["7"], "\n"), "Approved by ann (AI reviewer)") {
		t.Errorf("the approve names the AI reviewer: %v", tr.comments["7"])
	}
	if got := PickUp(AIReviewerPerson("ann")); got != "ann (AI reviewer) in the "+DeveloperSession || pickedUpBy(got, "ann") {
		t.Errorf("the AI's pick-up %q names the AI, and is never taken for ann's own", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "7-review-acceptance-tests-0.reply.md")); err != nil {
		t.Errorf("the reply is kept: %v", err)
	}
}

func TestAIReviewer_NotFinishedWritesItsNote(t *testing.T) {
	tr := newFakeTracker().add("9", tracker.StatusAcceptanceTestsBlocked)
	w := &fakeWork{}
	var prompts []string
	res, _ := aiRun(t, tr, w, &AIReviewer{run: replies(&prompts, "VERDICT: not finished: the second criterion has no test")})
	if res.Tickets[0].Outcome != OutcomeNotFinished || tr.status["9"] != tracker.StatusAcceptanceTestsBlocked {
		t.Errorf("result %+v, status %q", res.Tickets[0], tr.status["9"])
	}
	c := strings.Join(tr.comments["9"], "\n")
	if !strings.Contains(c, "AI reviewer: the second criterion has no test") || !strings.Contains(c, "ann (AI reviewer) left") {
		t.Errorf("comment:\n%s", c)
	}
}

// A failed check after its approve sends the review back to it once with the
// failure; a second failure leaves the ticket not finished.
func TestAIReviewer_AFailedCheckIsFixedOnceThenNotFinished(t *testing.T) {
	tr := newFakeTracker().add("8", tracker.StatusCodeBlocked)
	w := &fakeWork{failOnce: map[string]bool{"8": true}}
	var prompts []string
	aiRun(t, tr, w, &AIReviewer{run: replies(&prompts, "VERDICT: approve")})
	if len(prompts) != 2 || !strings.Contains(prompts[1], "the story's tests fail") {
		t.Fatalf("the second run gets the failure: %d runs", len(prompts))
	}
	if tr.status["8"] != tracker.StatusDevelopmentDone {
		t.Errorf("fixed on the second run: status %q", tr.status["8"])
	}

	tr = newFakeTracker().add("8", tracker.StatusCodeBlocked)
	w = &fakeWork{failOnce: map[string]bool{"8": true}}
	ai := &AIReviewer{run: replies(&prompts, "VERDICT: approve")}
	ai.MaxReopens = 1
	// Fails twice: the fake fails once per failOnce entry, so set it again on
	// the reopen.
	ai.run = func(ctx context.Context, dir string, env, args []string) (string, error) {
		w.failOnce["8"] = true
		return "VERDICT: approve", nil
	}
	res, _ := aiRun(t, tr, w, ai)
	if res.Tickets[0].Outcome != OutcomeNotFinished || !strings.Contains(strings.Join(tr.comments["8"], "\n"), "still failed") {
		t.Errorf("result %+v, comments %v", res.Tickets[0], tr.comments["8"])
	}
}

func TestParseVerdict(t *testing.T) {
	for _, c := range []struct {
		reply   string
		approve bool
		note    string
		err     bool
	}{
		{"ok\nVERDICT: approve", true, "", false},
		{"VERDICT: approve\nthen\nVERDICT: not finished: a test checks no outcome", false, "a test checks no outcome", false},
		{"verdict: Not Finished - names unclear", false, "names unclear", false},
		{"I approve.", false, "", true},
		{"", false, "", true},
	} {
		approve, note, err := ParseVerdict(c.reply)
		if (err != nil) != c.err || approve != c.approve || note != c.note {
			t.Errorf("%q: %v %q %v", c.reply, approve, note, err)
		}
	}
}

// A reply with no verdict leaves the ticket held, never approved.
func TestAIReviewer_NoVerdictIsAnError(t *testing.T) {
	tr := newFakeTracker().add("7", tracker.StatusAcceptanceTestsDrafted)
	var prompts []string
	ai := &AIReviewer{Person: AIReviewerPerson("ann"), run: replies(&prompts, "I think it is fine.")}
	_, err := New(Deps{Tracker: tr, Work: &fakeWork{}, Launcher: ai, Prompter: ai, Person: ai.Person}, Options{}).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "VERDICT") {
		t.Errorf("err %v", err)
	}
	if tr.status["7"] != tracker.StatusAcceptanceTestsInReview || slices.Contains(tr.moves, "#7 "+tracker.StatusAcceptanceTestsApproved) {
		t.Errorf("status %q, moves %v", tr.status["7"], tr.moves)
	}
}

func TestAIReviewer_AnUnknownQuestionIsAnError(t *testing.T) {
	if _, err := (&AIReviewer{}).Ask("Delete everything?"); err == nil {
		t.Error("an unknown question is an error, never a guess")
	}
}

// In AI mode every review's prompt leads with the AI reviewer's instructions,
// ends with the verdict it must give, and nowhere words a rule or step for a
// person (optivem/gh-optivem#579).
func TestAIReviewer_ThePromptIsWordedForAnAI(t *testing.T) {
	for _, r := range Reviews() {
		var prompts []string
		ai := &AIReviewer{Person: AIReviewerPerson("ann"), run: replies(&prompts, "VERDICT: approve")}
		job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "12", Title: "Cancel an order"}, MayChange: []string{"system-test"},
			Values: map[string]string{orchestrate.OutputTestNames: "a.Test1,a.Test2"}, Failure: "story-tests-pass: red"}
		if err := ai.Open(context.Background(), r, job); err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
		p := prompts[0]
		if !strings.HasPrefix(p, "You are the AI reviewer") {
			t.Errorf("%s: the prompt must lead with the AI reviewer's instructions, starts %q", r.Name, p[:min(80, len(p))])
		}
		if !strings.HasSuffix(strings.TrimSpace(p), "VERDICT: not finished: <what is left, in one sentence>") {
			t.Errorf("%s: the prompt must end with the verdict lines", r.Name)
		}
		for _, want := range []string{"#12 Cancel an order", "system-test", "a.Test1, a.Test2", "story-tests-pass: red", "never set the ticket's status"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: prompt misses %q", r.Name, want)
			}
		}
		for _, banned := range []string{"ann (", "/exit", "tell them", "asks them", "agrees to", "are happy", "Ask the"} {
			if strings.Contains(p, banned) {
				t.Errorf("%s: the prompt words a step for a person: %q", r.Name, banned)
			}
		}
	}
}

// A reply with no verdict gets exactly one follow-up, in the same
// conversation, that asks only for the verdict line.
func TestAIReviewer_AMissingVerdictIsAskedForOnce(t *testing.T) {
	for _, c := range []struct {
		name, second string
		approve, err bool
	}{
		{"approve", "VERDICT: approve", true, false},
		{"not finished", "VERDICT: not finished: the fee read waits", false, false},
		{"none again", "Should I make the fix?", false, true},
	} {
		var calls [][]string
		dir := t.TempDir()
		ai := &AIReviewer{Person: AIReviewerPerson("ann"), LogDir: dir, run: func(_ context.Context, _ string, _, args []string) (string, error) {
			calls = append(calls, args)
			if len(calls) == 1 {
				return "Should I post this, or make the fix here instead?", nil
			}
			return c.second, nil
		}}
		err := ai.Open(context.Background(), Reviews()[2], &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "7"}})
		if len(calls) != 2 {
			t.Fatalf("%s: %d claude runs, want the review and one follow-up", c.name, len(calls))
		}
		if (err != nil) != c.err || ai.approve != c.approve || (c.err && !strings.Contains(err.Error(), "VERDICT")) {
			t.Errorf("%s: approve %v, err %v", c.name, ai.approve, err)
		}
		first, second := slices.Index(calls[0], "--session-id"), slices.Index(calls[1], "--resume")
		if first < 0 || second < 0 || calls[0][first+1] == "" || calls[0][first+1] != calls[1][second+1] {
			t.Errorf("%s: the follow-up resumes the review's own conversation: %v then %v", c.name, calls[0][:4], calls[1][:4])
		}
		if ask := calls[1][len(calls[1])-1]; !strings.Contains(ask, "VERDICT: approve") || strings.Contains(ask, "## Steps") {
			t.Errorf("%s: the follow-up asks only for the verdict: %q", c.name, ask)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "7-review-acceptance-tests-0-verdict.reply.md")); string(b) != c.second {
			t.Errorf("%s: the follow-up's reply is kept, got %q", c.name, b)
		}
	}
}
