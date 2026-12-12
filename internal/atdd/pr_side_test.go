package atdd

import (
	"slices"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// prSideFixture is a monorepo config: the paths the check reads come from
// it, so a moved system-test folder moves the check with it.
func prSideFixture() *projectconfig.Config {
	return &projectconfig.Config{
		SystemTest: projectconfig.TierSpec{
			Path: "qa/system-test",
			Paths: map[string]string{
				"at-test":                     "qa/system-test/tests/acceptance",
				"dsl-port":                    "qa/system-test/dsl/port",
				projectconfig.UseCasesPathKey: "docs/uc",
			},
		},
	}
}

// The fixture PRs (optivem/gh-optivem#292): a crossing tests PR and a
// crossing code PR are red, naming the files; clean ones are green.
func TestPRSideViolations_Fixture(t *testing.T) {
	cfg := prSideFixture()
	for _, c := range []struct {
		name, label string
		changed     []string
		want        []string
	}{
		{"clean tests PR", PRSideTests, []string{"qa/system-test/tests/acceptance/GiftWrapTest.java", "qa/system-test/dsl/port/Given.java", "qa/system-test/pending-tests.txt", "docs/uc/UC-001.md"}, nil},
		{"tests PR changes system code", PRSideTests, []string{"qa/system-test/tests/acceptance/GiftWrapTest.java", "system/src/Order.java"}, []string{"system/src/Order.java"}},
		{"clean code PR", PRSideCode, []string{"system/src/Order.java", "qa/system-test/pending-tests.txt", "docs/uc/UC-001.md"}, nil},
		{"code PR changes a test", PRSideCode, []string{"system/src/Order.java", "qa/system-test/tests/acceptance/GiftWrapTest.java"}, []string{"qa/system-test/tests/acceptance/GiftWrapTest.java"}},
		{"unlabelled PR is not checked", "", []string{"system/src/Order.java", "qa/system-test/tests/acceptance/GiftWrapTest.java"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := PRSideViolations(cfg, c.label, c.changed)
			if err != nil {
				t.Fatalf("PRSideViolations: %v", err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("violations = %q, want %q", got, c.want)
			}
		})
	}
}

// The test side follows the config: the use cases and guidelines folders are
// not test side, and a config naming no test side is an error, not a pass.
func TestTestSidePaths_FromConfig(t *testing.T) {
	cfg := prSideFixture()
	cfg.SystemTest.Paths[projectconfig.GuidelinesPathKey] = "docs/guidelines"
	got := TestSidePaths(cfg)
	want := []string{"qa/system-test", "qa/system-test/dsl/port", "qa/system-test/tests/acceptance"}
	if !slices.Equal(got, want) {
		t.Errorf("TestSidePaths = %q, want %q", got, want)
	}
	if _, err := PRSideViolations(&projectconfig.Config{}, PRSideTests, []string{"a.txt"}); err == nil {
		t.Error("a config with no test side must be an error")
	}
}
