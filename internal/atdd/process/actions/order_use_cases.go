package actions

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Use case dependencies of the characterize flow (optivem/gh-optivem#307).
// They come from the specs, not from the diagram writer: the spec agent
// derives them from each criterion's Given/When/Then and adds them to the use
// case diagram (spec.UseCaseDiagramFile) under UseCaseDependenciesHeading, in
// the use case's spec PR. The section holds one mermaid block in the
// spec.ParseDependencies format (a node line per use case an edge names, then
// `UC-A -->|"<reason>"| UC-B`: B needs data A creates); a cycle, an edge or
// node naming a use case the diagram's priorities table does not list, and a
// use case file the table does not list are hard errors.
//
// next-unspecced-dependency runs in the spec unit after the use case's spec:
// it picks one use case the current one transitively depends on that has no
// spec yet, so the spec unit specs it too, in the same call and the same spec
// PR (the unit loops until none is left).
//
// State keys: reads use-case-id; writes dependency-to-spec (the use case to
// spec next) and dependency-to-spec-left (bool, the loop's branch signal).
//
// A use case is covered when at least one acceptance test on the base branch
// is tagged with one of its UC-NNN.M criteria (its tests PR merged):
// re-derived from the files, so a resumed call decides the same. On a
// characterize review branch the pick resumes that branch's use case instead
// (use_case_pick.go), so tests committed there never count.

// UseCaseDependenciesHeading starts the dependencies section of the use case
// diagram.
const UseCaseDependenciesHeading = spec.UseCaseDependenciesHeading

const (
	// CtxKeyDependencyToSpec is the dependency the spec unit specs next.
	CtxKeyDependencyToSpec = "dependency-to-spec"
	// CtxKeyDependencyToSpecLeft is the dependency loop's branch signal.
	CtxKeyDependencyToSpecLeft = "dependency-to-spec-left"
)

func (a actions) nextUnspeccedDependency(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("next-unspecced-dependency: %w", err)}
	}
	cur := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID))
	if cur == "" {
		return fail(fmt.Errorf("%s is not in State; a use case must have been picked first", CtxKeyUseCaseID))
	}
	deps, _, err := a.useCaseDependencies()
	if err != nil {
		return fail(err)
	}
	ucs, _, err := a.loadUseCases()
	if err != nil {
		return fail(err)
	}
	specced := map[string]bool{}
	for _, uc := range ucs {
		specced[uc.ID] = true
	}
	var missing []string
	for id := range deps.Prerequisites()[cur] {
		if id != cur && !specced[id] {
			missing = append(missing, id)
		}
	}
	prev := ctx.GetString(CtxKeyDependencyToSpec)
	if len(missing) == 0 {
		ctx.Set(CtxKeyDependencyToSpecLeft, false)
		ctx.Unset(CtxKeyDependencyToSpec)
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: every use case it depends on has a spec.\n", cur)
		return statemachine.Outcome{}
	}
	slices.SortFunc(missing, spec.CompareUseCaseIDs)
	next := missing[0]
	if next == prev {
		return fail(fmt.Errorf("use case %s still has no spec after the spec writer ran for it (a dependency of %s)", next, cur))
	}
	ctx.Set(CtxKeyDependencyToSpec, next)
	ctx.Set(CtxKeyDependencyToSpecLeft, true)
	fmt.Fprintf(a.deps.Out.Phase, "Use case %s depends on %s, which has no spec yet: it is specced in this spec PR.\n", cur, next)
	return statemachine.Outcome{}
}

// loadUseCaseDependencies reads the use cases of the use case diagram's
// priorities table and the edges of its dependencies section.
func loadUseCaseDependencies(dir string) (spec.Dependencies, error) {
	ps, err := loadUseCasePriorities(dir)
	if err != nil {
		return spec.Dependencies{}, err
	}
	deps := dependenciesFromPriorities(ps)
	file := filepath.Join(dir, spec.UseCaseDiagramFile)
	data, err := os.ReadFile(file)
	if err != nil {
		return spec.Dependencies{}, err
	}
	section, ok := markdownSection(string(data), UseCaseDependenciesHeading)
	if !ok || strings.TrimSpace(section) == "" {
		return deps, nil
	}
	parsed, err := spec.ParseDependencies(section)
	if err != nil {
		return spec.Dependencies{}, fmt.Errorf("%s, %q: %w", file, UseCaseDependenciesHeading, err)
	}
	for _, id := range parsed.UseCases {
		if _, ok := deps.Titles[id]; !ok {
			return spec.Dependencies{}, fmt.Errorf("%s, %q: use case %s is not in the %q table", file, UseCaseDependenciesHeading, id, useCasePrioritiesHeading)
		}
	}
	deps.Edges = parsed.Edges
	return deps, nil
}

