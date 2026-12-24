package process_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

const (
	writer         = "acceptance-criteria-writer"
	draftCriteria  = "Feature: Checkout\n  Rule: The fee is $6 per order\n\n    Scenario: one fee for the whole order\n      Given 3 items\n      When I check out\n      Then the delivery fee is $6"
	draftPrototype = "Shows the fee:\n\n```\nDelivery fee: $6\n```"
	fullDraft      = "## UI Prototype\n\n" + draftPrototype + "\n\n## Open Questions\n\n- Is the fee taxed?\n\n## Acceptance Criteria\n\n" + draftCriteria + "\n"
)

// discoveredStory is a story in Business Needs Discovered with its example map.
func discoveredStory(t *testing.T) *bodyTracker {
	t.Helper()
	tk := &bodyTracker{status: tracker.StatusBusinessNeedsDiscovered, body: refineStoryBody}
	if _, err := tracker.WriteExampleMap(context.Background(), tk, "h", tracker.ExampleMap{UseCase: "UC-012", Rules: feeRule, Answered: waived + " - no"}); err != nil {
		t.Fatal(err)
	}
	return tk
}

// setDraft replaces the draft in the writer's working file.
func setDraft(t *testing.T, ctx *statemachine.Context, draft string) {
	t.Helper()
	above, _, ok := strings.Cut(readWorkingFile(t, ctx), "## UI Prototype\n")
	if !ok {
		t.Fatal("the working file has no place for the prototype")
	}
	writeWorkingFile(t, ctx, above+draft)
}

func writes(t *testing.T, drafts ...string) map[string]func(int, *statemachine.Context) {
	return map[string]func(int, *statemachine.Context){writer: func(round int, ctx *statemachine.Context) {
		ctx.Set("has-ui", true)
		setDraft(t, ctx, drafts[min(round, len(drafts))-1])
	}}
}

// The writer gets the example map and nothing else of the ticket; its prototype
// and criteria become one marked comment and the story is Acceptance Criteria
// Drafted (optivem/gh-optivem#592).
func TestWriteAcceptanceCriteria_DraftsFromTheExampleMap(t *testing.T) {
	tk := discoveredStory(t)
	mine := tracker.Comment{ID: "9", Body: "### Acceptance criteria draft\n\nMy own draft."}
	tk.cs = append(tk.cs, mine)
	r := &refineRig{tk: tk, agents: writes(t, fullDraft)}
	write := r.agents[writer]
	r.agents[writer] = func(round int, ctx *statemachine.Context) {
		if tk.status != tracker.StatusAcceptanceCriteriaInProgress {
			t.Errorf("the writer runs in %q", tk.status)
		}
		got := readWorkingFile(t, ctx)
		if !strings.Contains(got, feeRule) || !strings.Contains(got, waived+" - no") {
			t.Errorf("the writer lacks the example map:\n%s", got)
		}
		if strings.Contains(got, "Customers pay a delivery fee") {
			t.Errorf("the writer gets more of the ticket than the example map:\n%s", got)
		}
		write(round, ctx)
	}
	if err := r.run(t, "write-acceptance-criteria"); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusAcceptanceCriteriaDrafted)
	d, _, err := tracker.ReadCriteriaDraft(context.Background(), tk, "h")
	if err != nil {
		t.Fatal(err)
	}
	want := tracker.CriteriaDraft{Prototype: draftPrototype, OpenQuestions: "Is the fee taxed?", Criteria: strings.Replace(draftCriteria, "    Scenario:", "    @UC-012\n    Scenario:", 1)}
	if d != want {
		t.Errorf("draft %+v\nwant %+v", d, want)
	}
	if tk.writes != 0 || !slices.Contains(tk.cs, mine) || len(tk.cs) != 3 {
		t.Errorf("a person's text changed: %d body writes, comments %+v", tk.writes, tk.cs)
	}
}

// A draft that does not match the example map goes back to the writer once with
// what is wrong; the next one too, and the story goes back to its queue.
func TestWriteAcceptanceCriteria_ChecksTheDraft(t *testing.T) {
	edit := func(old, new string) string { return strings.Replace(fullDraft, old, new, 1) }
	for name, tc := range map[string]struct{ first, named string }{
		"no criteria":                 {edit(draftCriteria, ""), "have no scenario"},
		"a rule left out":             {edit("The fee is $6 per order", "Fees"), `the rule "The fee is $6 per order" of the example map is missing`},
		"a rule of its own":           {fullDraft + "\n  Rule: Fees are waived over $100\n    Scenario: waived\n      Then the fee is $0\n", `the rule "Fees are waived over $100" is not in the example map`},
		"a rule with no scenario":     {edit(draftCriteria, "Feature: x\n  Scenario: a\n    Given b\n  Rule: The fee is $6 per order"), "has no scenario"},
		"not Gherkin":                 {edit("Given 3 items", "Gven 3 items"), "not valid"},
		"a UI with no prototype":      {edit(draftPrototype, ""), "no UI prototype"},
		"a heading that is not there": {edit("## Open Questions\n", ""), `no "## Open Questions" heading`},
	} {
		t.Run(name, func(t *testing.T) {
			tk := discoveredStory(t)
			var told string
			r := &refineRig{tk: tk, agents: writes(t, tc.first, fullDraft)}
			write := r.agents[writer]
			r.agents[writer] = func(round int, ctx *statemachine.Context) {
				told = ctx.GetString("refinement-feedback")
				write(round, ctx)
			}
			if err := r.run(t, "write-acceptance-criteria"); err != nil {
				t.Fatal(err)
			}
			if r.runs[writer] != 2 || !strings.Contains(told, tc.named) {
				t.Errorf("%d runs; the writer is not told %q:\n%s", r.runs[writer], tc.named, told)
			}
			wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusAcceptanceCriteriaDrafted)

			tk = discoveredStory(t)
			r = &refineRig{tk: tk, agents: writes(t, tc.first)}
			if err := r.run(t, "write-acceptance-criteria"); err == nil || !strings.Contains(err.Error(), "DRAFT_NOT_WRITTEN") {
				t.Fatalf("err = %v", err)
			}
			if r.runs[writer] != 2 || commentWith(tk, "Acceptance criteria draft") != "" {
				t.Errorf("%d runs, comments %+v", r.runs[writer], tk.cs)
			}
			wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusBusinessNeedsDiscovered)
		})
	}
}

