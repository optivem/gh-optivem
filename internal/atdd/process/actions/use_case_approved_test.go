package actions

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// approveUseCases writes the use case diagram and records the user's approvals
// as kickoff and use-case do: of the diagram, and of the final narrative of each
// of its use cases. One without a narrative gets one. Those in except are not
// approved.
func approveUseCases(t *testing.T, root, diagram string, except ...string) {
	t.Helper()
	writeRepoFile(t, root, "docs/product.md", "The shop lets a customer browse the products and place an order for them. A clerk sees the orders, ships them and can cancel one that was not shipped yet.\n")
	writeRepoFile(t, root, "docs/use-cases/system-context.md", "# System context\n")
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", diagram)
	l := kickoff.Layout{Root: root, UseCases: loopConfig().UseCasesPath()}
	prog := &kickoff.Progress{Approvals: map[string]kickoff.Approval{}, UseCases: map[string]kickoff.Approval{}}
	for _, ph := range []kickoff.Phase{kickoff.PhaseContext, kickoff.PhaseDiagram} {
		fp, err := kickoff.Fingerprint(l, ph)
		if err != nil {
			t.Fatal(err)
		}
		prog.Approvals[string(ph)] = kickoff.Approval{By: "vj", At: "2026-12-28T10:00:00Z", Fingerprint: fp}
	}
	for _, id := range spec.ParseUseCaseDiagram(diagram).UseCases() {
		if slices.Contains(except, id) {
			continue
		}
		approveNarrative(t, l, prog, id)
	}
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
}

func approveNarrative(t *testing.T, l kickoff.Layout, prog *kickoff.Progress, id string) {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(l.Abs(l.UseCasesRel()), id+"-*.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		found = []string{id + "-x.md"}
		writeRepoFile(t, l.Root, path.Join(l.UseCasesRel(), found[0]), "---\nid: "+id+"\ntitle: Use case "+id+"\n---\n\n## Main scenario\n1. It works.\n\n- "+id+".1: It works.\n")
	}
	if err := prog.ApproveUseCase(l, id, path.Join(l.UseCasesRel(), filepath.Base(found[0])), "vj", time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

// approvedCall runs the check before the system starts and then the pick, as a
// call does.
func approvedCall(t *testing.T, root string) (picked, out string, err error) {
	t.Helper()
	buf := &bytes.Buffer{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: buf, Review: &fakePickReview{}, UseCaseTickets: &fakeUseCaseTickets{}, Tracker: &useCaseStatusTracker{}})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	for _, step := range []func(*statemachine.Context) statemachine.Outcome{a.checkUseCasesApproved, a.pickNextUseCase} {
		if o := step(ctx); o.Err != nil {
			return "", buf.String(), o.Err
		}
	}
	return ctx.GetString(CtxKeyUseCaseID), buf.String(), nil
}

// Without an approved diagram the message names the kickoff command: the one for
// an existing system when there never was one, a plain kickoff after a change.
func TestCheckUseCasesApproved_Diagram(t *testing.T) {
	root := useCaseRepo(t)
	if _, _, err := approvedCall(t, root); err == nil || !strings.Contains(err.Error(), "run `gh optivem kickoff --existing-system` first") {
		t.Errorf("no diagram: err = %v", err)
	}
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1"))
	if _, _, err := approvedCall(t, root); err == nil || !strings.Contains(err.Error(), "run `gh optivem kickoff --existing-system` first") {
		t.Errorf("a diagram nobody approved: err = %v", err)
	}
	approveUseCases(t, root, useCaseDiagram("UC-001=1"))
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2"))
	if _, _, err := approvedCall(t, root); err == nil || !strings.Contains(err.Error(), "changed since approval by vj") || !strings.Contains(err.Error(), "run `gh optivem kickoff` first") {
		t.Errorf("a diagram changed since its approval: err = %v", err)
	}
}

// A use case without an approved final narrative is refused with the command to
// run first, and so is one that depends on it; the next approved one by priority
// is taken.
func TestPickNextUseCase_RefusesWhatIsNotApproved(t *testing.T) {
	root := useCaseRepo(t)
	diagram := withDependencies(useCaseDiagram("UC-001=4", "UC-002=1", "UC-003=2", "UC-004=3"), "UC-002>UC-003")
	approveUseCases(t, root, diagram, "UC-002", "UC-004")
	picked, out, err := approvedCall(t, root)
	if err != nil || picked != "UC-001" {
		t.Fatalf("picked %q, %v; want UC-001, the first one that is approved", picked, err)
	}
	for _, want := range []string{
		"UC-002 is refused: its final narrative is not approved yet; run `gh optivem use-case UC-002` first.",
		"UC-003 is refused: it depends on UC-002, which comes first.",
		"UC-004 is refused: its final narrative is not written yet; run `gh optivem use-case UC-004` first.",
	} {
		if strings.Count(out, want) != 1 {
			t.Errorf("output %q does not say once: %s", out, want)
		}
	}
}

// With no approved use case left the call fails before the system starts, and
// lists them all.
func TestCheckUseCasesApproved_NoneLeft(t *testing.T) {
	root := useCaseRepo(t)
	approveUseCases(t, root, useCaseDiagram("UC-001=1", "UC-002=2", "UC-003=3"))
	tagUseCase(t, root, "UC-003")
	p := filepath.Join(root, "docs", "use-cases", "UC-001-browse-products.md")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, root, "docs/use-cases/UC-001-browse-products.md", string(data)+"\nMore.\n")
	writeRepoFile(t, root, "docs/use-cases/UC-002-place-order.md", strings.Replace(useCaseWithESCC, "- UC-002.1: An order is placed.\n", "", 1))
	l := kickoff.Layout{Root: root, UseCases: loopConfig().UseCasesPath()}
	prog, err := kickoff.LoadProgress(l)
	if err != nil {
		t.Fatal(err)
	}
	approveNarrative(t, l, prog, "UC-002")
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	a := loopActions(root)
	o := a.checkUseCasesApproved(statemachine.NewContext())
	if o.Err == nil {
		t.Fatal("want a refusal")
	}
	for _, want := range []string{
		"UC-001 is refused: its final narrative is not approved (changed since its approval); run `gh optivem use-case UC-001` first.",
		"UC-002 is refused: its final narrative has no acceptance criterion UC-002.M to write a test from; run `gh optivem use-case narrative UC-002 --feedback",
	} {
		if !strings.Contains(o.Err.Error(), want) {
			t.Errorf("err = %v, want it to say %q", o.Err, want)
		}
	}
	if strings.Contains(o.Err.Error(), "UC-003") {
		t.Errorf("err = %v names UC-003, which has its tests", o.Err)
	}
	// The pick refuses the same, e.g. when the approved one waits for a person.
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "characterize")
	b := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: &fakePickReview{}, UseCaseTickets: &fakeUseCaseTickets{}, Tracker: &useCaseStatusTracker{}})
	if o := b.pickNextUseCase(ctx); o.Err == nil || !strings.Contains(o.Err.Error(), "UC-001 is refused") {
		t.Errorf("pick: err = %v, want the refusal", o.Err)
	}
}
