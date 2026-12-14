package atdd

import (
	"slices"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// sideFixture is a monorepo config: the paths the check reads come from
// it, so a moved system-test folder moves the check with it.
func sideFixture() *projectconfig.Config {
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

// The test side follows the config: the use cases and guidelines folders are
// not test side, and a config naming no test side is an error, not a pass.
func TestTestSidePaths_FromConfig(t *testing.T) {
	cfg := sideFixture()
	cfg.SystemTest.Paths[projectconfig.GuidelinesPathKey] = "docs/guidelines"
	got := TestSidePaths(cfg)
	want := []string{"qa/system-test", "qa/system-test/dsl/port", "qa/system-test/tests/acceptance"}
	if !slices.Equal(got, want) {
		t.Errorf("TestSidePaths = %q, want %q", got, want)
	}
	if _, err := CheckPushSide(&projectconfig.Config{}, nil, "a", "b"); err == nil {
		t.Error("a config with no test side must be an error")
	}
	if _, err := StoryCodeTestSideViolations(&projectconfig.Config{}, nil, "a", "b", "7"); err == nil {
		t.Error("a config with no test side must be an error")
	}
}

// A commit message names a story as a bare #N, not owner/repo#N.
func TestIssueMention(t *testing.T) {
	var got []string
	for _, m := range issueMention.FindAllStringSubmatch("Gift wrap (#7)\n\nsee optivem/shop#504 and #8, x#9\n#10", -1) {
		got = append(got, m[1])
	}
	if want := []string{"7", "8", "10"}; !slices.Equal(got, want) {
		t.Errorf("mentions = %q, want %q", got, want)
	}
}
