package actions

import (
	"strings"
	"testing"
)

// The guard behind the check: criteria the ticket's section would cut are an
// error, never a shorter draft.
func TestTagCriteria_LosesNothing(t *testing.T) {
	const criteria = "Rule: a\n  Scenario: b\n    Given c\n"
	if got, err := tagCriteria(criteria, "UC-012"); err != nil || got != "Rule: a\n  @UC-012\n  Scenario: b\n    Given c" {
		t.Errorf("tagged %q, %v", got, err)
	}
	if got, err := tagCriteria(criteria+"# note\n  Scenario: d\n    Given e\n", "UC-012"); err == nil || !strings.Contains(err.Error(), "3 rules and scenarios") {
		t.Errorf("tagged %q, %v; want an error", got, err)
	}
}
