package process_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

const (
	waived      = "Is the fee waived over $100?"
	conflict    = "UC-012.3 waives the fee over $50"
	feeRule     = "Rule: The fee is $6 per order\n- Example: 3 items, the fee is $6"
	settledMap  = "## Example Map\n\n### Rules and examples\n\n" + feeRule + "\n\n### Answered questions\n\n- " + waived + " - no\n- " + conflict + " - that rule goes\n\n### Open questions\n\n### Conflicts\n"
	discoverers = "discover-business-needs"
)

// preparedStory is a story in Business Needs Prepared with one open question
// and one conflict.
func preparedStory(t *testing.T) *bodyTracker {
	t.Helper()
	tk := &bodyTracker{status: tracker.StatusBusinessNeedsPrepared, body: refineStoryBody}
	p := tracker.Preparation{Today: "A fee per order.", Changes: "The fee is $6.", OpenQuestions: waived, Conflicts: conflict, UseCase: "UC-012 - it prices the order"}
	if _, err := tracker.WritePreparation(context.Background(), tk, "h", p, ""); err != nil {
		t.Fatal(err)
	}
	return tk
}

// setMap replaces the example map in the session's working file.
func setMap(t *testing.T, ctx *statemachine.Context, m string) {
	t.Helper()
	above, _, ok := strings.Cut(readWorkingFile(t, ctx), "## Example Map\n")
	if !ok {
		t.Fatal("the working file has no example map")
	}
	writeWorkingFile(t, ctx, above+m)
}

func session(t *testing.T, maps ...string) map[string]func(int, *statemachine.Context) {
	return map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
		if round <= len(maps) {
			setMap(t, ctx, maps[round-1])
		}
	}}
}

// commentWith returns the ticket's comment headed heading, "" for none.
func commentWith(tk *bodyTracker, heading string) string {
	for _, c := range tk.cs {
		if strings.Contains(c.Body, "-->\n### "+heading+"\n") {
			return c.Body
		}
	}
	return ""
}

// A discovery with nothing open ends: the example map is one marked comment and
// the story is Business Needs Discovered (optivem/gh-optivem#591).
func TestDiscoverBusinessNeeds_WritesTheExampleMap(t *testing.T) {
	tk := preparedStory(t)
	r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(_ int, ctx *statemachine.Context) {
		if tk.status != tracker.StatusBusinessNeedsInDiscovery {
			t.Errorf("the session runs in %q", tk.status)
		}
		for _, want := range []string{"Customers pay a delivery fee", "A fee per order.", "### Open questions\n\n- " + waived, "### Conflicts\n\n- " + conflict} {
			if got := readWorkingFile(t, ctx); !strings.Contains(got, want) {
				t.Errorf("the session is not told %q:\n%s", want, got)
			}
		}
		setMap(t, ctx, settledMap)
	}}}
	if err := r.run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, tk, tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsDiscovered)
	m, err := tracker.ReadExampleMap(context.Background(), tk, "h")
	if err != nil {
		t.Fatal(err)
	}
	want := tracker.ExampleMap{UseCase: "UC-012", Rules: feeRule, Answered: waived + " - no\n" + conflict + " - that rule goes"}
	if m != want {
		t.Errorf("example map %+v, want %+v", m, want)
	}
	if len(r.asked) != 2 { // the use case and the close stories
		t.Errorf("asked %q", r.asked)
	}
}

