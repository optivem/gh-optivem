package clauderun

import (
	"strings"
	"testing"
)

// optivem/gh-optivem#369: the story's test writer gets the weak-assertion
// finding only when it is re-dispatched as fix-story-weak-assertions.
func TestRenderTestCheckSection(t *testing.T) {
	if got := renderTestCheckSection("write-story-tests", "SuccessOnlyTest: only asserts success"); got != "" {
		t.Errorf("first dispatch renders %q, want nothing", got)
	}
	got := renderTestCheckSection("fix-story-weak-assertions", "SuccessOnlyTest: only asserts success")
	if !strings.Contains(got, "### Weak assertions to fix") || !strings.Contains(got, "SuccessOnlyTest: only asserts success") {
		t.Errorf("fix dispatch renders %q, want the heading and the finding", got)
	}
}
