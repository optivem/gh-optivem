package projectconfig

import (
	"strings"
	"testing"
	"time"
)

func TestStories_ReviewWaitLimitDefaultsToThreePerReviewer(t *testing.T) {
	if got := (Stories{}).ReviewWaitLimit(); got != 3 {
		t.Errorf("default ReviewWaitLimit = %d, want 3", got)
	}
	if got := (Stories{Reviewers: 2}).ReviewWaitLimit(); got != 6 {
		t.Errorf("two reviewers: ReviewWaitLimit = %d, want 6", got)
	}
	if got := (Stories{ReviewLimit: 1, Reviewers: 2}).ReviewWaitLimit(); got != 2 {
		t.Errorf("limit 1, two reviewers: ReviewWaitLimit = %d, want 2", got)
	}
}

func TestStories_ValidateRejectsNegatives(t *testing.T) {
	for _, s := range []Stories{{ReviewLimit: -1}, {Reviewers: -1}, {CommitStageTimeout: "soon"}, {CommitStageTimeout: "-1m"}, {PickUpStaleAfter: "later"}, {PickUpStaleAfter: "0s"}} {
		c := &Config{Stories: s}
		err := c.validateStories()
		if err == nil || !strings.Contains(err.Error(), "stories.") {
			t.Errorf("%+v: err = %v, want a stories.* error", s, err)
		}
	}
	if err := (&Config{}).validateStories(); err != nil {
		t.Errorf("absent stories: block: %v", err)
	}
}

// The commit stage a story's code push waits for (optivem/gh-optivem#393):
// the scaffolded commit-stage workflow and 10 minutes, unless configured.
func TestStories_CommitStageDefaults(t *testing.T) {
	if got := (Stories{}).CommitStageWorkflowOrDefault(); got != "commit-stage" {
		t.Errorf("default workflow = %q, want commit-stage", got)
	}
	if d, err := (Stories{}).CommitStageTimeoutOrDefault(); err != nil || d != 10*time.Minute {
		t.Errorf("default timeout = %v (%v), want 10m", d, err)
	}
	if d, err := (Stories{CommitStageTimeout: "90s"}).CommitStageTimeoutOrDefault(); err != nil || d != 90*time.Second {
		t.Errorf("timeout 90s = %v (%v)", d, err)
	}
}

// A sent-back story's pick-up counts as released after 2 hours with no push
// (optivem/gh-optivem#398), unless configured.
func TestStories_PickUpStaleAfterDefault(t *testing.T) {
	if d, err := (Stories{}).PickUpStaleAfterOrDefault(); err != nil || d != 2*time.Hour {
		t.Errorf("default = %v (%v), want 2h", d, err)
	}
	if d, err := (Stories{PickUpStaleAfter: "30m"}).PickUpStaleAfterOrDefault(); err != nil || d != 30*time.Minute {
		t.Errorf("30m = %v (%v)", d, err)
	}
}
