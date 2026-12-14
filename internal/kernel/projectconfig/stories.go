package projectconfig

import "fmt"

// Defaults of the stories: block (optivem/gh-optivem#320).
const (
	// DefaultReviewLimit is the number of PRs that may wait for one
	// reviewer before `implement` starts no new story.
	DefaultReviewLimit = 3
	// DefaultReviewers is the number of people reviewing story PRs.
	DefaultReviewers = 1
)

// Stories configures how one `implement` run with no issue advances the
// ready stories. Stories on different use cases run in parallel, stories on
// the same use case one after the other; no new story starts while the PRs
// waiting for review are at or above ReviewWaitLimit.
type Stories struct {
	// ReviewLimit is the number of PRs waiting for review per reviewer
	// (default DefaultReviewLimit).
	ReviewLimit int `yaml:"review-limit,omitempty"`
	// Reviewers is the number of people reviewing story PRs (default
	// DefaultReviewers).
	Reviewers int `yaml:"reviewers,omitempty"`
}

// ReviewLimitOrDefault returns ReviewLimit, or DefaultReviewLimit when unset.
func (s Stories) ReviewLimitOrDefault() int {
	if s.ReviewLimit == 0 {
		return DefaultReviewLimit
	}
	return s.ReviewLimit
}

// ReviewersOrDefault returns Reviewers, or DefaultReviewers when unset.
func (s Stories) ReviewersOrDefault() int {
	if s.Reviewers == 0 {
		return DefaultReviewers
	}
	return s.Reviewers
}

// ReviewWaitLimit is the number of PRs waiting for review at which no new
// story starts: the limit per reviewer times the reviewers.
func (s Stories) ReviewWaitLimit() int {
	return s.ReviewLimitOrDefault() * s.ReviewersOrDefault()
}

// validateStories rejects a negative stories.review-limit or
// stories.reviewers; 0 (or absent) means the default.
func (c *Config) validateStories() error {
	if c.Stories.ReviewLimit < 0 {
		return fmt.Errorf("config: stories.review-limit must be >= 1 (got %d); leave it out for the default %d", c.Stories.ReviewLimit, DefaultReviewLimit)
	}
	if c.Stories.Reviewers < 0 {
		return fmt.Errorf("config: stories.reviewers must be >= 1 (got %d); leave it out for the default %d", c.Stories.Reviewers, DefaultReviewers)
	}
	return nil
}
