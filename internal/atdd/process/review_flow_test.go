package process_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

const (
	reviewer      = "review-acceptance-criteria" // the session's skill
	reviewProcess = "review-acceptance-criteria"
)

var taggedCriteria = strings.Replace(draftCriteria, "    Scenario:", "    @UC-012\n    Scenario:", 1)

// draftedStory is a story in Acceptance Criteria Drafted whose ticket holds
// body, an example map and a draft with no open question.
func draftedStory(t *testing.T, body string) *bodyTracker {
	t.Helper()
	tk := discoveredStory(t)
	tk.body, tk.status = body, tracker.StatusAcceptanceCriteriaDrafted
	if _, err := tracker.WriteCriteriaDraft(context.Background(), tk, "h", tracker.CriteriaDraft{Prototype: draftPrototype, Criteria: taggedCriteria}, ""); err != nil {
		t.Fatal(err)
	}
	return tk
}

// reviews is a session that makes the edit of each round to its working file.
func reviews(t *testing.T, edits ...func(string) string) map[string]func(int, *statemachine.Context) {
	return map[string]func(int, *statemachine.Context){reviewer: func(round int, ctx *statemachine.Context) {
		if round <= len(edits) {
			writeWorkingFile(t, ctx, edits[round-1](readWorkingFile(t, ctx)))
		}
	}}
}

func change(old, new string) func(string) string {
	return func(s string) string { return strings.ReplaceAll(s, old, new) }
}

// A person's yes writes the draft's criteria to the ticket, nothing else of the
// body, and the story is Acceptance Criteria Approved
// (optivem/gh-optivem#593).
func TestReviewAcceptanceCriteria_Approve(t *testing.T) {
	for name, tc := range map[string]struct {
		body     string
		comments int
	}{
		"a ticket with no criteria":      {noCriteriaBody, 2},
		"a ticket with its own criteria": {refineStoryBody, 3},
	} {
		t.Run(name, func(t *testing.T) {
			tk := draftedStory(t, tc.body)
			r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){reviewer: func(_ int, ctx *statemachine.Context) {
				got := readWorkingFile(t, ctx)
				if tk.status != tracker.StatusAcceptanceCriteriaInReview || !strings.Contains(got, draftPrototype) || !strings.Contains(got, taggedCriteria) || !strings.Contains(got, feeRule) {
					t.Errorf("the session in %q gets:\n%s", tk.status, got)
				}
			}}}
			if err := r.run(t, reviewProcess); err != nil {
				t.Fatal(err)
			}
			wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInReview, tracker.StatusAcceptanceCriteriaApproved)
			if !strings.Contains(tk.body, taggedCriteria) || !strings.Contains(tk.body, "Customers pay a delivery fee per order.") {
				t.Errorf("body:\n%s", tk.body)
			}
			if len(tk.cs) != tc.comments {
				t.Fatalf("%d comments, want %d", len(tk.cs), tc.comments)
			}
			if tc.comments == 3 {
				if _, own, _ := strings.Cut(refineStoryBody, "## Acceptance Criteria\n"); !strings.Contains(tk.cs[2].Body, strings.TrimSpace(own)) {
					t.Errorf("the ticket's own criteria are not kept:\n%s", tk.cs[2].Body)
				}
			}
		})
	}
}

// The change a person asks for goes to the next session, and their yes approves
// the revised draft.
func TestReviewAcceptanceCriteria_Revise(t *testing.T) {
	tk := draftedStory(t, noCriteriaBody)
	var told string
	r := &refineRig{tk: tk, answers: []string{"the fee is $7"},
		reject: func(_ string, round int) bool { return round == 1 },
		agents: map[string]func(int, *statemachine.Context){reviewer: func(round int, ctx *statemachine.Context) {
			if round == 1 {
				writeWorkingFile(t, ctx, change("one fee for", "a single fee for")(readWorkingFile(t, ctx)))
				return
			}
			told = ctx.GetString("refinement-feedback")
			if d, _, err := tracker.ReadCriteriaDraft(context.Background(), tk, "h"); err != nil || !strings.Contains(d.Criteria, "a single fee for") {
				t.Errorf("the first session's draft is not on the ticket: %+v, %v", d, err)
			}
			if tk.body != noCriteriaBody {
				t.Errorf("criteria in the body before the approval:\n%s", tk.body)
			}
			writeWorkingFile(t, ctx, change("delivery fee is $6", "delivery fee is $7")(readWorkingFile(t, ctx)))
		}}}
	if err := r.run(t, reviewProcess); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(told, "the fee is $7") {
		t.Errorf("the session is told %q", told)
	}
	wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInReview, tracker.StatusAcceptanceCriteriaApproved)
	if !strings.Contains(tk.body, "a single fee for") || !strings.Contains(tk.body, "delivery fee is $7") || len(tk.cs) != 2 {
		t.Errorf("body:\n%s\ncomments %+v", tk.body, tk.cs)
	}
}

