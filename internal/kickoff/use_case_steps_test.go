package kickoff

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestUseCaseOf(t *testing.T) {
	for ph, want := range map[Phase]string{NarrativeStep("UC-003"): "UC-003", PhaseDiagram: "", "narrative": "", "UC-003": "", "UC-003/stories": "", "../UC-003/narrative": "", "UC-003/narrative/x": ""} {
		if got := UseCaseOf(ph); got != want {
			t.Errorf("%q: %q, want %q", ph, got, want)
		}
	}
}

func TestUseCaseSteps_SaysHowFarItIs(t *testing.T) {
	f := newUseCaseFlow(t)
	step := func() UseCaseStep {
		t.Helper()
		steps, err := UseCaseSteps(f.Layout, "UC-003")
		if err != nil || len(steps) != 1 || steps[0].Phase != NarrativeStep("UC-003") {
			t.Fatalf("steps = %+v, %v", steps, err)
		}
		return steps[0]
	}
	if s := step(); s.File != "" || s.Done || s.Approval != nil {
		t.Errorf("not written: %+v", s)
	}
	f.mustRun(t, RunNarrative, "UC-003", "\n")
	if s := step(); s.File != "docs/use-cases/UC-003-book.md" || s.Done {
		t.Errorf("not approved: %+v", s)
	}
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	if s := step(); !s.Done || s.Approval.By != "tester" {
		t.Errorf("approved: %+v", s)
	}
	write(t, f.Layout.Root, "docs/use-cases/UC-003-book.md", narrativeOf("UC-003")+"\nmore\n")
	if s := step(); s.Done || s.Detail != "changed since its approval" {
		t.Errorf("changed: %+v", s)
	}
}

// Both commands give the page their steps, and the stories wait for the approval.
func TestUseCase_RunsItsStepsOnThePage(t *testing.T) {
	for _, tc := range []struct {
		run     useCaseRun
		command string
		stories bool
	}{{RunUseCase, "gh optivem use-case UC-003", true}, {RunNarrative, "gh optivem use-case narrative UC-003", false}} {
		f := newUseCaseFlow(t)
		asked := false
		f.UseCasePage = func(_ context.Context, _ Options, run UseCaseRun) (bool, error) {
			asked = run.ID == "UC-003" && run.Command == tc.command && run.Stories == tc.stories
			return false, nil
		}
		if f.mustRun(t, tc.run, "UC-003", "y\n"); !asked || len(f.ran) != 0 {
			t.Errorf("%s: page asked %v, agents %v", tc.command, asked, f.ran)
		}
	}
}

// An approval in the terminal ends the chat about that use case only.
func TestNarrative_ApprovalRemovesItsMessages(t *testing.T) {
	f := newUseCaseFlow(t)
	message := func(id string) string { return `{"id":1,"step":"` + string(NarrativeStep(id)) + `","text":"x"}` }
	write(t, f.Layout.Root, ChatFile, `{"next":3,"messages":[`+message("UC-003")+`,`+message("UC-001")+`]}`)
	if out := f.mustRun(t, RunNarrative, "UC-003", "y\n"); !strings.Contains(out, "Approving also removes the messages") {
		t.Errorf("not said:\n%s", out)
	}
	left, err := os.ReadFile(f.Layout.Abs(ChatFile))
	if err != nil || strings.Contains(string(left), "UC-003/") || !strings.Contains(string(left), "UC-001/") {
		t.Errorf("messages left: %s (%v)", left, err)
	}
}