// No example map, or one with something missing, is an error that names it,
// before the story is taken.
func TestWriteAcceptanceCriteria_NeedsAnExampleMap(t *testing.T) {
	none := &bodyTracker{status: tracker.StatusBusinessNeedsDiscovered, body: refineStoryBody}
	noExample := discoveredStory(t)
	noExample.cs[0].Body = strings.Replace(noExample.cs[0].Body, "- Example: 3 items, the fee is $6", "", 1)
	noPart := discoveredStory(t)
	noPart.cs[0].Body = strings.Replace(noPart.cs[0].Body, "**Rules and examples**", "", 1)
	for want, tk := range map[string]*bodyTracker{
		"the ticket has no example map":                     none,
		`the rule "The fee is $6 per order" has no example`: noExample,
		`lacks its part "Rules and examples"`:               noPart,
	} {
		r := &refineRig{tk: tk}
		if err := r.run(t, "write-acceptance-criteria"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
		wantMoves(t, tk)
	}
	taken := discoveredStory(t)
	taken.status = tracker.StatusAcceptanceCriteriaInProgress
	if err := (&refineRig{tk: taken}).run(t, "write-acceptance-criteria"); !errors.Is(err, tracker.ErrClaimLost) {
		t.Errorf("err = %v, want the lost claim", err)
	}
}

// A draft of an earlier run may hold a person's edits: it stays on the ticket.
func TestWriteAcceptanceCriteria_AnEarlierDraftIsKept(t *testing.T) {
	tk := discoveredStory(t)
	if err := (&refineRig{tk: tk, agents: writes(t, fullDraft)}).run(t, "write-acceptance-criteria"); err != nil {
		t.Fatal(err)
	}
	tk.cs[1].Body = strings.Replace(tk.cs[1].Body, "Is the fee taxed?", "Ann: the fee is not taxed.", 1)
	tk.status = tracker.StatusBusinessNeedsDiscovered
	if err := (&refineRig{tk: tk, agents: writes(t, fullDraft)}).run(t, "write-acceptance-criteria"); err != nil {
		t.Fatal(err)
	}
	if old := commentWith(tk, "Acceptance criteria draft (replaced)"); !strings.Contains(old, "Ann: the fee is not taxed.") {
		t.Errorf("the person's edits are gone: %+v", tk.cs)
	}
	if d, _, err := tracker.ReadCriteriaDraft(context.Background(), tk, "h"); err != nil || d.OpenQuestions != "Is the fee taxed?" {
		t.Errorf("draft %+v, err %v", d, err)
	}
}

func TestWriteAcceptanceCriteria_Declined(t *testing.T) {
	tk := discoveredStory(t)
	r := &refineRig{tk: tk, agents: writes(t, fullDraft), reject: always}
	if err := r.run(t, "write-acceptance-criteria"); err == nil || !strings.Contains(err.Error(), "DRAFT_NOT_WRITTEN") {
		t.Errorf("err = %v", err)
	}
	wantMoves(t, tk, tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusBusinessNeedsDiscovered)
	if len(tk.cs) != 1 {
		t.Errorf("comments %+v", tk.cs)
	}
}

// A line that starts with # ends the ticket's Acceptance Criteria section, so a
// draft with one is refused, naming the line, instead of losing what is below
// it.
func TestWriteAcceptanceCriteria_NothingBelowACommentIsLost(t *testing.T) {
	const second = "\n\n    Scenario: one fee for one item\n      Given 1 item\n      When I check out\n      Then the delivery fee is $6\n"
	for name, comment := range map[string]string{"indented": "    # the clock is shared", "not indented": "# the clock is shared", "a deep heading": "###### the clock is shared"} {
		t.Run(name, func(t *testing.T) {
			whole := strings.TrimRight(fullDraft, "\n") + second
			commented := strings.TrimRight(fullDraft, "\n") + "\n\n" + comment + second
			tk := discoveredStory(t)
			var told string
			r := &refineRig{tk: tk, agents: writes(t, commented, whole)}
			write := r.agents[writer]
			r.agents[writer] = func(round int, ctx *statemachine.Context) {
				told = ctx.GetString("refinement-feedback")
				write(round, ctx)
			}
			if err := r.run(t, "write-acceptance-criteria"); err != nil {
				t.Fatal(err)
			}
			if r.runs[writer] != 2 || !strings.Contains(told, strings.TrimSpace(comment)) {
				t.Errorf("%d runs; the writer is told %q", r.runs[writer], told)
			}
			if d, _, err := tracker.ReadCriteriaDraft(context.Background(), tk, "h"); err != nil || !strings.Contains(d.Criteria, "one fee for the whole order") || !strings.Contains(d.Criteria, "one fee for one item") {
				t.Errorf("draft %+v, %v", d, err)
			}
		})
	}
}