// With something open the discovery refuses to end, names it, and the session
// goes on with it; what the session just drops counts as open.
func TestDiscoverBusinessNeeds_RefusesToEnd(t *testing.T) {
	edit := func(old, new string) string { return strings.Replace(settledMap, old, new, 1) }
	for name, tc := range map[string]struct{ first, named string }{
		"an open question":           {edit("### Open questions\n", "### Open questions\n\n- Which currency?\n"), "open question: Which currency?"},
		"a question that is dropped": {edit("- "+waived+" - no\n", ""), "open question: " + waived},
		"a question with no answer":  {edit(waived+" - no", waived+" -"), "open question: " + waived},
		"a conflict that is dropped": {edit("- "+conflict+" - that rule goes\n", ""), "conflict not settled: " + conflict},
		"a rule with no example":     {edit("\n- Example: 3 items, the fee is $6", ""), `the rule "The fee is $6 per order" has no example`},
		"no rule":                    {edit(feeRule, ""), "the example map has no rule"},
		"a heading that is gone":     {edit("### Conflicts\n", ""), `no "### Conflicts" heading`},
	} {
		t.Run(name, func(t *testing.T) {
			tk := preparedStory(t)
			var told string
			r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
				if round == 1 {
					setMap(t, ctx, tc.first)
					return
				}
				told = ctx.GetString("refinement-feedback")
				if tk.status != tracker.StatusBusinessNeedsInDiscovery || commentWith(tk, "Example map") != "" {
					t.Errorf("the discovery ended: %q, comments %+v", tk.status, tk.cs)
				}
				settled := strings.Replace(settledMap, "### Open questions", "- Which currency? - EUR\n\n### Open questions", 1)
				setMap(t, ctx, settled)
			}}}
			if err := r.run(t, "discover-business-needs"); err != nil {
				t.Fatal(err)
			}
			if r.runs[discoverers] != 2 || !strings.Contains(r.stderr, tc.named) || !strings.Contains(told, tc.named) {
				t.Errorf("%d sessions; %q is not named:\nperson: %s\nsession: %s", r.runs[discoverers], tc.named, r.stderr, told)
			}
			wantMoves(t, tk, tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsDiscovered)
		})
	}
}

// A discovery the people leave unfinished, or that never settles, keeps what is
// settled and what is open on the ticket, for the next one, and gives the story
// back to its queue.
func TestDiscoverBusinessNeeds_NotFinishedGoesBack(t *testing.T) {
	half := strings.Replace(settledMap, "- "+waived+" - no\n", "", 1)
	half = strings.Replace(half, "### Open questions\n", "### Open questions\n\n- "+waived+"\n", 1)
	for name, tc := range map[string]struct {
		reject   func(string, int) bool
		sessions int
	}{
		"not finished":  {always, 1},
		"never settled": {nil, 5},
	} {
		t.Run(name, func(t *testing.T) {
			tk := preparedStory(t)
			r := &refineRig{tk: tk, agents: session(t, half), reject: tc.reject}
			if err := r.run(t, "discover-business-needs"); err == nil || !strings.Contains(err.Error(), "DISCOVERY_NOT_FINISHED") {
				t.Fatalf("err = %v", err)
			}
			wantMoves(t, tk, tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsPrepared)
			if r.runs[discoverers] != tc.sessions || !strings.Contains(r.stderr, waived) || commentWith(tk, "Example map") != "" {
				t.Errorf("%d sessions, stderr %q, comments %+v", r.runs[discoverers], r.stderr, tk.cs)
			}
			next := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(_ int, ctx *statemachine.Context) {
				got := readWorkingFile(t, ctx)
				for _, want := range []string{feeRule, "- " + conflict + " - that rule goes", "### Open questions\n\n- " + waived} {
					if !strings.Contains(got, want) {
						t.Errorf("the next session lacks %q:\n%s", want, got)
					}
				}
				setMap(t, ctx, settledMap)
			}}}
			if err := next.run(t, "discover-business-needs"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Nothing a person wrote is lost: the body stays, and a question they add to
// the preparation comment during the session is open too.
func TestDiscoverBusinessNeeds_APersonsTextIsKept(t *testing.T) {
	tk := preparedStory(t)
	mine := tracker.Comment{ID: "9", Body: "### Example map\n\nMy own map."}
	tk.cs = append(tk.cs, mine)
	r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
		if round == 1 {
			setMap(t, ctx, settledMap)
			tk.cs[0].Body = strings.Replace(tk.cs[0].Body, "- "+waived, "- "+waived+"\n- Which currency?", 1)
			tk.cs[0].Body = strings.Replace(tk.cs[0].Body, "A fee per order.", "A fee per order, says Ann.", 1)
			return
		}
		setMap(t, ctx, strings.Replace(settledMap, "- "+waived, "- Which currency? - EUR\n- "+waived, 1))
	}}}
	if err := r.run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.stderr, "open question: Which currency?") {
		t.Errorf("stderr %q", r.stderr)
	}
	if !strings.Contains(tk.cs[0].Body, "says Ann") || tk.cs[1] != mine {
		t.Errorf("comments %+v", tk.cs)
	}
	if want := strings.Replace(refineStoryBody, "Scenario:", "@UC-012\nScenario:", 1); tk.body != want {
		t.Errorf("body, want only the use case tag the person confirmed:\n%s", tk.body)
	}
}