// markdownSection returns the lines after heading up to the next heading of
// the same or a higher level (a heading inside a fenced block does not end
// it).
func markdownSection(content, heading string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var out []string
	in, fenced := false, false
	for _, line := range lines {
		if !in {
			if strings.EqualFold(strings.TrimSpace(line), heading) {
				in = true
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if !fenced && markdownHeading.MatchString(line) && headingLevel(line) <= headingLevel(heading) {
			break
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), in
}

func headingLevel(line string) int {
	return len(line) - len(strings.TrimLeft(line, "#"))
}

// useCaseDependencies returns the use case dependencies with the covered use
// cases. A use case file whose id the priorities table does not list is an
// error: the diagram must list every use case.
func (a actions) useCaseDependencies() (spec.Dependencies, map[string]bool, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return spec.Dependencies{}, nil, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	ucs, dir, err := a.loadUseCases()
	if err != nil {
		return spec.Dependencies{}, nil, err
	}
	deps, err := loadUseCaseDependencies(dir)
	if err != nil {
		return spec.Dependencies{}, nil, err
	}
	if _, err := deps.Order(nil); err != nil {
		return spec.Dependencies{}, nil, fmt.Errorf("%s: %w", filepath.Join(dir, spec.UseCaseDiagramFile), err)
	}
	for _, uc := range ucs {
		if uc.ID == "" {
			continue
		}
		if _, ok := deps.Titles[uc.ID]; !ok {
			return spec.Dependencies{}, nil, fmt.Errorf("use case %s (%s) is not in the use case diagram %s; add it with a priority", uc.ID, uc.File, filepath.Join(dir, spec.UseCaseDiagramFile))
		}
	}
	covered := map[string]bool{}
	for _, id := range deps.UseCases {
		names, err := a.useCaseTestNames(cfg, []string{id})
		if err != nil {
			return spec.Dependencies{}, nil, fmt.Errorf("use case %s: %w", id, err)
		}
		covered[id] = len(names) > 0
	}
	return deps, covered, nil
}

// CtxKeyUseCaseSpecced is check-use-case-specced's branch signal.
const CtxKeyUseCaseSpecced = "use-case-specced"

// checkUseCaseSpecced runs first in the spec unit (optivem/gh-optivem#340): a
// use case already specced, as a dependency in an earlier use case's merged
// spec PR (next-unspecced-dependency), is not specced again and gets no
// second spec PR; the call goes on to its tests. Specced means its spec file
// is committed, unchanged, on the current branch. On the use case's own spec
// review branch (a resumed spec unit) its spec is this unit's work, so it
// does not count.
//
// State keys: reads use-case-id and ticket-id; writes use-case-specced.
func (a actions) checkUseCaseSpecced(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("check-use-case-specced: %w", err)}
	}
	id := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID))
	if id == "" {
		return fail(fmt.Errorf("%s is not in State; a use case must have been picked first", CtxKeyUseCaseID))
	}
	specced, err := a.useCaseSpecCommitted(ctx.GetString("ticket-id"), id)
	if err != nil {
		return fail(err)
	}
	ctx.Set(CtxKeyUseCaseSpecced, specced)
	if specced {
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s already has a spec (written as a dependency of an earlier use case); not specced again.\n", id)
	}
	return statemachine.Outcome{}
}

// useCaseSpecCommitted reports whether the use case's spec file is committed,
// unchanged, on the current branch, which is not its own spec review branch.
func (a actions) useCaseSpecCommitted(ticket, id string) (bool, error) {
	current, err := a.reviewStep().Repo.CurrentBranch()
	if err != nil {
		return false, err
	}
	if current == prstep.BranchName(ticket, CharacterizeSpecUnitPrefix+id) {
		return false, nil
	}
	file, _, err := a.useCaseFile(id)
	if err != nil || file == "" {
		return false, err
	}
	_, dir, err := a.loadUseCases()
	if err != nil {
		return false, err
	}
	rel := filepath.FromSlash(file)
	tracked, err := a.gitIn(dir, "ls-files", "--", rel)
	if err != nil {
		return false, fmt.Errorf("git ls-files %s: %w", file, err)
	}
	if strings.TrimSpace(string(tracked)) == "" {
		return false, nil // not tracked: written by this call, not yet committed
	}
	out, err := a.gitIn(dir, "status", "--porcelain", "--", rel)
	if err != nil {
		return false, fmt.Errorf("git status of %s: %w", file, err)
	}
	return strings.TrimSpace(string(out)) == "", nil
}
