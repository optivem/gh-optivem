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
// use cases' tests units' PRs; every other unit has none and costs no lookup.
func TestEnableCharacterizeReview_OnlyReviewUnits(t *testing.T) {
	cfg := newResumeConfig(t.TempDir(), nil)
	if cfg.Review != nil {
		t.Fatal("a ticket flow's resume config must have no review probe")
	}
	if !cfg.Units["characterize-and-review-use-case-tests"] {
		t.Error("the tests unit must be resumable")
	}
	inner := &countingReviewProbe{}
	enableCharacterizeReview(cfg, inner)
	r, err := cfg.Review.UnitReview("characterize", "characterize-use-case@USE_CASE_TESTS@UC-002")
	if err != nil || r.Status != statemachine.ReviewOpen {
		t.Errorf("tests unit review = %v, %v; want open from the inner probe", r, err)
	}
	r, err = cfg.Review.UnitReview("characterize", "characterize-test-layers@ACCEPTANCE_TEST_LAYER@UC-001")
	if err != nil || r.Status != statemachine.ReviewNone {
		t.Errorf("layer unit review = %v, %v; want none", r, err)
	}
	if len(inner.lookups) != 1 {
		t.Errorf("inner lookups = %q, want only the tests unit", inner.lookups)
	}
}
