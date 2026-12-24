package actions

import (
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The gap finder of characterize (optivem/gh-optivem#383, part of
// optivem/gh-optivem#368): characterize proposes only the use cases the
// coverage baseline (cover_legacy_baseline.go) misses, and a rerun stays
// cheap. Decided on optivem/gh-optivem#368: a rerun looks only at the system
// code changed since the last `#characterize` commit (the commits
// characterize makes all start with it); with no such commit (a first
// adoption) it scans the whole system.
//
// find-coverage-gap decides the scan and stamps the brief the use case
// diagram writer gets (coverage-gap): the use cases already covered, which it
// leaves untouched, and on a rerun the changed system files it reads for new
// behaviour. The writer proposes the new use cases in the diagram's review
// PR; the product owner approves them by merging it. A rerun with no system
// change since the last `#characterize` commit has no gap: the diagram step
// is skipped and the run goes on to the next uncovered use case.
//
// A rerun with a gap is a new diagram round: coverage-gap-round
// ("gap-<short base>") is appended to the diagram unit's id (driver
// resumeUnitKeyState), so it gets its own review branch and PR instead of
// being skipped as the merged first diagram. pick-next-use-case clears the
// round, so the use case units' ids never carry it.
//
// The diff covers the system paths of the repo characterize commits to (a
// monorepo). In a multirepo project the system repos hold no `#characterize`
// commit, so every run there is a full scan.
//
// State keys: reads coverage-baseline; writes coverage-gap-scope (full |
// diff), coverage-gap-base (the last #characterize commit, diff only),
// coverage-gap-files (the changed system files, newline-joined),
// coverage-gap-left (the gate: false only on a rerun with no change),
// coverage-gap-round and coverage-gap.

// ActionFindCoverageGap is the gap finder's service task.
const ActionFindCoverageGap = "find-coverage-gap"

const (
	CtxKeyCoverageGapScope = "coverage-gap-scope"
	CtxKeyCoverageGapBase  = "coverage-gap-base"
	CtxKeyCoverageGapFiles = "coverage-gap-files"
	CtxKeyCoverageGapLeft  = "coverage-gap-left"
	CtxKeyCoverageGapRound = "coverage-gap-round"
	CtxKeyCoverageGap      = "coverage-gap"
)

// Scan scopes of the gap finder.
const (
	GapScanFull = "full"
	GapScanDiff = "diff"
)

// characterizeCommitGrep matches the subject of every commit characterize
// makes ("#characterize Characterize legacy system - <layer>").
const characterizeCommitGrep = "^#characterize "

// CoverageGapScan is the gap finder's scan: the whole system, or the system
// files changed since Base.
type CoverageGapScan struct {
	Scope string
	Base  string
	Files []string
}

// Left reports whether there is anything to scan.
func (s CoverageGapScan) Left() bool { return s.Scope == GapScanFull || len(s.Files) > 0 }

// Round is the diagram unit's round suffix: "" on a full scan (the first
// diagram), "gap-<short base>" on a rerun with changes.
func (s CoverageGapScan) Round() string {
	if s.Scope != GapScanDiff || len(s.Files) == 0 {
		return ""
	}
	short := s.Base
	if len(short) > 12 {
		short = short[:12]
	}
	return "gap-" + short
}

// Brief is what the use case diagram writer reads: the covered use cases to
// keep and, on a rerun, the files to read. "" on a full scan of a blank
// slate (the first diagram, unchanged).
func (s CoverageGapScan) Brief(baseline string, covered bool) string {
	var b strings.Builder
	switch s.Scope {
	case GapScanDiff:
		fmt.Fprintf(&b, "This is a rerun: read only the system files changed since the last characterize commit (%s) for behaviour no listed use case covers:\n\n", s.Base)
		for _, f := range s.Files {
			fmt.Fprintf(&b, "- `%s`\n", f)
		}
		b.WriteString("\n")
	default:
		if !covered {
			return ""
		}
		b.WriteString("This is a first adoption with existing coverage: scan the whole system for behaviour no listed use case covers.\n\n")
	}
	b.WriteString("Already covered (the coverage baseline). Leave every one of these use cases as it is: its id, title, row in the use case table, diagram node, area and priority row. Add a new use case only for behaviour none of them covers, numbered after the highest existing UC-NNN id, with its own table row, its node in the diagram of one area and its priority row; if there is none, change nothing and say so.\n\n")
	b.WriteString(strings.TrimSpace(baseline))
	b.WriteString("\n")
	return b.String()
}

// findCoverageGap is the find-coverage-gap service task.
func (a actions) findCoverageGap(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionFindCoverageGap, err)}
	}
	scan, err := a.coverageGapScan()
	if err != nil {
		return fail(err)
	}
	baseline := ctx.GetString(CtxKeyCoverageBaseline)
	covered := strings.TrimSpace(ctx.GetString(CtxKeyCoverageBaselineUseCases)) != ""
	ctx.Set(CtxKeyCoverageGapScope, scan.Scope)
	setOrUnset(ctx, CtxKeyCoverageGapBase, scan.Base)
	setOrUnset(ctx, CtxKeyCoverageGapFiles, strings.Join(scan.Files, "\n"))
	ctx.Set(CtxKeyCoverageGapLeft, scan.Left())
	setOrUnset(ctx, CtxKeyCoverageGapRound, scan.Round())
	setOrUnset(ctx, CtxKeyCoverageGap, scan.Brief(baseline, covered))
	switch {
	case scan.Scope == GapScanFull:
		fmt.Fprintln(a.deps.Out.Phase, "Coverage gap: no earlier characterize commit, so the whole system is scanned.")
	case scan.Left():
		fmt.Fprintf(a.deps.Out.Phase, "Coverage gap: %d system file(s) changed since the last characterize commit %s; new use cases are proposed for them in a diagram PR.\n", len(scan.Files), scan.Base)
	default:
		fmt.Fprintf(a.deps.Out.Phase, "Coverage gap: no system change since the last characterize commit %s; no new use case to propose.\n", scan.Base)
	}
	return statemachine.Outcome{}
}

// coverageGapScan finds the last #characterize commit and the system files
// changed since it, or a full scan when there is none (or the project is
// multirepo).
func (a actions) coverageGapScan() (CoverageGapScan, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return CoverageGapScan{}, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	if cfg.RepoStrategy == projectconfig.RepoStrategyMultiRepo {
		return CoverageGapScan{Scope: GapScanFull}, nil
	}
	repos, err := systemRepoPaths(cfg)
	if err != nil {
		return CoverageGapScan{}, err
	}
	out, err := a.gitIn(a.deps.RepoPath, "log", "-1", "--format=%H", "--grep="+characterizeCommitGrep, "HEAD")
	if err != nil {
		return CoverageGapScan{}, fmt.Errorf("find the last characterize commit: %w", err)
	}
	base := strings.TrimSpace(string(out))
	if base == "" {
		return CoverageGapScan{Scope: GapScanFull}, nil
	}
	var paths []string
	for _, r := range repos {
		paths = append(paths, r.Paths...)
	}
	args := append([]string{"diff", "--name-only", base, "HEAD", "--"}, paths...)
	out, err = a.gitIn(a.deps.RepoPath, args...)
	if err != nil {
		return CoverageGapScan{}, fmt.Errorf("diff the system since %s: %w", base, err)
	}
	scan := CoverageGapScan{Scope: GapScanDiff, Base: base}
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			scan.Files = append(scan.Files, line)
		}
	}
	return scan, nil
}