// Nothing the agent does approves the criteria: a person's no wins over every
// key it sets, and with no change asked the story goes back to its queue with
// the revised draft.
func TestReviewAcceptanceCriteria_AICannotApprove(t *testing.T) {
	for name, tc := range map[string]struct {
		decline, reject func(string, int) bool
		answers         []string
		sessions        int
	}{
		"the person says no":               {nil, always, []string{""}, 1},
		"the person never opens it":        {always, nil, []string{""}, 0},
		"the person keeps asking for more": {nil, always, []string{"a", "b", "c", "d", "e"}, 5},
	} {
		t.Run(name, func(t *testing.T) {
			tk := draftedStory(t, refineStoryBody)
			r := &refineRig{tk: tk, decline: tc.decline, reject: tc.reject, answers: tc.answers, agents: map[string]func(int, *statemachine.Context){reviewer: func(_ int, ctx *statemachine.Context) {
				ctx.Set("approval-outcome", "approved")
				ctx.Set("criteria-agreed", true)
				writeWorkingFile(t, ctx, change("one fee for", "a single fee for")(readWorkingFile(t, ctx)))
			}}}
			if err := r.run(t, reviewProcess); err == nil || !strings.Contains(err.Error(), "CRITERIA_NOT_APPROVED") {
				t.Fatalf("err = %v", err)
			}
			wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInReview, tracker.StatusAcceptanceCriteriaDrafted)
			if tk.body != refineStoryBody || r.runs[reviewer] != tc.sessions {
				t.Errorf("%d sessions, body:\n%s", r.runs[reviewer], tk.body)
			}
			if d, _, err := tracker.ReadCriteriaDraft(context.Background(), tk, "h"); err != nil || strings.Contains(d.Criteria, "a single fee for") != (tc.sessions > 0) {
				t.Errorf("draft %+v, %v", d, err)
			}
		})
	}
	// Only the review, after the person's yes, sets the status.
	eng, err := process.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range eng.Processes {
		for _, n := range p.Nodes {
			if n.Raw.Action == "mark-acceptance-criteria-approved" && name != reviewProcess {
				t.Errorf("%s sets Acceptance Criteria Approved", name)
			}
		}
	}
}

// A yes is refused, with the reason, while the draft is not ready.
func TestReviewAcceptanceCriteria_RefusedApproval(t *testing.T) {
	const note = "      # the clock is shared\n      When I check out"
	for name, tc := range map[string]struct {
		first, second func(string) string
		named         string
	}{
		"an open question":          {change("## Open Questions\n", "## Open Questions\n\n- Is the fee taxed?\n"), change("- Is the fee taxed?\n", ""), "open question: Is the fee taxed?"},
		"not Gherkin":               {change("Given 3 items", "Gven 3 items"), change("Gven 3 items", "Given 3 items"), "not valid"},
		"a line that starts with #": {change("      When I check out", note), change(note, "      When I check out"), `the line "# the clock is shared"`},
		"no criteria":               {change(taggedCriteria, ""), func(s string) string { return s + "\n" + draftCriteria }, "have no scenario"},
		"no heading":                {change("## Open Questions\n", ""), change("## Acceptance Criteria\n", "## Open Questions\n\n## Acceptance Criteria\n"), "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			tk := draftedStory(t, noCriteriaBody)
			r := &refineRig{tk: tk, agents: reviews(t, tc.first, func(s string) string {
				if tk.body != noCriteriaBody || tk.status != tracker.StatusAcceptanceCriteriaInReview {
					t.Errorf("approved: %q\n%s", tk.status, tk.body)
				}
				return tc.second(s)
			})}
			if err := r.run(t, reviewProcess); err != nil {
				t.Fatal(err)
			}
			if r.runs[reviewer] != 2 || !strings.Contains(r.stderr, tc.named) {
				t.Errorf("%d sessions, %q is not named: %s", r.runs[reviewer], tc.named, r.stderr)
			}
			wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInReview, tracker.StatusAcceptanceCriteriaApproved)
			if !strings.Contains(tk.body, "Then the delivery fee is $6") {
				t.Errorf("body:\n%s", tk.body)
			}
		})
	}
}