func TestDiscoverBusinessNeeds_StopsBeforeTheClaim(t *testing.T) {
	r := &refineRig{tk: &bodyTracker{status: tracker.StatusBusinessNeedsPrepared, body: refineStoryBody}}
	if err := r.run(t, "discover-business-needs"); err == nil || !strings.Contains(err.Error(), "no business needs preparation") {
		t.Errorf("err = %v", err)
	}
	wantMoves(t, r.tk)
	taken := preparedStory(t)
	taken.status = tracker.StatusBusinessNeedsInDiscovery
	r = &refineRig{tk: taken}
	if err := r.run(t, "discover-business-needs"); !errors.Is(err, tracker.ErrClaimLost) {
		t.Errorf("err = %v, want the lost claim", err)
	}
}

// The session's prompt says who decides, and shows what an earlier round left.
func TestDiscoverBusinessNeeds_Prompt(t *testing.T) {
	prompt, err := clauderun.RenderPrompt(clauderun.Options{Agent: discoverers, IssueNum: 42, IssueTitle: "Fee", ParsedConcepts: "x.md", RefinementFeedback: "open question: Which currency?"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"only the Three Amigos do", "Write no acceptance criteria", "never answer an open question for them", "Example Mapping", "open question: Which currency?"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(prompt, "one-shot dispatch") {
		t.Error("a live session is told to do its work without asking anybody")
	}
}

// An answered question settles only the known question it names in full: one
// that is a part of a longer question stays open.
func TestDiscoverBusinessNeeds_APartOfAQuestionIsNotAnswered(t *testing.T) {
	for name, answered := range map[string]string{
		"the start of a longer one":          waived + " And for members? - no",
		"the start, with the same separator": waived + " - for members? - no",
		"inside a longer one":                "Ann asks: " + waived + " - no",
	} {
		t.Run(name, func(t *testing.T) {
			tk := preparedStory(t)
			longer := strings.Replace(settledMap, waived+" - no", answered, 1)
			r := &refineRig{tk: tk, agents: session(t, longer, settledMap)}
			if err := r.run(t, "discover-business-needs"); err != nil {
				t.Fatal(err)
			}
			if r.runs[discoverers] != 2 || !strings.Contains(r.stderr, "open question: "+waived) {
				t.Errorf("%d sessions, stderr %q", r.runs[discoverers], r.stderr)
			}
		})
	}
}

// The rules and answers a person edits in the preparation comment during a
// session win over the session's, which goes to the next one as feedback, or
// stays in its file when the discovery stops there.
func TestDiscoverBusinessNeeds_APersonsRulesAreKept(t *testing.T) {
	const annsRule = "Rule: Ann says the fee is $7 per order\n- Example: 3 items, the fee is $7"
	edit := func(tk *bodyTracker) {
		tk.cs[0].Body = strings.Replace(tk.cs[0].Body, "**Rules and examples so far**\n\nNone.", "**Rules and examples so far**\n\n"+annsRule, 1)
	}
	tk := preparedStory(t)
	var told, file string
	r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
		if round == 1 {
			setMap(t, ctx, settledMap)
			edit(tk)
			return
		}
		told, file = ctx.GetString("refinement-feedback"), readWorkingFile(t, ctx)
		setMap(t, ctx, strings.Replace(settledMap, feeRule, annsRule, 1))
	}}}
	if err := r.run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(file, annsRule) || !strings.Contains(told, feeRule) || !strings.Contains(told, waived+" - no") {
		t.Errorf("told %q\nfile:\n%s", told, file)
	}
	if m, err := tracker.ReadExampleMap(context.Background(), tk, "h"); err != nil || m.Rules != annsRule {
		t.Errorf("example map %+v, %v", m, err)
	}

	tk = preparedStory(t)
	r = &refineRig{tk: tk, reject: always, agents: map[string]func(int, *statemachine.Context){discoverers: func(_ int, ctx *statemachine.Context) {
		setMap(t, ctx, settledMap)
		edit(tk)
	}}}
	if err := r.run(t, "discover-business-needs"); err == nil || !strings.Contains(err.Error(), "DISCOVERY_NOT_FINISHED") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(tk.cs[0].Body, annsRule) || !strings.Contains(r.stderr, "A person changed the rules or answers") || !strings.Contains(readWorkingFile(t, r.ctx), feeRule) {
		t.Errorf("preparation:\n%s\nstderr %q", tk.cs[0].Body, r.stderr)
	}
}

