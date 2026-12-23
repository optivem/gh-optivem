package process_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/gates"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestExecuteAgent_PostRejectionStillHalts: without return-on-post-rejection
// (every call site but the refine-ticket processes), a rejected output still
// halts at EXECUTE_AGENT_OUTPUT_REJECTED_END.
func TestExecuteAgent_PostRejectionStillHalts(t *testing.T) {
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			if name == "validate-outputs-and-scopes" {
				ctx.Set("outputs-and-scopes-valid", true)
			}
			return statemachine.Outcome{}
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			if name == "human" {
				outcome := "approved"
				if strings.HasPrefix(ctx.Params["question"], "Approve output") {
					outcome = "rejected"
				}
				ctx.Set("approval-outcome", outcome)
			}
			return statemachine.Outcome{}
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		switch name {
		case "approval-outcome", "return-on-post-rejection", "reviewer-configured":
			return realGates.Lookup(name)
		default:
			return capLoopGateFn()(name)
		}
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx := statemachine.NewContext()
	ctx.Params["agent"] = "synthetic-writer"
	ctx.Params["task-name"] = "synthetic-task"
	ctx.Params["category"] = "test-agent"
	err = eng.RunProcess("execute-agent", ctx)
	if err == nil || !strings.Contains(err.Error(), "EXECUTE_AGENT_OUTPUT_REJECTED_END") {
		t.Fatalf("RunProcess err = %v, want halt at EXECUTE_AGENT_OUTPUT_REJECTED_END", err)
	}
}

// bodyTracker is a tracker.Tracker holding one ticket body: ReadBody returns
// it and WriteBody replaces it, counting the writes. CreateIssue and
// LinkBlocker go to the real github adapter over gh (the cover-legacy step).
// A claim moves it only from the status it stands at. The other methods are
// never reached by the refine-ticket processes.
type bodyTracker struct {
	body   string
	status string
	moves  []string // the statuses it moved to, in order
	cs     []tracker.Comment
	csErr  error
	kind   string // "" is a story
	writes int
	gh     *github.Tracker
}

func (b *bodyTracker) CreateIssue(ctx context.Context, near string, n tracker.NewIssue) (tracker.Issue, bool, error) {
	return b.gh.CreateIssue(ctx, near, n)
}
func (b *bodyTracker) LinkBlocker(ctx context.Context, blocked, blocker string) error {
	return b.gh.LinkBlocker(ctx, blocked, blocker)
}

func (b *bodyTracker) FindIssue(context.Context, string) (tracker.Issue, error) {
	return tracker.Issue{}, nil
}
func (b *bodyTracker) SetStatus(_ context.Context, _, to string) error {
	b.status, b.moves = to, append(b.moves, to)
	return nil
}
func (b *bodyTracker) Claim(ctx context.Context, handle, from, to string) error {
	if b.status != from {
		return tracker.ClaimLostError(handle, b.status, from)
	}
	return b.SetStatus(ctx, handle, to)
}
func (b *bodyTracker) OpenRegressions(context.Context) ([]tracker.Issue, error) { return nil, nil }
func (b *bodyTracker) Verify(context.Context) error                             { return nil }
func (b *bodyTracker) Classify(context.Context, tracker.Issue) (string, bool, error) {
	if b.kind != "" {
		return b.kind, true, nil
	}
	return "story", true, nil
}
func (b *bodyTracker) Comments(context.Context, string) ([]tracker.Comment, error) {
	return b.cs, b.csErr
}
func (b *bodyTracker) AddComment(_ context.Context, _, body string) (tracker.Comment, error) {
	c := tracker.Comment{ID: strconv.Itoa(len(b.cs) + 1), Body: body}
	b.cs = append(b.cs, c)
	return c, nil
}
func (b *bodyTracker) EditComment(_ context.Context, _, id, body string) (tracker.Comment, error) {
	for i := range b.cs {
		if b.cs[i].ID == id {
			b.cs[i].Body = body
			return b.cs[i], nil
		}
	}
	return tracker.Comment{}, errors.New("no comment " + id)
}
func (b *bodyTracker) Subtypes(context.Context, tracker.Issue) ([]string, error) { return nil, nil }
func (b *bodyTracker) ReadBody(context.Context, tracker.Issue) (string, error)   { return b.body, nil }
func (b *bodyTracker) WriteBody(_ context.Context, _ tracker.Issue, body string) error {
	b.body = body
	b.writes++
	return nil
}

