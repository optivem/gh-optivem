package batch

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// reviews is a fake waiting-PR counter: a story run that ends waiting for
// review adds its PR.
type reviews struct{ n atomic.Int32 }

func (r *reviews) count(context.Context) (int, error) { return int(r.n.Load()), nil }

func TestRun_StoriesOnDifferentUseCasesRunInParallel(t *testing.T) {
	stories := []Story{{ID: "1", UseCase: "UC-001"}, {ID: "2", UseCase: "UC-002"}}
	var started sync.WaitGroup
	started.Add(2)
	both := make(chan struct{})
	go func() { started.Wait(); close(both) }()
	var out bytes.Buffer
	rv := &reviews{}
	results := Run(context.Background(), Options{
		Stories: stories,
		Limit:   3,
		Waiting: rv.count,
		RunStory: func(_ context.Context, s Story) (string, error) {
			started.Done()
			select {
			case <-both: // the other story started while this one runs
			case <-time.After(5 * time.Second):
				return "", errors.New("the other story never started: the stories ran one after the other")
			}
			rv.n.Add(1)
			return "waiting-for-review", nil
		},
		Out: &out,
	})
	for _, r := range results {
		if !r.Started || r.Failed() || r.Outcome != "waiting-for-review" {
			t.Errorf("%s: %+v", r.Story.Ref(), r)
		}
	}
	if !strings.Contains(out.String(), "In parallel: UC-001, UC-002 (different use cases).") {
		t.Errorf("run output does not say why the stories run in parallel:\n%s", out.String())
	}
}

func TestRun_StoriesOnTheSameUseCaseRunOneAfterTheOther(t *testing.T) {
	stories := []Story{{ID: "1", UseCase: "UC-001"}, {ID: "2", UseCase: "UC-001"}}
	var running, maxRunning atomic.Int32
	var mu sync.Mutex
	var order []string
	var out bytes.Buffer
	results := Run(context.Background(), Options{
		Stories: stories,
		Limit:   3,
		Waiting: func(context.Context) (int, error) { return 0, nil },
		RunStory: func(_ context.Context, s Story) (string, error) {
			if n := running.Add(1); n > maxRunning.Load() {
				maxRunning.Store(n)
			}
			mu.Lock()
			order = append(order, s.ID)
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			running.Add(-1)
			return "done", nil
		},
		Out: &out,
	})
	if maxRunning.Load() != 1 {
		t.Errorf("stories on one use case ran %d at once, want 1", maxRunning.Load())
	}
	if strings.Join(order, ",") != "1,2" {
		t.Errorf("order = %v, want queue order 1,2", order)
	}
	for _, r := range results {
		if !r.Started {
			t.Errorf("%s did not start: %s", r.Story.Ref(), r.Reason)
		}
	}
	if !strings.Contains(out.String(), "#1, #2 one after the other: they change the same use case UC-001.") {
		t.Errorf("run output does not say why the stories are serialized:\n%s", out.String())
	}
}

func TestRun_NoStoryStartsAtTheReviewLimit(t *testing.T) {
	rv := &reviews{}
	rv.n.Store(3)
	var out bytes.Buffer
	results := Run(context.Background(), Options{
		Stories:  []Story{{ID: "1", UseCase: "UC-001"}, {ID: "2"}},
		Limit:    3,
		LimitWhy: "3 per reviewer x 1 reviewer",
		Waiting:  rv.count,
		RunStory: func(context.Context, Story) (string, error) {
			t.Error("a story started at the review limit")
			return "", nil
		},
		Out: &out,
	})
	for _, r := range results {
		if r.Started || r.Failed() || !strings.Contains(r.Reason, "at or above the limit of 3 (3 per reviewer x 1 reviewer)") {
			t.Errorf("%s: %+v", r.Story.Ref(), r)
		}
	}
	if !strings.Contains(out.String(), "Not starting #1: 3 PR(s) wait for review") {
		t.Errorf("run output does not say why no story started:\n%s", out.String())
	}
}

func TestRun_RunningStoriesCountTowardsTheReviewLimit(t *testing.T) {
	rv := &reviews{}
	rv.n.Store(1)
	var started atomic.Int32
	results := Run(context.Background(), Options{
		// Three use cases, so three lanes ask at once; limit 3 with one
		// PR waiting admits two.
		Stories: []Story{{ID: "1", UseCase: "UC-001"}, {ID: "2", UseCase: "UC-002"}, {ID: "3", UseCase: "UC-003"}},
		Limit:   3,
		Waiting: rv.count,
		RunStory: func(context.Context, Story) (string, error) {
			started.Add(1)
			time.Sleep(20 * time.Millisecond)
			rv.n.Add(1)
			return "waiting-for-review", nil
		},
	})
	if started.Load() != 2 {
		t.Fatalf("%d stories started, want 2 (1 PR waiting, limit 3)", started.Load())
	}
	var notStarted int
	for _, r := range results {
		if !r.Started {
			notStarted++
		}
	}
	if notStarted != 1 {
		t.Errorf("%d stories did not start, want 1: %+v", notStarted, results)
	}
}

