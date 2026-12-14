package actions

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// gapRun runs find-coverage-gap on root with the given baseline.
func gapRun(t *testing.T, root, baselineIDs string) (*statemachine.Context, string) {
	t.Helper()
	out := &bytes.Buffer{}
	ctx := statemachine.NewContext()
	if baselineIDs != "" {
		ctx.Set(CtxKeyCoverageBaselineUseCases, baselineIDs)
		ctx.Set(CtxKeyCoverageBaseline, "- UC-001 Browse Products: in the diagram (priority 1), 2 tagged test(s)")
	}
	if o := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: out}).findCoverageGap(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	return ctx, out.String()
}

// optivem/gh-optivem#383: with no #characterize commit the gap finder does a
// full scan: the diagram step runs, as its first round (no round suffix). A
// blank slate gets no brief (the first diagram is unchanged); existing
// coverage (a first adoption) gets the baseline to keep.
func TestFindCoverageGap_FullScanWithoutCharacterizeCommit(t *testing.T) {
	root := gitRepo(t, map[string]string{"system/monolith/src/Order.java": "class Order {}\n"})
	ctx, out := gapRun(t, root, "")
	if got := ctx.GetString(CtxKeyCoverageGapScope); got != GapScanFull {
		t.Errorf("scope = %q, want full", got)
	}
	if left, _ := ctx.Get(CtxKeyCoverageGapLeft).(bool); !left {
		t.Error("coverage-gap-left = false on a full scan")
	}
	if r := ctx.GetString(CtxKeyCoverageGapRound); r != "" {
		t.Errorf("round = %q on the first diagram, want none", r)
	}
	if b := ctx.GetString(CtxKeyCoverageGap); b != "" {
		t.Errorf("brief = %q on a blank slate, want none", b)
	}
	if !strings.Contains(out, "whole system is scanned") {
		t.Errorf("output = %q", out)
	}

	ctx, _ = gapRun(t, root, "UC-001")
	if b := ctx.GetString(CtxKeyCoverageGap); !strings.Contains(b, "first adoption") || !strings.Contains(b, "UC-001 Browse Products") || !strings.Contains(b, "Leave every one of these use cases as it is") {
		t.Errorf("brief = %q, want the baseline to keep on a first adoption", b)
	}
}

// optivem/gh-optivem#383: a rerun looks only at the system files changed
// since the last #characterize commit: changes outside the system paths and
// before that commit are not in the scan. The diagram gets a new round.
func TestFindCoverageGap_RerunDiffsSinceLastCharacterizeCommit(t *testing.T) {
	root := gitRepo(t, map[string]string{"system/monolith/src/Order.java": "class Order {}\n"})
	writeRepoFile(t, root, "system/monolith/src/Old.java", "class Old {}\n")
	commitAll(t, root, "Add old behaviour before characterize")
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1"))
	commitAll(t, root, "#characterize Characterize legacy system - USE CASE DIAGRAM")
	base := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	writeRepoFile(t, root, "system/monolith/src/Coupon.java", "class Coupon {}\n")
	writeRepoFile(t, root, "README.md", "coupons\n")
	commitAll(t, root, "Add coupons (test-last)")

	ctx, out := gapRun(t, root, "UC-001")
	if got := ctx.GetString(CtxKeyCoverageGapScope); got != GapScanDiff {
		t.Fatalf("scope = %q, want diff", got)
	}
	if got := ctx.GetString(CtxKeyCoverageGapBase); got != base {
		t.Errorf("base = %q, want the #characterize commit %s", got, base)
	}
	if got := strings.Split(ctx.GetString(CtxKeyCoverageGapFiles), "\n"); !slices.Equal(got, []string{"system/monolith/src/Coupon.java"}) {
		t.Errorf("files = %q, want only the system file changed since the commit", got)
	}
	if left, _ := ctx.Get(CtxKeyCoverageGapLeft).(bool); !left {
		t.Error("coverage-gap-left = false with a system change")
	}
	if got := ctx.GetString(CtxKeyCoverageGapRound); got != "gap-"+base[:12] {
		t.Errorf("round = %q, want gap-%s", got, base[:12])
	}
	b := ctx.GetString(CtxKeyCoverageGap)
	if !strings.Contains(b, "`system/monolith/src/Coupon.java`") || strings.Contains(b, "Old.java") || !strings.Contains(b, "UC-001 Browse Products") {
		t.Errorf("brief = %q, want the changed file and the baseline", b)
	}
	if !strings.Contains(out, "1 system file(s) changed") {
		t.Errorf("output = %q", out)
	}
}

// A rerun with no system change since the last #characterize commit has no
// gap: the diagram step is skipped.
func TestFindCoverageGap_RerunWithoutSystemChangeHasNoGap(t *testing.T) {
	root := gitRepo(t, map[string]string{"system/monolith/src/Order.java": "class Order {}\n"})
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1"))
	commitAll(t, root, "#characterize Characterize legacy system - USE CASE DIAGRAM")
	writeRepoFile(t, root, "README.md", "docs only\n")
	commitAll(t, root, "Docs")

	ctx, out := gapRun(t, root, "UC-001")
	if left, set := ctx.Get(CtxKeyCoverageGapLeft).(bool); !set || left {
		t.Errorf("coverage-gap-left = %v (set %v), want false", left, set)
	}
	if r := ctx.GetString(CtxKeyCoverageGapRound); r != "" {
		t.Errorf("round = %q, want none", r)
	}
	if !strings.Contains(out, "no new use case to propose") {
		t.Errorf("output = %q", out)
	}
}

// pick-next-use-case clears the diagram's gap round, so no use case unit id
// carries it.
func TestPickNextUseCase_ClearsGapRound(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1", "UC-002=2"))
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: &fakePickReview{}, UseCaseTickets: &fakeUseCaseTickets{}, Tracker: &useCaseStatusTracker{}})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	ctx.Set(CtxKeyCoverageGapRound, "gap-0123456789ab")
	if o := a.pickNextUseCase(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if r := ctx.GetString(CtxKeyCoverageGapRound); r != "" {
		t.Errorf("round = %q after the pick, want cleared", r)
	}
}