// queuePrompter answers each Ask with the next line of a script.
type queuePrompter struct {
	answers   []string
	questions []string
}

func (q *queuePrompter) Ask(question string) (string, error) {
	q.questions = append(q.questions, question)
	if len(q.answers) == 0 {
		return "\n", nil
	}
	a := q.answers[0]
	q.answers = q.answers[1:]
	return a + "\n", nil
}

const refineStoryBody = "## Description\n\nCustomers pay a delivery fee per order.\n\n" +
	"## Acceptance Criteria\n\nScenario: fee per order\n  Given an order of 3 items\n  When the customer checks out\n  Then the fee is $5\n"

// refineRig walks one of the refine-ticket processes with the real actions and
// gates, a stubbed agent and a stubbed person.
type refineRig struct {
	tk *bodyTracker
	// agents are the stubbed agents by name; round 1 is an agent's first run.
	agents map[string]func(round int, ctx *statemachine.Context)
	// decline answers no to the approval before an agent runs, reject to the
	// one after it; round 1 is the first time that agent's approval is asked.
	decline, reject func(agentTask string, round int) bool
	// answers are the person's answers to the questions of the actions.
	answers []string

	runs   map[string]int
	asked  []string
	stdout string
	stderr string
	ctx    *statemachine.Context
}

func (r *refineRig) run(t *testing.T, processName string) error {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	repo := t.TempDir()
	writeAcceptanceTest(t, repo, "@UC-012 @UC-007")
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Paths = map[string]string{"at-test": "system-test/acceptance"}
	prompter := &queuePrompter{answers: r.answers}
	var stdout, stderr bytes.Buffer
	realActions := actions.New()
	actions.RegisterAll(realActions, actions.Deps{Stdout: &stdout, Stderr: &stderr, Prompter: prompter, Tracker: r.tk, Config: cfg, RepoPath: repo})
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		if name == "validate-outputs-and-scopes" || name == "snapshot-working-tree" {
			return func(ctx *statemachine.Context) statemachine.Outcome {
				ctx.Set("outputs-and-scopes-valid", true)
				return statemachine.Outcome{}
			}
		}
		return realActions.Lookup(name)
	}
	r.runs = map[string]int{}
	asks := map[string]int{}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			if name != "human" {
				agent, ok := r.agents[name]
				if !ok {
					t.Fatalf("agent %q ran", name)
				}
				r.runs[name]++
				agent(r.runs[name], ctx)
				return statemachine.Outcome{}
			}
			answer, when := r.decline, "before "
			if strings.HasPrefix(ctx.Params["question"], "Approve output") {
				answer, when = r.reject, "after "
			}
			task := ctx.Params["task-name"]
			asks[when+task]++
			ctx.Set("approval-outcome", "approved")
			if answer != nil && answer(task, asks[when+task]) {
				ctx.Set("approval-outcome", "rejected")
			}
			return statemachine.Outcome{}
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		switch name {
		case "scope-exception-requested", "outputs-and-scopes-valid":
			return capLoopGateFn()(name)
		}
		return realGates.Lookup(name)
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	r.ctx = refineContext(t)
	err = eng.RunProcess(processName, r.ctx)
	r.asked, r.stdout, r.stderr = prompter.questions, stdout.String(), stderr.String()
	return err
}

// refineContext is the Context a refinement starts with.
func refineContext(t *testing.T) *statemachine.Context {
	t.Helper()
	ctx := statemachine.NewContext()
	ctx.Set("run_dir", filepath.Join(t.TempDir(), "run"))
	ctx.Set("issue-num", "42")
	ctx.Set("issue-url", "https://github.com/example/shop/issues/42")
	ctx.Set("issue-handle", "example/shop#42")
	return ctx
}

func always(string, int) bool { return true }

// readWorkingFile is what the agent finds in its working file.
func readWorkingFile(t *testing.T, ctx *statemachine.Context) string {
	t.Helper()
	raw, err := os.ReadFile(ctx.GetString("parsed_concepts"))
	if err != nil {
		t.Fatalf("the agent has no working file: %v", err)
	}
	return string(raw)
}

