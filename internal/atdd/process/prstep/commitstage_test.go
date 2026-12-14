package prstep

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The commit stage of a pushed commit (optivem/gh-optivem#393): only the
// commit stage workflow's runs on that SHA count; green, red, no run within
// the time limit and an unreadable run list are told apart.
func TestGhHost_CommitStageCI(t *testing.T) {
	list := "run list --commit abc --json databaseId,workflowName,status,conclusion --limit 100"
	t.Run("watches the running commit stage, then green; other workflows are not read", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			list: {`[{"databaseId":5,"workflowName":"commit-stage","status":"in_progress"},{"databaseId":9,"workflowName":"acceptance-stage","status":"completed","conclusion":"failure"}]`,
				`[{"databaseId":5,"workflowName":"commit-stage","status":"completed","conclusion":"success"},{"databaseId":9,"workflowName":"acceptance-stage","status":"completed","conclusion":"failure"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.CommitStageCI("abc", "commit-stage", time.Minute)
		if err != nil || !res.Green || res.Runs != 1 || res.Commit != "abc" {
			t.Fatalf("CommitStageCI = %+v, %v, want green over the one commit stage run", res, err)
		}
		if !slices.Contains(gh.calls, "run watch 5 --interval 30") {
			t.Errorf("calls = %q, want the running run watched", gh.calls)
		}
	})
	t.Run("a failed commit stage is red", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			list: {`[{"databaseId":5,"workflowName":"backend-commit-stage","status":"completed","conclusion":"failure"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.CommitStageCI("abc", "commit-stage", time.Minute)
		if err != nil || res.Green || !slices.Equal(res.Failed, []string{"backend-commit-stage (failure)"}) || len(res.FailedRuns()) != 1 {
			t.Fatalf("CommitStageCI = %+v, %v, want red naming the failed run", res, err)
		}
	})
	t.Run("no commit stage run within the time limit: an error naming the workflow and the commit", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			list: {`[{"databaseId":9,"workflowName":"acceptance-stage","status":"completed","conclusion":"success"}]`},
		}}
		waits := 0
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) { waits++ }}.CommitStageCI("abc", "commit-stage", time.Minute)
		if err == nil || res.Green || !strings.Contains(err.Error(), "commit-stage workflow on commit abc") || !strings.Contains(err.Error(), "1m0s") {
			t.Fatalf("CommitStageCI = %+v, %v, want an error naming the workflow, the commit and the limit", res, err)
		}
		if want := int(time.Minute/ciPoll) - 1; waits != want {
			t.Errorf("waits = %d, want %d (polls within the limit)", waits, want)
		}
	})
	t.Run("every commit stage run skipped: an error, never green", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			list: {`[{"databaseId":5,"workflowName":"commit-stage","status":"completed","conclusion":"skipped"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.CommitStageCI("abc", "commit-stage", time.Minute)
		if err == nil || res.Green || !strings.Contains(err.Error(), "ran its tests") {
			t.Fatalf("CommitStageCI = %+v, %v, want an error: a skipped run tested nothing", res, err)
		}
	})
	t.Run("a skipped run beside a passed one: green", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			list: {`[{"databaseId":5,"workflowName":"backend-commit-stage","status":"completed","conclusion":"success"},{"databaseId":6,"workflowName":"frontend-commit-stage","status":"completed","conclusion":"skipped"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.CommitStageCI("abc", "commit-stage", time.Minute)
		if err != nil || !res.Green {
			t.Fatalf("CommitStageCI = %+v, %v, want green", res, err)
		}
	})
	t.Run("the runs cannot be read: an error, never a guess", func(t *testing.T) {
		gh := errRunner{err: errors.New("HTTP 502")}
		_, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.CommitStageCI("abc", "commit-stage", time.Minute)
		if err == nil || !strings.Contains(err.Error(), "cannot read the runs of the commit-stage workflow on commit abc") {
			t.Fatalf("err = %v, want the unreadable runs named", err)
		}
	})
}

func TestIsCommitStageWorkflow(t *testing.T) {
	for name, want := range map[string]bool{
		"commit-stage": true, "backend-commit-stage": true, "monolith-java-commit-stage": true,
		"commit-stage-nightly": false, "acceptance-stage": false, "precommit-stage": false,
	} {
		if got := IsCommitStageWorkflow(name, "commit-stage"); got != want {
			t.Errorf("IsCommitStageWorkflow(%q) = %v, want %v", name, got, want)
		}
	}
}

type errRunner struct{ err error }

func (r errRunner) Run(context.Context, ...string) ([]byte, error) { return nil, r.err }

// seqRunner answers each exact argv with its next canned output (the last one
// repeats) and records the calls.
type seqRunner struct {
	answers map[string][]string
	calls   []string
}

func (r *seqRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	r.calls = append(r.calls, line)
	outs := r.answers[line]
	if len(outs) == 0 {
		return nil, nil
	}
	out := outs[0]
	if len(outs) > 1 {
		r.answers[line] = outs[1:]
	}
	return []byte(out), nil
}