// A second discovery starts from an example map a person edited and keeps that
// text on the ticket; so does one whose map is edited during the session.
func TestDiscoverBusinessNeeds_AnEditedExampleMapIsKept(t *testing.T) {
	const byAnn = "Rule: The fee is $6 per order, says Ann"
	tk := preparedStory(t)
	if err := (&refineRig{tk: tk, agents: session(t, settledMap)}).run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	edit := func(old, new string) {
		for i := range tk.cs {
			if strings.Contains(tk.cs[i].Body, "### Example map\n") {
				tk.cs[i].Body = strings.Replace(tk.cs[i].Body, old, new, 1)
			}
		}
	}
	edit("Rule: The fee is $6 per order", byAnn)
	tk.status = tracker.StatusBusinessNeedsPrepared
	var first, second string
	r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
		if round == 1 {
			first = ctx.GetString("refinement-feedback")
			edit("the fee is $6", "Bob: the fee is $6")
		} else {
			second = ctx.GetString("refinement-feedback")
		}
		setMap(t, ctx, settledMap)
	}}}
	if err := r.run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, byAnn) || r.runs[discoverers] != 2 || !strings.Contains(second, "Bob: the fee is $6") {
		t.Errorf("%d sessions; told first %q, then %q", r.runs[discoverers], first, second)
	}
	if old := commentWith(tk, "Example map (replaced)"); !strings.Contains(old, byAnn) || !strings.Contains(old, "Bob: the fee is $6") {
		t.Errorf("the edited map is gone: %+v", tk.cs)
	}
	if m, err := tracker.ReadExampleMap(context.Background(), tk, "h"); err != nil || m.Rules != feeRule {
		t.Errorf("example map %+v, %v", m, err)
	}
}