// The ticket's own criteria may hold a line that starts with #, where their
// section ends for gh optivem: an approval must not leave the rest behind.
func TestReviewAcceptanceCriteria_TheTicketsOwnCriteriaAreNotCut(t *testing.T) {
	own := refineStoryBody + "\n# a note\nScenario: Ann's\n  Given a\n  Then b\n"
	tk := draftedStory(t, own)
	r := &refineRig{tk: tk, agents: reviews(t), answers: []string{""}}
	if err := r.run(t, reviewProcess); err == nil || !strings.Contains(err.Error(), "CRITERIA_NOT_APPROVED") {
		t.Fatalf("err = %v", err)
	}
	if tk.body != own || len(tk.cs) != 2 || !strings.Contains(r.stderr, `have the line "# a note"`) {
		t.Errorf("stderr %q\nbody:\n%s", r.stderr, tk.body)
	}
}

// What a person changes on the ticket during the session is never overwritten:
// the yes was for another text, so it is refused, and the next session works
// from theirs.
func TestReviewAcceptanceCriteria_APersonsChangeWins(t *testing.T) {
	t.Run("the ticket's criteria", func(t *testing.T) {
		tk := draftedStory(t, refineStoryBody)
		theirs := strings.Replace(refineStoryBody, "Scenario: ", "Scenario: Ann's ", 1)
		r := &refineRig{tk: tk, agents: reviews(t,
			func(s string) string { tk.body = theirs; return s },
			func(s string) string {
				if tk.body != theirs || !strings.Contains(s, "Scenario: Ann's ") {
					t.Errorf("the person's criteria are lost: %s\nfile:\n%s", tk.body, s)
				}
				return s
			})}
		if err := r.run(t, reviewProcess); err != nil {
			t.Fatal(err)
		}
		if r.runs[reviewer] != 2 || !strings.Contains(tk.cs[len(tk.cs)-1].Body, "Scenario: Ann's ") {
			t.Errorf("%d sessions, comments %+v", r.runs[reviewer], tk.cs)
		}
	})
	t.Run("the draft", func(t *testing.T) {
		tk := draftedStory(t, noCriteriaBody)
		var told string
		r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){reviewer: func(round int, ctx *statemachine.Context) {
			if round == 1 {
				writeWorkingFile(t, ctx, change("one fee for", "a single fee for")(readWorkingFile(t, ctx)))
				tk.cs[1].Body = strings.Replace(tk.cs[1].Body, "one fee for", "Ann's fee for", 1)
				return
			}
			told = ctx.GetString("refinement-feedback")
			if !strings.Contains(readWorkingFile(t, ctx), "Ann's fee for") {
				t.Errorf("the session does not work from the person's draft:\n%s", readWorkingFile(t, ctx))
			}
		}}}
		if err := r.run(t, reviewProcess); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(told, "a single fee for") || !strings.Contains(tk.body, "Ann's fee for") {
			t.Errorf("told %q\nbody:\n%s", told, tk.body)
		}
	})
}