func writeWorkingFile(t *testing.T, ctx *statemachine.Context, s string) {
	t.Helper()
	if err := os.WriteFile(ctx.GetString("parsed_concepts"), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func preparer(outputs map[string]string) map[string]func(int, *statemachine.Context) {
	return map[string]func(int, *statemachine.Context){"acceptance-criteria-preparer": func(_ int, ctx *statemachine.Context) {
		ctx.Set("product-today", "Checkout charges a delivery fee per order.")
		ctx.Set("story-changes", "The fee becomes $6.")
		for k, v := range outputs {
			ctx.Set(k, v)
		}
	}}
}

func wantMoves(t *testing.T, tk *bodyTracker, want ...string) {
	t.Helper()
	if !slices.Equal(tk.moves, want) {
		t.Errorf("status moves %q, want %q", tk.moves, want)
	}
}

// The preparer's questions go on the ticket as one comment and the story
// becomes Business Needs Prepared, with or without an open question
// (optivem/gh-optivem#587).
func TestPrepareBusinessNeeds_EveryStoryGoesToTheDiscovery(t *testing.T) {
	for name, tc := range map[string]struct {
		outputs map[string]string
		want    []string
	}{
		"open questions": {map[string]string{"open-questions": "Is the fee waived over $100?", "conflicts": "UC-012.3 waives the fee over $50", "use-case": "UC-012", "use-case-why": "it prices the order"},
			[]string{"- Is the fee waived over $100?", "- UC-012.3 waives the fee over $50", "- UC-012 - it prices the order"}},
		"no open question": {nil, []string{"**Open questions**\n\nNone.", "**Conflicts**\n\nNone."}},
	} {
		t.Run(name, func(t *testing.T) {
			mine := tracker.Comment{ID: "1", Body: "### Business needs preparation\n\nMy own notes."}
			r := &refineRig{tk: &bodyTracker{status: tracker.StatusSelected, body: refineStoryBody, cs: []tracker.Comment{mine}}, agents: preparer(tc.outputs)}
			if err := r.run(t, "prepare-business-needs"); err != nil {
				t.Fatal(err)
			}
			wantMoves(t, r.tk, tracker.StatusBusinessNeedsInPreparation, tracker.StatusBusinessNeedsPrepared)
			if len(r.tk.cs) != 2 || r.tk.cs[0] != mine {
				t.Fatalf("comments %+v", r.tk.cs)
			}
			for _, want := range append(tc.want, "Checkout charges a delivery fee", "The fee becomes $6.") {
				if !strings.Contains(r.tk.cs[1].Body, want) {
					t.Errorf("the preparation lacks %q:\n%s", want, r.tk.cs[1].Body)
				}
			}
			if r.tk.writes != 0 || len(r.asked) != 0 {
				t.Errorf("%d body writes, asked %q; want neither", r.tk.writes, r.asked)
			}
		})
	}
}

// Criteria a preparer writes against its instructions never reach the ticket.
func TestPrepareBusinessNeeds_CriteriaNeverReachTheTicket(t *testing.T) {
	r := &refineRig{tk: &bodyTracker{status: tracker.StatusSelected, body: noCriteriaBody}, agents: preparer(nil)}
	report := r.agents["acceptance-criteria-preparer"]
	r.agents["acceptance-criteria-preparer"] = func(round int, ctx *statemachine.Context) {
		report(round, ctx)
		if got := readWorkingFile(t, ctx); got != noCriteriaBody {
			t.Errorf("the agent's copy of the ticket:\n%s", got)
		}
		writeWorkingFile(t, ctx, refineStoryBody)
	}
	if err := r.run(t, "prepare-business-needs"); err != nil {
		t.Fatal(err)
	}
	if r.tk.body != noCriteriaBody || strings.Contains(r.tk.cs[0].Body, "Scenario") {
		t.Errorf("criteria on the ticket:\n%s\n%s", r.tk.body, r.tk.cs[0].Body)
	}
}

// A conflict or question of an earlier preparation stays on the ticket until
// the preparer says it is settled; leaving it out settles nothing
// (optivem/gh-optivem#569).
func TestPrepareBusinessNeeds_UnsettledIsKept(t *testing.T) {
	const conflict, question = "UC-012.3 waives the fee over $50", "Which currency?"
	tk := &bodyTracker{body: refineStoryBody}
	prepare := func(outputs map[string]string) string {
		t.Helper()
		tk.status = tracker.StatusSelected
		r := &refineRig{tk: tk, agents: preparer(outputs)}
		if err := r.run(t, "prepare-business-needs"); err != nil {
			t.Fatal(err)
		}
		return commentWith(tk, "Business needs preparation")
	}
	prepare(map[string]string{"conflicts": conflict, "open-questions": question})
	silent := preparer(nil)["acceptance-criteria-preparer"]
	tk.status = tracker.StatusSelected
	r := &refineRig{tk: tk, agents: map[string]func(int, *statemachine.Context){"acceptance-criteria-preparer": func(round int, ctx *statemachine.Context) {
		if got := readWorkingFile(t, ctx); !strings.Contains(got, conflict) || !strings.Contains(got, question) {
			t.Errorf("the agent is not told what is still open:\n%s", got)
		}
		silent(round, ctx)
	}}}
	if err := r.run(t, "prepare-business-needs"); err != nil {
		t.Fatal(err)
	}
	if b := commentWith(tk, "Business needs preparation"); !strings.Contains(b, conflict) || !strings.Contains(b, question) {
		t.Errorf("dropped:\n%s", b)
	}
	if b := prepare(map[string]string{"conflicts": "none", "open-questions": "none"}); strings.Contains(b, conflict) || strings.Contains(b, question) {
		t.Errorf("settled, but still there:\n%s", b)
	}
}

// Preparing a story again never overwrites what a person wrote inside the parts
// of the earlier preparation: that comment stays, headed as replaced. One that
// would not change is left alone (optivem/gh-optivem#590).
func TestPrepareBusinessNeeds_APersonsEditsAreKept(t *testing.T) {
	tk := &bodyTracker{status: tracker.StatusSelected, body: refineStoryBody}
	outputs := map[string]string{"use-case": "UC-012", "use-case-why": "it prices the order", "design-boundaries": "a new provider"}
	prepare := func() *refineRig {
		t.Helper()
		tk.status = tracker.StatusSelected
		r := &refineRig{tk: tk, agents: preparer(outputs)}
		if err := r.run(t, "prepare-business-needs"); err != nil {
			t.Fatal(err)
		}
		return r
	}
	prepare()
	if r := prepare(); len(tk.cs) != 1 || r.stderr != "" {
		t.Fatalf("the same preparation: stderr %q, comments %+v", r.stderr, tk.cs)
	}
	edits := []string{"fee per order, says Ann.", "UC-007 - says Bob", "no provider, says Cat"}
	for i, old := range []string{"fee per order.", "UC-012 - it prices the order", "a new provider"} {
		tk.cs[0].Body = strings.Replace(tk.cs[0].Body, old, edits[i], 1)
	}
	r := prepare()
	kept := commentWith(tk, "Business needs preparation (replaced)")
	for _, want := range edits {
		if !strings.Contains(kept, want) {
			t.Errorf("the edit %q is gone: %+v", want, tk.cs)
		}
	}
	if len(tk.cs) != 2 || !strings.Contains(r.stderr, `headed "(replaced)"`) {
		t.Errorf("stderr %q, comments %+v", r.stderr, tk.cs)
	}
}

// A preparation the person declines gives the story back; one that cannot be
// written, or a story someone else took, stops the run before the next status.
func TestPrepareBusinessNeeds_Stops(t *testing.T) {
	r := &refineRig{tk: &bodyTracker{status: tracker.StatusSelected, body: refineStoryBody}, agents: preparer(nil), decline: always}
	if err := r.run(t, "prepare-business-needs"); err == nil || !strings.Contains(err.Error(), "PREPARATION_DECLINED") {
		t.Errorf("err = %v", err)
	}
	wantMoves(t, r.tk, tracker.StatusBusinessNeedsInPreparation, tracker.StatusSelected)
	if r.runs["acceptance-criteria-preparer"] != 0 || len(r.tk.cs) != 0 {
		t.Errorf("agent runs %v, comments %+v", r.runs, r.tk.cs)
	}

	r = &refineRig{tk: &bodyTracker{status: tracker.StatusSelected, body: refineStoryBody, csErr: errors.New("HTTP 403")}, agents: preparer(nil)}
	if err := r.run(t, "prepare-business-needs"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v; a preparation that cannot be written stops the run", err)
	}
	wantMoves(t, r.tk, tracker.StatusBusinessNeedsInPreparation)

	r = &refineRig{tk: &bodyTracker{status: tracker.StatusBusinessNeedsPrepared, body: refineStoryBody}, agents: preparer(nil)}
	if err := r.run(t, "prepare-business-needs"); !errors.Is(err, tracker.ErrClaimLost) {
		t.Errorf("err = %v, want the lost claim", err)
	}
	wantMoves(t, r.tk)
}

const noCriteriaBody = "## Description\n\nCustomers pay a delivery fee per order.\n"

// confirmRun runs the two steps where the person confirms the preparer's
// proposal, against a tracker holding refineStoryBody. answers are the
// person's answers.
func confirmRun(t *testing.T, useCase, related string, answers ...string) (*bodyTracker, *queuePrompter, *statemachine.Context, string) {
	t.Helper()
	// The acceptance tests already carry every use case tag the tests
	// below confirm, so the coverage check files nothing.
	dir := t.TempDir()
	writeAcceptanceTest(t, dir, "@UC-012 @UC-007")
	return confirmRunIn(t, dir, &fakeGh{}, useCase, related, answers...)
}

// confirmRunIn is confirmRun against the repo at repoDir (whose acceptance
// tests are under at-test) and the gh fake gh.
func confirmRunIn(t *testing.T, repoDir string, gh *fakeGh, useCase, related string, answers ...string) (*bodyTracker, *queuePrompter, *statemachine.Context, string) {
	t.Helper()
	ghTracker, err := github.New("https://github.com/example/shop", gh)
	if err != nil {
		t.Fatal(err)
	}
	tk := &bodyTracker{body: refineStoryBody, gh: ghTracker}
	prompter := &queuePrompter{answers: answers}
	var stdout bytes.Buffer
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Paths = map[string]string{"at-test": "system-test/acceptance"}
	real := actions.New()
	actions.RegisterAll(real, actions.Deps{Stdout: &stdout, Stderr: &bytes.Buffer{}, Prompter: prompter, Tracker: tk, Gh: gh, Config: cfg, RepoPath: repoDir})
	ctx := refineContext(t)
	if useCase != "" {
		ctx.Set("use-case", useCase)
		ctx.Set("use-case-why", "the story changes how checkout prices an order")
	}
	if related != "" {
		ctx.Set("related-stories", related)
	}
	for _, step := range []string{"confirm-use-case-and-related", "check-use-case-coverage"} {
		if out := real.Lookup(step)(ctx); out.Err != nil {
			t.Fatalf("%s: %v", step, out.Err)
		}
	}
	return tk, prompter, ctx, stdout.String()
}

// TestConfirmUseCase_ProposesUseCaseAndRelated: the preparer's proposal is shown
// with its lines of why, the person keeps it, the criteria get the @UC tag and
// the body a Related: line that RelatedRefs reads back.
func TestConfirmUseCase_ProposesUseCaseAndRelated(t *testing.T) {
	tk, prompter, ctx, out := confirmRun(t, "UC-012",
		"#17 - also changes the checkout fee\n#23 - same use case, the fee waiver", "", "")
	for _, want := range []string{"UC-012 - the story changes how checkout prices an order", "#17 - also changes the checkout fee", "#23 - same use case"} {
		if !strings.Contains(out, want) {
			t.Errorf("proposal output missing %q:\n%s", want, out)
		}
	}
	if len(prompter.questions) != 2 {
		t.Fatalf("asked %d questions, want 2 (use case, close stories)", len(prompter.questions))
	}
	if !strings.Contains(tk.body, "@UC-012\nScenario: fee per order") {
		t.Errorf("criteria not tagged @UC-012:\n%s", tk.body)
	}
	if !strings.Contains(tk.body, "Related: #17, #23") {
		t.Errorf("body missing the Related: line:\n%s", tk.body)
	}
	if _, err := intake.Parse(tk.body); err != nil {
		t.Errorf("written body no longer parses: %v\n%s", err, tk.body)
	}
	if got := actions.RelatedRefs(tk.body); strings.Join(got, ",") != "#17,#23" {
		t.Errorf("RelatedRefs = %v, want [#17 #23]", got)
	}
	if got := ctx.GetString("use-case"); got != "UC-012" {
		t.Errorf("use-case = %q, want UC-012", got)
	}
}

// TestConfirmUseCase_PersonCorrectsProposal: the person corrects the use case
// and the close stories in the same sitting; the corrections are written.
func TestConfirmUseCase_PersonCorrectsProposal(t *testing.T) {
	tk, _, _, _ := confirmRun(t, "UC-012", "#17 - also changes the checkout fee", "UC-007", "#31, #40")
	if !strings.Contains(tk.body, "@UC-007\nScenario:") || strings.Contains(tk.body, "UC-012") {
		t.Errorf("criteria not retagged @UC-007:\n%s", tk.body)
	}
	if !strings.Contains(tk.body, "Related: #31, #40") || strings.Contains(tk.body, "#17") {
		t.Errorf("Related: line not corrected:\n%s", tk.body)
	}
}

// TestConfirmUseCase_NoCloseStoryNoRelatedLine: a story with no close ready
// story gets no Related: line (it runs with k = 1); so does one whose close
// stories the person removes with "-".
func TestConfirmUseCase_NoCloseStoryNoRelatedLine(t *testing.T) {
	tk, _, _, _ := confirmRun(t, "UC-012", "", "", "")
	if strings.Contains(tk.body, "Related:") || actions.RelatedRefs(tk.body) != nil {
		t.Errorf("body has a Related: line with no close story:\n%s", tk.body)
	}
	if !strings.Contains(tk.body, "@UC-012") {
		t.Errorf("criteria not tagged:\n%s", tk.body)
	}
	tk, _, _, _ = confirmRun(t, "UC-012", "#17 - close", "", "-")
	if strings.Contains(tk.body, "Related:") {
		t.Errorf("Related: line kept after the person answered '-':\n%s", tk.body)
	}
}

// TestConfirmUseCase_NoProposalTouchesNothing: a bug or task refinement
// proposes no use case; the confirm step asks nothing and writes nothing.
func TestConfirmUseCase_NoProposalTouchesNothing(t *testing.T) {
	tk, prompter, _, _ := confirmRun(t, "", "")
	if len(prompter.questions) != 0 || tk.writes != 0 {
		t.Errorf("asked %d, wrote %d; want 0/0", len(prompter.questions), tk.writes)
	}
}

// writeAcceptanceTest writes one acceptance test carrying tags under the
// at-test path of repoDir.
func writeAcceptanceTest(t *testing.T, repoDir, tags string) {
	t.Helper()
	dir := filepath.Join(repoDir, "system-test", "acceptance")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "// " + tags + "\nfunc TestCheckoutFee(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "checkout_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeGh answers the GitHub REST calls of the cover-legacy step: the open
// cover-legacy tasks (openTasks, JSON), a filed task (#51), the story's
// blockers (none), a read of the blocker (#51 or #33) and the link. It
// records every call.
type fakeGh struct {
	openTasks string
	calls     []string
}

func (g *fakeGh) Run(_ context.Context, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	g.calls = append(g.calls, call)
	switch {
	case strings.Contains(call, "issues?state=open"):
		if g.openTasks == "" {
			return []byte("[]"), nil
		}
		return []byte(g.openTasks), nil
	case strings.HasPrefix(call, "api -X POST repos/example/shop/issues "):
		return []byte(`{"id":900,"number":51}`), nil
	case strings.HasPrefix(call, "api repos/example/shop/issues/42/dependencies/blocked_by"):
		return []byte("[]"), nil
	case call == "api repos/example/shop/issues/51":
		return []byte(`{"id":900,"number":51}`), nil
	case call == "api repos/example/shop/issues/33":
		return []byte(`{"id":700,"number":33}`), nil
	default:
		return []byte("{}"), nil
	}
}

// called reports whether a recorded call starts with prefix.
func (g *fakeGh) called(prefix string) string {
	for _, c := range g.calls {
		if strings.HasPrefix(c, prefix) {
			return c
		}
	}
	return ""
}

// TestConfirmUseCase_UntestedUseCaseFilesCoverLegacy: no acceptance test
// carries UC-012, the person takes the recommendation, so a cover-legacy Task
// is filed for UC-012 and linked as blocking the story.
func TestConfirmUseCase_UntestedUseCaseFilesCoverLegacy(t *testing.T) {
	dir := t.TempDir()
	writeAcceptanceTest(t, dir, "@UC-0123 @UC-007.2")
	gh := &fakeGh{}
	tk, prompter, _, out := confirmRunIn(t, dir, gh, "UC-012", "", "", "", "")
	if !strings.Contains(out, "UC-012 has no acceptance tests") || !strings.Contains(out, "Recommended: cover UC-012 first") {
		t.Errorf("recommendation not shown:\n%s", out)
	}
	if len(prompter.questions) != 3 {
		t.Errorf("asked %d questions, want 3 (use case, close stories, cover first)", len(prompter.questions))
	}
	create := gh.called("api -X POST repos/example/shop/issues ")
	for _, want := range []string{"title=Cover UC-012 with acceptance tests", "type=Task", "labels[]=subtype:legacy-coverage"} {
		if !strings.Contains(create, want) {
			t.Errorf("filed task missing %q: %q", want, create)
		}
	}
	if link := gh.called("api -X POST repos/example/shop/issues/42/dependencies/blocked_by"); !strings.Contains(link, "issue_id=900") {
		t.Errorf("story not blocked by the filed task; calls:\n%s", strings.Join(gh.calls, "\n"))
	}
	if strings.Contains(tk.body, "## Decisions") {
		t.Errorf("a Decisions entry was written though the person agreed:\n%s", tk.body)
	}
}

// TestConfirmUseCase_UntestedUseCaseFindsOpenCoverLegacy: an open cover-legacy
// Task for the use case already exists, so it is linked, not filed again.
func TestConfirmUseCase_UntestedUseCaseFindsOpenCoverLegacy(t *testing.T) {
	gh := &fakeGh{openTasks: `[{"id":700,"number":33,"title":"Cover UC-012 with acceptance tests","body":""}]`}
	confirmRunIn(t, t.TempDir(), gh, "UC-012", "", "", "", "y")
	if c := gh.called("api -X POST repos/example/shop/issues "); c != "" {
		t.Errorf("filed a second task: %q", c)
	}
	if link := gh.called("api -X POST repos/example/shop/issues/42/dependencies/blocked_by"); !strings.Contains(link, "issue_id=700") {
		t.Errorf("story not blocked by the open task #33; calls:\n%s", strings.Join(gh.calls, "\n"))
	}
}

// TestConfirmUseCase_UntestedUseCaseDeclined: the person declines to cover
// first; nothing is filed and the decline is written under Decisions.
func TestConfirmUseCase_UntestedUseCaseDeclined(t *testing.T) {
	gh := &fakeGh{}
	tk, _, _, _ := confirmRunIn(t, t.TempDir(), gh, "UC-012", "", "", "", "n", "the change is a copy fix")
	if len(gh.calls) != 0 {
		t.Errorf("gh called after a decline: %v", gh.calls)
	}
	if !strings.Contains(tk.body, "## Decisions\n\n- Change UC-012 without covering it with acceptance tests first") || !strings.Contains(tk.body, "the change is a copy fix") {
		t.Errorf("decline not recorded under Decisions:\n%s", tk.body)
	}
	if _, err := intake.Parse(tk.body); err != nil {
		t.Errorf("body with Decisions no longer parses: %v", err)
	}
}

// TestConfirmUseCase_TestedUseCaseFilesNothing: a use case that already has
// acceptance tests asks nothing more and files nothing.
func TestConfirmUseCase_TestedUseCaseFilesNothing(t *testing.T) {
	dir := t.TempDir()
	writeAcceptanceTest(t, dir, "@UC-012.3")
	gh := &fakeGh{}
	_, prompter, _, out := confirmRunIn(t, dir, gh, "UC-012", "", "", "")
	if len(gh.calls) != 0 || len(prompter.questions) != 2 || strings.Contains(out, "no acceptance tests") {
		t.Errorf("gh calls %v, questions %d, output:\n%s", gh.calls, len(prompter.questions), out)
	}
}