func TestRun_AFailedStoryDoesNotStopTheOthers(t *testing.T) {
	results := Run(context.Background(), Options{
		Stories: []Story{{ID: "1", UseCase: "UC-001"}, {ID: "2", UseCase: "UC-001"}, {ID: "3", UseCase: "UC-002"}},
		Limit:   3,
		Waiting: func(context.Context) (int, error) { return 0, nil },
		RunStory: func(_ context.Context, s Story) (string, error) {
			if s.ID == "1" {
				return "", errors.New("boom")
			}
			if s.ID == "3" {
				panic("crash")
			}
			return "done", nil
		},
	})
	if !results[0].Failed() || !results[2].Failed() {
		t.Errorf("failures not recorded: %+v", results)
	}
	if !results[1].Started || results[1].Outcome != "done" {
		t.Errorf("#2 should run after #1 failed: %+v", results[1])
	}
}

func TestPlan_GroupsByUseCaseInQueueOrder(t *testing.T) {
	lanes := Plan([]Story{{ID: "1", UseCase: "UC-002"}, {ID: "2"}, {ID: "3", UseCase: "UC-002"}, {ID: "4"}})
	var got []string
	for _, l := range lanes {
		var ids []string
		for _, s := range l.Stories {
			ids = append(ids, s.ID)
		}
		got = append(got, l.Key+"="+strings.Join(ids, "+"))
	}
	if want := "UC-002=1+3,#2=2,#4=4"; strings.Join(got, ",") != want {
		t.Errorf("lanes = %v, want %s", got, want)
	}
}

// A story the runner defers is recorded as not started with its reason, never
// as failed, and the other stories go on.
func TestRun_DeferredStoryIsNotStartedNotFailed(t *testing.T) {
	var out bytes.Buffer
	results := Run(context.Background(), Options{
		Stories: []Story{{ID: "1", UseCase: "UC-1"}, {ID: "2", UseCase: "UC-1"}, {ID: "3"}},
		Limit:   10,
		Waiting: func(context.Context) (int, error) { return 0, nil },
		RunStory: func(_ context.Context, s Story) (string, error) {
			if s.ID == "2" {
				return "", Deferred("waits for the PR of #1 to merge")
			}
			return "done", nil
		},
		Out: &out,
	})
	if r := results[1]; r.Started || r.Failed() || r.Reason != "waits for the PR of #1 to merge" {
		t.Errorf("deferred story = %+v", r)
	}
	if !results[0].Started || !results[2].Started {
		t.Errorf("the other stories must run: %+v", results)
	}
}

// A deferred story logs only "Not starting"; a started one logs "Starting" once.
func TestRun_DeferredStoryLogsOnlyNotStarting(t *testing.T) {
	var out bytes.Buffer
	Run(context.Background(), Options{
		Stories: []Story{{ID: "1", UseCase: "UC-1"}, {ID: "2"}},
		Limit:   10,
		Waiting: func(context.Context) (int, error) { return 0, nil },
		RunStory: func(ctx context.Context, s Story) (string, error) {
			if s.ID == "1" {
				return "", Deferred("waits for the PR of #0 to merge")
			}
			Announce(ctx)
			return "done", nil
		},
		Out: &out,
	})
	log := out.String()
	if strings.Contains(log, "Starting #1") || !strings.Contains(log, "Not starting #1: waits for the PR of #0 to merge") {
		t.Errorf("deferred story log:\n%s", log)
	}
	if strings.Count(log, "Starting #2") != 1 {
		t.Errorf("started story log:\n%s", log)
	}
}

// An error that comes after the batch context was cancelled (Ctrl-C while the
// story is still in its pre-child steps) records the story as interrupted,
// not failed (optivem/gh-optivem#485).
func TestRun_ErrorAfterCancelIsInterruptedNotFailed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	results := Run(ctx, Options{
		Stories: []Story{{ID: "1"}},
		Limit:   10,
		Waiting: func(context.Context) (int, error) { return 0, nil },
		RunStory: func(ctx context.Context, _ Story) (string, error) {
			cancel()
			return "", errors.New("git fetch: " + ctx.Err().Error())
		},
		Out: &out,
	})
	if r := results[0]; r.Failed() || r.Outcome != OutcomeInterrupted {
		t.Errorf("result = %+v, want interrupted and not failed", r)
	}
}