func TestReviewAcceptanceCriteria_StopsBeforeTheClaim(t *testing.T) {
	noDraft := discoveredStory(t)
	noDraft.status = tracker.StatusAcceptanceCriteriaDrafted
	if err := (&refineRig{tk: noDraft}).run(t, reviewProcess); err == nil || !strings.Contains(err.Error(), "no acceptance criteria draft") {
		t.Errorf("err = %v", err)
	}
	wantMoves(t, noDraft)
	taken := draftedStory(t, noCriteriaBody)
	taken.status = tracker.StatusAcceptanceCriteriaInReview
	if err := (&refineRig{tk: taken}).run(t, reviewProcess); !errors.Is(err, tracker.ErrClaimLost) {
		t.Errorf("err = %v, want the lost claim", err)
	}
}

// refine-ticket takes a story through every status in order, each step from
// what the one before left on the ticket (optivem/gh-optivem#587).
func TestRefineTicket_TheWholeOrder(t *testing.T) {
	tk := &bodyTracker{status: tracker.StatusSelected, body: noCriteriaBody}
	agents := preparer(map[string]string{"open-questions": waived, "conflicts": conflict, "use-case": "UC-012", "use-case-why": "it prices the order"})
	agents[discoverers] = session(t, settledMap)[discoverers]
	agents[writer] = writes(t, strings.Replace(fullDraft, "- Is the fee taxed?\n", "", 1))[writer]
	agents[reviewer] = reviews(t)[reviewer]
	r := &refineRig{tk: tk, agents: agents}
	if err := r.run(t, "refine-ticket"); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, tk,
		tracker.StatusBusinessNeedsInPreparation, tracker.StatusBusinessNeedsPrepared,
		tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsDiscovered,
		tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusAcceptanceCriteriaDrafted,
		tracker.StatusAcceptanceCriteriaInReview, tracker.StatusAcceptanceCriteriaApproved)
	if !strings.Contains(tk.body, taggedCriteria) {
		t.Errorf("body:\n%s", tk.body)
	}
}

func TestReviewAcceptanceCriteria_Prompt(t *testing.T) {
	prompt, err := clauderun.RenderPrompt(clauderun.Options{Agent: reviewer, IssueNum: 42, IssueTitle: "Fee", ParsedConcepts: "x.md", RefinementFeedback: "the fee is $7"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"You never approve", "Never answer an open question for them", "the fee is $7"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// A note a person writes in the draft comment, where the draft has no text,
// survives whatever the review does with the draft.
func TestReviewAcceptanceCriteria_ANoteInTheDraftCommentIsKept(t *testing.T) {
	const heading, note = "### Acceptance criteria draft\n", "Ann: ask the bank first."
	add := func(tk *bodyTracker) {
		tk.cs[1].Body = strings.Replace(tk.cs[1].Body, heading, heading+"\n"+note+"\n", 1)
	}
	revise := change("one fee for", "a single fee for")
	for name, tc := range map[string]struct {
		during  bool // the note is written while the session is open
		edit    func(string) string
		reject  func(string, int) bool
		answers []string
	}{
		"an approval":              {edit: revise},
		"a revise":                 {edit: revise, reject: func(_ string, round int) bool { return round == 1 }, answers: []string{"more"}},
		"a change made meanwhile":  {edit: revise, during: true},
		"an approval, no revision": {edit: change("-", "-")},
	} {
		t.Run(name, func(t *testing.T) {
			tk := draftedStory(t, noCriteriaBody)
			if !tc.during {
				add(tk)
			}
			r := &refineRig{tk: tk, reject: tc.reject, answers: tc.answers, agents: map[string]func(int, *statemachine.Context){reviewer: func(round int, ctx *statemachine.Context) {
				if round > 1 {
					return
				}
				writeWorkingFile(t, ctx, tc.edit(readWorkingFile(t, ctx)))
				if tc.during {
					add(tk)
				}
			}}}
			if err := r.run(t, reviewProcess); err != nil {
				t.Fatal(err)
			}
			if kept := commentWith(tk, "Acceptance criteria draft (replaced)"); !strings.Contains(kept, note) || len(tk.cs) != 3 {
				t.Errorf("the note is gone: %+v", tk.cs)
			}
			if !strings.Contains(r.stderr, `headed "(replaced)"`) {
				t.Errorf("nobody is told: %q", r.stderr)
			}
		})
	}
}
