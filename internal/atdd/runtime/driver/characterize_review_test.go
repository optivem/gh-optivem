package driver

import (
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// countingReviewProbe reports every unit's PR as open and counts lookups.
type countingReviewProbe struct{ lookups []string }

func (p *countingReviewProbe) UnitReview(_, unit string) (statemachine.Review, error) {
	p.lookups = append(p.lookups, unit)
	return statemachine.Review{Status: statemachine.ReviewOpen}, nil
}

func (p *countingReviewProbe) Merged(string, statemachine.Review) error         { return nil }
func (p *countingReviewProbe) ClosedUnmerged(string, statemachine.Review) error { return nil }

// characterize's review probe (optivem/gh-optivem#305, #296) looks up only the
// use case diagram, spec and tests units' PRs; every other unit has none and costs no lookup.
func TestEnableCharacterizeReview_OnlyReviewUnits(t *testing.T) {
	cfg := newResumeConfig(t.TempDir(), nil)
	if cfg.Review != nil {
		t.Fatal("a ticket flow's resume config must have no review probe")
	}
	if !cfg.Units["write-and-review-legacy-use-case-diagram"] {
		t.Error("the use case diagram unit must be resumable")
	}
	inner := &countingReviewProbe{}
	enableCharacterizeReview(cfg, inner)
	r, err := cfg.Review.UnitReview("characterize", "characterize@USE_CASE_DIAGRAM")
	if err != nil || r.Status != statemachine.ReviewOpen {
		t.Errorf("diagram unit review = %v, %v; want open from the inner probe", r, err)
	}
	r, err = cfg.Review.UnitReview("characterize", "characterize-test-layers@ACCEPTANCE_TEST_LAYER@UC-001")
	if err != nil || r.Status != statemachine.ReviewNone {
		t.Errorf("layer unit review = %v, %v; want none", r, err)
	}
	// Each use case's spec and tests PR (optivem/gh-optivem#296).
	for _, u := range []string{"write-and-review-legacy-use-case-spec", "characterize-and-review-use-case-tests"} {
		if !cfg.Units[u] {
			t.Errorf("%s must be resumable", u)
		}
	}
	for _, unit := range []string{"characterize-use-case@USE_CASE_SPEC@UC-001", "characterize-use-case@USE_CASE_TESTS@UC-002"} {
		if r, err := cfg.Review.UnitReview("characterize", unit); err != nil || r.Status != statemachine.ReviewOpen {
			t.Errorf("%s review = %v, %v; want open from the inner probe", unit, r, err)
		}
	}
	if len(inner.lookups) != 3 {
		t.Errorf("inner lookups = %q, want only the diagram, spec and tests units", inner.lookups)
	}
}