// Every session is a new agent, so an example map of an earlier discovery is
// shown in each round until the discovery ends, whatever the refusal was about.
func TestDiscoverBusinessNeeds_TheEarlierMapIsShownInEveryRound(t *testing.T) {
	const byAnn = "Rule: The fee is $6 per order, says Ann"
	tk := preparedStory(t)
	if err := (&refineRig{tk: tk, agents: session(t, settledMap)}).run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	last := len(tk.cs) - 1
	tk.cs[last].Body = strings.Replace(tk.cs[last].Body, "Rule: The fee is $6 per order", byAnn, 1)
	tk.status = tracker.StatusBusinessNeedsPrepared
	open := strings.Replace(settledMap, "### Open questions\n", "### Open questions\n\n- Which currency?\n", 1)
	r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
		told := ctx.GetString("refinement-feedback")
		if !strings.Contains(told, byAnn) {
			t.Errorf("session %d is not shown the edited map: %q", round, told)
		}
		if round < 3 {
			setMap(t, ctx, open)
			return
		}
		if !strings.Contains(told, "open question: Which currency?") {
			t.Errorf("session %d is not told the refusal: %q", round, told)
		}
		setMap(t, ctx, strings.Replace(settledMap, "- "+waived, "- Which currency? - EUR\n- "+waived, 1))
	}}}
	if err := r.run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	if r.runs[discoverers] != 3 {
		t.Errorf("%d sessions", r.runs[discoverers])
	}
}

// The same for a note in the preparation comment, and for text the session
// writes in its map outside the four headings.
func TestDiscoverBusinessNeeds_NotesOutsideThePartsAreKept(t *testing.T) {
	const heading, note = "### Business needs preparation\n", "Ann: ask the bank first."
	tk := preparedStory(t)
	tk.cs[0].Body = strings.Replace(tk.cs[0].Body, heading, heading+"\n"+note+"\n", 1)
	stray := strings.Replace(settledMap, "## Example Map\n", "## Example Map\n\nThe bank decides.\n", 1)
	r := &refineRig{tk: tk, agents: session(t, stray, settledMap)}
	if err := r.run(t, "discover-business-needs"); err != nil {
		t.Fatal(err)
	}
	if kept := commentWith(tk, "Business needs preparation (replaced)"); !strings.Contains(kept, note) || !strings.Contains(r.stderr, `headed "(replaced)"`) {
		t.Errorf("the note is gone: %+v\nstderr %q", tk.cs, r.stderr)
	}
	if r.runs[discoverers] != 2 || !strings.Contains(r.stderr, "The bank decides.") {
		t.Errorf("%d sessions, stderr %q", r.runs[discoverers], r.stderr)
	}
}

// The discovery replaces its own writes of the preparation comment in place,
// round after round. An edit a person makes between two of them stays as they
// left it, and the comment that goes on holds it too (optivem/gh-optivem#590).
func TestDiscoverBusinessNeeds_OnlyAnEditLeavesAReplacedPreparation(t *testing.T) {
	const said = "A fee per order, says Ann."
	open := func(q string) string {
		return strings.Replace(settledMap, "### Open questions\n", "### Open questions\n\n- "+q+"\n", 1)
	}
	answered := strings.Replace(settledMap, "- "+waived, "- Which currency? - EUR\n- Which bank? - ours\n- "+waived, 1)
	for name, edited := range map[string]bool{"no edit": false, "an edit in the second round": true} {
		t.Run(name, func(t *testing.T) {
			tk := preparedStory(t)
			maps := []string{open("Which currency?"), open("Which bank?"), answered}
			r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){discoverers: func(round int, ctx *statemachine.Context) {
				setMap(t, ctx, maps[round-1])
				if edited && round == 2 {
					tk.cs[0].Body = strings.Replace(tk.cs[0].Body, "A fee per order.", said, 1)
				}
			}}}
			if err := r.run(t, "discover-business-needs"); err != nil {
				t.Fatal(err)
			}
			want := 2 // the preparation and the example map
			if edited {
				want = 3
				if !strings.Contains(commentWith(tk, "Business needs preparation (replaced)"), said) || !strings.Contains(commentWith(tk, "Business needs preparation"), said) || !strings.Contains(r.stderr, `headed "(replaced)"`) {
					t.Errorf("the edit is not kept: stderr %q, comments %+v", r.stderr, tk.cs)
				}
			}
			if r.runs[discoverers] != 3 || len(tk.cs) != want {
				t.Errorf("%d sessions, %d comments, want %d: %+v", r.runs[discoverers], len(tk.cs), want, tk.cs)
			}
		})
	}
}
