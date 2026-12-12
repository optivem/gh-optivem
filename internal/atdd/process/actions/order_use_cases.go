package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Use case dependencies of the characterize flow (plan 20261110-1130). The
// dependency diagram (spec.DependencyDiagramFile in the use cases dir, parsed
// by spec.ParseDependencies) holds the "B needs data A creates" edges; a
// dependency cycle or an edge naming an undeclared use case is a hard error,
// as is a use case file whose id the diagram does not declare. Without a
// dependency diagram the use cases come from the use case diagram's
// priorities table, with no edges.
//
// pick-next-use-case (use_case_pick.go) picks one use case per call from
// them; reorder-use-cases runs after the use case's spec:
//
//   - reads use-case-id;
//   - writes use-case-deferred (bool): true when the spec added a dependency
//     on a use case not covered yet. The use case then ends this call after
//     its spec (its spec PR stays), and the next call picks the dependency
//     first.
//
// A use case is covered when at least one acceptance test on the current
// branch is tagged with one of its UC-NNN.M criteria (its tests PR merged):
// re-derived from the files, so a resumed call decides the same.

const (
	// CtxKeyUseCaseDeferred is the reorder verdict.
	CtxKeyUseCaseDeferred = "use-case-deferred"
)

func (a actions) reorderUseCases(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("reorder-use-cases: %w", err)}
	}
	deps, covered, err := a.useCaseDependencies()
	if err != nil {
		return fail(err)
	}
	if _, err := deps.Order(nil); err != nil {
		return fail(err)
	}
	cur := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID))
	if cur == "" {
		return fail(fmt.Errorf("%s is not in State; a use case must have been picked first", CtxKeyUseCaseID))
	}
	if _, ok := deps.Titles[cur]; !ok {
		return fail(fmt.Errorf("use case %s is not in the dependency diagram %s", cur, spec.DependencyDiagramFile))
	}
	var missing []string
	for id := range deps.Prerequisites()[cur] {
		if !covered[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		ctx.Set(CtxKeyUseCaseDeferred, false)
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: every dependency is covered.\n", cur)
		return statemachine.Outcome{}
	}
	slices.SortFunc(missing, spec.CompareUseCaseIDs)
	ctx.Set(CtxKeyUseCaseDeferred, true)
	fmt.Fprintf(a.deps.Out.Phase, "Use case %s depends on %s, not covered yet; the next call picks them first.\n", cur, strings.Join(missing, ", "))
	return statemachine.Outcome{}
}

// useCaseDependencies parses the dependency diagram in the use cases dir and
// returns it with the covered use cases. A use case file whose id the diagram
// does not declare is an error: the diagram must list every use case.
func (a actions) useCaseDependencies() (spec.Dependencies, map[string]bool, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return spec.Dependencies{}, nil, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	ucs, dir, err := a.loadUseCases()
	if err != nil {
		return spec.Dependencies{}, nil, err
	}
	file := filepath.Join(dir, spec.DependencyDiagramFile)
	data, err := os.ReadFile(file)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return spec.Dependencies{}, nil, err
		}
		data = nil
	}
	var deps spec.Dependencies
	if data == nil {
		// No dependency diagram (optivem/gh-optivem#305: the diagram writer
		// lists the use cases with their priorities only): the use cases of
		// the priorities table, with no edges.
		ps, perr := loadUseCasePriorities(dir)
		if perr != nil {
			return spec.Dependencies{}, nil, fmt.Errorf("dependency diagram %s not found, and %w", file, perr)
		}
		deps = dependenciesFromPriorities(ps)
		file = filepath.Join(dir, spec.UseCaseDiagramFile)
	} else if deps, err = spec.ParseDependencies(string(data)); err != nil {
		return spec.Dependencies{}, nil, fmt.Errorf("%s: %w", file, err)
	}
	for _, uc := range ucs {
		if uc.ID == "" {
			continue
		}
		if _, ok := deps.Titles[uc.ID]; !ok {
			return spec.Dependencies{}, nil, fmt.Errorf("use case %s (%s) is not in the dependency diagram %s; declare it as a node", uc.ID, uc.File, file)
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
