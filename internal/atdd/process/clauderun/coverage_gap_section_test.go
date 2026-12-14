package clauderun

import (
	"strings"
	"testing"
)

// optivem/gh-optivem#383: the use case diagram writer gets characterize's gap
// brief as its own section; with none (a first diagram of a blank slate) the
// prompt is unchanged.
func TestRenderCoverageGapSection(t *testing.T) {
	if got := renderCoverageGapSection("  "); got != "" {
		t.Errorf("no gap renders %q, want nothing", got)
	}
	got := renderCoverageGapSection("This is a rerun: read only ...")
	if !strings.HasPrefix(got, "### Already covered\n\n") || !strings.Contains(got, "This is a rerun") {
		t.Errorf("gap renders %q", got)
	}
}
