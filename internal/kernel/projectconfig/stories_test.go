package projectconfig

import (
	"strings"
	"testing"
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
	for _, s := range []Stories{{ReviewLimit: -1}, {Reviewers: -1}} {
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
