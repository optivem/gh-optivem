package docsite

import (
	"fmt"
	"slices"

	"github.com/optivem/gh-optivem/internal/spec"
)

// Coverage is how the latest test results cover a criterion or a use case.
type Coverage string

const (
	// CoveragePassing: every test result that carries the criterion ID passed.
	CoveragePassing Coverage = "passing"
	// CoverageFailing: at least one of those results failed.
	CoverageFailing Coverage = "failing"
	// CoverageNone: no test result carries the ID, or the only ones were skipped.
	CoverageNone Coverage = "none"
)

// coverageLabel is the pill text of each coverage.
var coverageLabel = map[Coverage]string{
	CoveragePassing: "passing",
	CoverageFailing: "failing",
	CoverageNone:    "no test result",
}

var coveragePillClass = map[Coverage]string{
	CoveragePassing: "p-ok",
	CoverageFailing: "p-bad",
	CoverageNone:    "p-none",
}

func coveragePill(c Coverage) string {
	return fmt.Sprintf(`<span class="pill %s cov">%s</span>`, coveragePillClass[c], coverageLabel[c])
}

// criterionCoverage derives a criterion's coverage from the results of the
// tests that carry its ID: failing if any failed, passing if there are some
// and all passed, otherwise none (no result, or only skipped ones).
func criterionCoverage(id string, results []spec.Test) Coverage {
	seen, allPassed := false, true
	for _, t := range results {
		if !slices.Contains(t.IDs, id) {
			continue
		}
		seen = true
		switch t.Status() {
		case spec.StatusFailed:
			return CoverageFailing
		case spec.StatusSkipped:
			allPassed = false
		}
	}
	if seen && allPassed {
		return CoveragePassing
	}
	return CoverageNone
}

// useCaseCoverage is failing if any criterion fails, passing if it has
// criteria and all pass, otherwise none; passing counts the passing criteria.
func useCaseCoverage(cs []siteCriterion) (cov Coverage, passing int) {
	failing := false
	for _, c := range cs {
		switch c.Coverage {
		case CoveragePassing:
			passing++
		case CoverageFailing:
			failing = true
		}
	}
	switch {
	case failing:
		return CoverageFailing, passing
	case len(cs) > 0 && passing == len(cs):
		return CoveragePassing, passing
	}
	return CoverageNone, passing
}
