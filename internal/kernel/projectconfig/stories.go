package projectconfig

import (
	"fmt"
	"time"
)

// Defaults of the stories: block (optivem/gh-optivem#320).
const (
	// DefaultReviewLimit is the number of stories whose tests may wait for
	// one reviewer (Tests In Review) before `implement` starts no new story.
	DefaultReviewLimit = 3
	// DefaultReviewers is the number of people reviewing story tests.
	DefaultReviewers = 1
	// DefaultCommitStageWorkflow is the workflow a story's code push waits
	// for (optivem/gh-optivem#393): the scaffolded commit-stage.yml, named
	// commit-stage (backend-commit-stage, frontend-commit-stage in a
	// multitier repo).
	DefaultCommitStageWorkflow = "commit-stage"
	// DefaultCommitStageTimeout is how long a story's code push waits for
	// a commit stage run to start on its commit.
	DefaultCommitStageTimeout = 10 * time.Minute
	// DefaultPickUpStaleAfter is how old a sent-back story's "Picked up by"
	// comment, with no push after it, gets before it counts as released
	// (optivem/gh-optivem#398): the run that posted it crashed or stopped.
	DefaultPickUpStaleAfter = 2 * time.Hour
)

// Stories configures how one `implement` run with no issue advances the
// ready stories. Stories on different use cases run in parallel, stories on
// the same use case one after the other; no new story starts while the
// stories whose tests wait for review are at or above ReviewWaitLimit.
type Stories struct {
	// ReviewLimit is the number of stories whose tests wait for review per
	// reviewer (default DefaultReviewLimit).
	ReviewLimit int `yaml:"review-limit,omitempty"`
	// Reviewers is the number of people reviewing story tests (default
	// DefaultReviewers).
	Reviewers int `yaml:"reviewers,omitempty"`
	// CommitStageWorkflow names the commit stage workflow a story's code
	// push waits for (optivem/gh-optivem#393): a run matches when its
	// workflow name is this or ends with "-" and this (default
	// DefaultCommitStageWorkflow).
	CommitStageWorkflow string `yaml:"commit-stage-workflow,omitempty"`
	// CommitStageTimeout is how long the push waits for a commit stage run
	// to start on its commit, as a Go duration ("10m"; default
	// DefaultCommitStageTimeout). No run by then fails the story's run.
	CommitStageTimeout string `yaml:"commit-stage-timeout,omitempty"`
	// PickUpStaleAfter is how old a sent-back story's "Picked up by"
	// comment, with no push after it, gets before the next run takes the
	// story anyway (optivem/gh-optivem#398), as a Go duration ("2h"; default
	// DefaultPickUpStaleAfter). Runs leave no other liveness trace on the
	// ticket, so set it above the longest test-side run.
	PickUpStaleAfter string `yaml:"pick-up-stale-after,omitempty"`
}

// PickUpStaleAfterOrDefault returns PickUpStaleAfter, or
// DefaultPickUpStaleAfter when unset. An unparsable value is an error
// (validateStories rejects it at load).
func (s Stories) PickUpStaleAfterOrDefault() (time.Duration, error) {
	if s.PickUpStaleAfter == "" {
		return DefaultPickUpStaleAfter, nil
	}
	d, err := time.ParseDuration(s.PickUpStaleAfter)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("config: stories.pick-up-stale-after must be a positive duration such as 2h (got %q); leave it out for the default %s", s.PickUpStaleAfter, DefaultPickUpStaleAfter)
	}
	return d, nil
}

// CommitStageWorkflowOrDefault returns CommitStageWorkflow, or
// DefaultCommitStageWorkflow when unset.
func (s Stories) CommitStageWorkflowOrDefault() string {
	if s.CommitStageWorkflow == "" {
		return DefaultCommitStageWorkflow
	}
	return s.CommitStageWorkflow
}

// CommitStageTimeoutOrDefault returns CommitStageTimeout, or
// DefaultCommitStageTimeout when unset. An unparsable value is an error
// (validateStories rejects it at load).
func (s Stories) CommitStageTimeoutOrDefault() (time.Duration, error) {
	if s.CommitStageTimeout == "" {
		return DefaultCommitStageTimeout, nil
	}
	d, err := time.ParseDuration(s.CommitStageTimeout)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("config: stories.commit-stage-timeout must be a positive duration such as 10m (got %q); leave it out for the default %s", s.CommitStageTimeout, DefaultCommitStageTimeout)
	}
	return d, nil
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
	if _, err := c.Stories.CommitStageTimeoutOrDefault(); err != nil {
		return err
	}
	if _, err := c.Stories.PickUpStaleAfterOrDefault(); err != nil {
		return err
	}
	return nil
}
