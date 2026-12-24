package kickoff

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestParseAnswer(t *testing.T) {
	for _, tc := range []struct {
		in   string
		kind answerKind
		text string
	}{
		{"", answerStop, ""},
		{"  \t", answerStop, ""},
		{"y", answerApprove, ""},
		{"Y", answerApprove, ""},
		{" Yes ", answerApprove, ""},
		{"YES", answerApprove, ""},
		{"yes!", answerUnclear, ""},
		{"yes.", answerUnclear, ""},
		{"y?", answerUnclear, ""},
		{"ok", answerUnclear, ""},
		{"OK...", answerUnclear, ""},
		{"Okay !", answerUnclear, ""},
		{"n", answerUnclear, ""},
		{"No", answerUnclear, ""},
		{"no.", answerUnclear, ""},
		{"no, show the cart on every page", answerFeedback, "no, show the cart on every page"},
		{"yes but make it blue", answerFeedback, "yes but make it blue"},
		{"ok, next: a search box", answerFeedback, "ok, next: a search box"},
		{"note the stock", answerFeedback, "note the stock"},
		{" Show the stock ", answerFeedback, "Show the stock"},
	} {
		if kind, text := parseAnswer(tc.in); kind != tc.kind || text != tc.text {
			t.Errorf("parseAnswer(%q) = %d, %q; want %d, %q", tc.in, kind, text, tc.kind, tc.text)
		}
	}
}

func TestApprovalQuestion(t *testing.T) {
	want := `What do you think of the mockups?
  y            approve them, commit them and go to the next step
  any text     tell the agent what to change, then review again
  Enter        stop for now and continue later
> `
	if got := approvalQuestion(PhaseMockup, true); got != want {
		t.Errorf("mockups:\n%s\nwant:\n%s", got, want)
	}
	for _, ph := range []Phase{PhaseDiagram, PhaseUseCases} {
		if got := approvalQuestion(ph, true); !strings.Contains(got, "any text") || !strings.Contains(got, "commit") {
			t.Errorf("%s:\n%s", ph, got)
		}
	}
	if got := approvalQuestion(PhaseMockup, false); strings.Contains(got, "commit") {
		t.Errorf("nothing is committed, but the question says so:\n%s", got)
	}
	if got := approvalQuestion(PhaseDescription, true); strings.Contains(got, "agent") || !strings.Contains(got, "  y  ") || !strings.HasSuffix(got, "\n> ") {
		t.Errorf("description:\n%s", got)
	}
}

func TestRun_UnclearAnswerAsksAgainWithoutTheAgent(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "ok\nlooks fine\ny\nno\nyes!\n\n")
	write(t, root, ProductFile, goodDescription)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fa.ran, ","); got != AgentPrototyper {
		t.Fatalf("an unclear answer started an agent: %s", got)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve description" {
		t.Fatalf("an unclear answer approved:\n%s", got)
	}
	if got := strings.Count(out.String(), "did not understand"); got != 4 {
		t.Errorf("said %d times it did not understand, want 4:\n%s", got, out.String())
	}
	if got := strings.Count(out.String(), "What do you think of the mockups?"); got != 3 {
		t.Errorf("asked about the mockups %d times, want 3", got)
	}
}

func TestRun_FeedbackIsRepeatedBeforeTheAgentStarts(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "no, show the cart on every page\n\n")
	write(t, root, ProductFile, goodDescription)
	gitRun(t, root, "add", ProductFile)
	gitRun(t, root, "commit", "-q", "-m", "description", "--", ProductFile)
	var before string
	run := fa.onRun
	fa.onRun = func(name string) { before = out.String(); run(name) }
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(fa.ran) != 2 || !strings.Contains(before, "feedback: no, show the cart on every page") {
		t.Fatalf("agents %v, output before the last one:\n%s", fa.ran, before)
	}
}
