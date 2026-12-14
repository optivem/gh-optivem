package projectconfig

import "fmt"

// Defaults of the code-review: block (optivem/gh-optivem#396).
const (
	// DefaultCodeReviewStories is the number of stories Done since the
	// last-code-review tag at which a review is due.
	DefaultCodeReviewStories = 5
	// DefaultCodeReviewLines is the number of changed lines (added plus
	// deleted) since the tag at which a review is due.
	DefaultCodeReviewLines = 500
	// DefaultCodeReviewDays is the number of days since the tagged commit at
	// which a review is due.
	DefaultCodeReviewDays = 14
)

// CodeReview configures when `gh optivem code-review check` opens a review
// ticket: when any count since the last-code-review tag reaches its threshold.
// Optional: absent (or 0) means the defaults.
type CodeReview struct {
	// Stories is the stories-Done threshold (default DefaultCodeReviewStories).
	Stories int `yaml:"stories,omitempty"`
	// Lines is the changed-lines threshold (default DefaultCodeReviewLines).
	Lines int `yaml:"lines,omitempty"`
	// Days is the days threshold (default DefaultCodeReviewDays).
	Days int `yaml:"days,omitempty"`
}

// StoriesOrDefault returns Stories, or DefaultCodeReviewStories when unset.
func (c CodeReview) StoriesOrDefault() int { return orDefault(c.Stories, DefaultCodeReviewStories) }

// LinesOrDefault returns Lines, or DefaultCodeReviewLines when unset.
func (c CodeReview) LinesOrDefault() int { return orDefault(c.Lines, DefaultCodeReviewLines) }

// DaysOrDefault returns Days, or DefaultCodeReviewDays when unset.
func (c CodeReview) DaysOrDefault() int { return orDefault(c.Days, DefaultCodeReviewDays) }

func orDefault(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// validateCodeReview rejects a negative code-review threshold; 0 (or absent)
// means the default.
func (c *Config) validateCodeReview() error {
	for _, f := range []struct {
		key      string
		val, def int
	}{
		{"stories", c.CodeReview.Stories, DefaultCodeReviewStories},
		{"lines", c.CodeReview.Lines, DefaultCodeReviewLines},
		{"days", c.CodeReview.Days, DefaultCodeReviewDays},
	} {
		if f.val < 0 {
			return fmt.Errorf("config: code-review.%s must be >= 1 (got %d); leave it out for the default %d", f.key, f.val, f.def)
		}
	}
	return nil
}
