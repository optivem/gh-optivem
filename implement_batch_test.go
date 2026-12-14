package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/batch"
)

func TestStoryWorktree_IsASiblingOfTheCheckout(t *testing.T) {
	root := filepath.Join("ws", "shop")
	if got, want := storyWorktree(root, "12"), filepath.Join("ws", "shop-story-12"); got != want {
		t.Errorf("storyWorktree = %q, want %q", got, want)
	}
}

func TestChildConfigPath(t *testing.T) {
	root := filepath.Join("ws", "shop")
	wt := filepath.Join("ws", "shop-story-12")
	if got, want := childConfigPath(root, filepath.Join(root, "gh-optivem.yaml"), wt), filepath.Join(wt, "gh-optivem.yaml"); got != want {
		t.Errorf("config in the checkout: %q, want %q", got, want)
	}
	outside := filepath.Join("ws", "configs", "gh-optivem.yaml")
	if got := childConfigPath(root, outside, wt); got != outside {
		t.Errorf("config outside the checkout: %q, want %q", got, outside)
	}
}

func TestChildOutcome(t *testing.T) {
	out := []byte("Using gh-optivem config: x\n{\"result\":\"waiting-for-review\",\"issue\":12,\"commits\":[],\"steps\":[]}\n")
	if got, err := childOutcome(out, errors.New("exit status 2"), "log"); err != nil || got != "waiting-for-review" {
		t.Errorf("childOutcome = %q, %v", got, err)
	}
	failed := []byte(`{"result":"failed","failed_step":"RUN_TESTS","error":"red"}` + "\n")
	if _, err := childOutcome(failed, errors.New("exit status 1"), "story.log"); err == nil || !strings.Contains(err.Error(), "RUN_TESTS: red; log: story.log") {
		t.Errorf("failed child: err = %v", err)
	}
	if _, err := childOutcome([]byte("panic\n"), errors.New("exit status 1"), "story.log"); err == nil {
		t.Error("a child with no result must be a failure")
	}
}

func TestSummarizeBatch_WorstOutcomeWins(t *testing.T) {
	res := summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: "waiting-for-review"},
		{Story: batch.Story{ID: "2"}, Reason: "limit"},
	}, 3)
	if res.Result != "needs-approval" || res.Stories[1].Result != resultNotStarted {
		t.Errorf("summary = %+v", res)
	}
	res = summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: "waiting-for-review"},
		{Story: batch.Story{ID: "2"}, Started: true, Outcome: batch.OutcomeFailed, Err: errors.New("x")},
	}, 3)
	if res.Result != "failed" {
		t.Errorf("a failed story must fail the run: %+v", res)
	}
}

func TestSummarizeBatch_ReviewLimitIsNeedsApproval(t *testing.T) {
	res := summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Reason: "3 PR(s) wait for review, at or above the limit of 3"},
		{Story: batch.Story{ID: "2"}, Reason: "3 PR(s) wait for review, at or above the limit of 3"},
	}, 3)
	if res.Result != "needs-approval" {
		t.Errorf("every story kept back by the review limit: result %q, want needs-approval", res.Result)
	}
	res = summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: "done"},
		{Story: batch.Story{ID: "2"}, Reason: "limit"},
	}, 3)
	if res.Result != "needs-approval" {
		t.Errorf("one done, one kept back by the review limit: result %q, want needs-approval", res.Result)
	}
}
