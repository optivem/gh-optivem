// actions_status.go reads and reports the pipelines for `actions status`.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
)

const stateWaiting = "waiting"

// workflowStatus is one workflow of the --json output.
type workflowStatus struct {
	pipelines.Run
	Waiting *pipelines.Wait `json:"waiting"`
	// Tracking and TrackingError are for red pipelines only.
	Tracking      []string `json:"tracking,omitempty"`
	TrackingError string   `json:"trackingError,omitempty"`
}

// MarshalJSON keeps an untracked red pipeline's tracking as an empty list, so
// it differs from one whose tracking is unknown.
func (w workflowStatus) MarshalJSON() ([]byte, error) {
	type plain workflowStatus
	if w.State != pipelines.StateFail || w.TrackingError != "" {
		return json.Marshal(plain(w))
	}
	tracking := w.Tracking
	if tracking == nil {
		tracking = []string{}
	}
	return json.Marshal(struct {
		plain
		Tracking []string `json:"tracking"`
	}{plain(w), tracking})
}

// repoStatus is one repo of the --json output.
type repoStatus struct {
	Repo      string           `json:"repo"`
	Errors    []string         `json:"errors"`
	Workflows []workflowStatus `json:"workflows"`

	label      string
	unreadable bool // no workflow could be read at all
}

func readActionsStatus(api pipelines.API, targets []actionsTarget, now time.Time) []repoStatus {
	repos := make([]repoStatus, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Go(func() { repos[i] = readRepoStatus(api, t, now) })
	}
	wg.Wait()
	return repos
}

func readRepoStatus(api pipelines.API, t actionsTarget, now time.Time) repoStatus {
	r := repoStatus{Repo: t.NWO, Errors: []string{}, Workflows: []workflowStatus{}, label: t.Label}
	if t.NWO == "" {
		r.Repo, r.unreadable = t.Label, true
		r.Errors = append(r.Errors, fmt.Sprintf("its GitHub repo cannot be told: %v", t.Err))
		return r
	}
	rep := pipelines.Read(api, t.NWO, t.Dir)
	r.Errors, r.unreadable = rep.Errors, rep.Unreadable
	if rep.Unreadable || len(rep.Runs) == 0 {
		return r
	}
	waits, err := pipelines.Waiting(api, t.NWO, now)
	if err != nil {
		r.Errors = append(r.Errors, err.Error())
	}
	open := sync.OnceValues(func() ([]pipelines.Issue, error) { return pipelines.OpenIssues(api, t.NWO) })
	for _, run := range rep.Runs {
		w := workflowStatus{Run: run}
		if i := slices.IndexFunc(waits, func(x pipelines.Wait) bool { return x.WorkflowID == run.WorkflowID }); i >= 0 {
			w.Waiting = &waits[i]
		}
		switch {
		case run.State == pipelines.StateFail:
			if w.Tracking, err = pipelines.Tracking(api, t.NWO, run, open); err != nil {
				w.TrackingError = err.Error()
			}
		case w.Waiting != nil:
			w.State = stateWaiting
		}
		r.Workflows = append(r.Workflows, w)
	}
	return r
}

// actionsReadError is the command's error when any repo was not read whole.
func actionsReadError(repos []repoStatus) error {
	var bad []string
	for _, r := range repos {
		if len(r.Errors) > 0 {
			bad = append(bad, r.Repo)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("%d repo(s) could not be read whole: %s", len(bad), strings.Join(bad, ", "))
}

func writeActionsJSON(out io.Writer, repos []repoStatus) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"repos": repos}); err != nil {
		return err
	}
	return actionsReadError(repos)
}

func printActionsStatus(out io.Writer, repos []repoStatus) error {
	passing, failing, noWorkflows, unread := 0, 0, 0, 0
	for _, r := range repos {
		counts := map[string]int{}
		for _, w := range r.Workflows {
			if w.Enabled {
				counts[w.State]++
			}
		}
		switch {
		case r.unreadable:
			unread++
			fmt.Fprintf(out, "  ⚠ %s — error: %s\n", r.label, strings.Join(r.Errors, "; "))
			continue
		case counts[pipelines.StateFail] > 0:
			failing++
			fmt.Fprintf(out, "  ❌ %s — %s\n", r.label, countsText(counts))
		case len(r.Errors) > 0:
			unread++
			fmt.Fprintf(out, "  ⚠ %s — %s, not read whole\n", r.label, countsText(counts))
		case len(r.Workflows) == 0:
			noWorkflows++
			fmt.Fprintf(out, "  ⏭  %s — no workflows\n", r.label)
		default:
			passing++
			fmt.Fprintf(out, "  ✅ %s — %s\n", r.label, countsText(counts))
		}
		for _, line := range workflowLines(r) {
			fmt.Fprintf(out, "       %s\n", line)
		}
	}
	fmt.Fprintf(out, "\n%s\n  Summary: %d passing, %d failing, %d no workflows, %d not read\n%s\n",
		workspaceSeparator, passing, failing, noWorkflows, unread, workspaceSeparator)
	return actionsReadError(repos)
}

func countsText(counts map[string]int) string {
	parts := []string{fmt.Sprintf("%d passing", counts[pipelines.StatePass])}
	for _, c := range []struct{ state, text string }{
		{pipelines.StateFail, "failing"}, {stateWaiting, "waiting for approval"}, {pipelines.StateNone, "never run"},
	} {
		if n := counts[c.state]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, c.text))
		}
	}
	return strings.Join(parts, ", ")
}

// workflowLines are the detail lines of a repo: red pipelines with their run
// and tracking issues, runs waiting for approval, and what was not read.
func workflowLines(r repoStatus) []string {
	var lines []string
	for _, w := range r.Workflows {
		if !w.Enabled {
			continue
		}
		if w.State == pipelines.StateFail {
			tracking := "untracked"
			switch {
			case w.TrackingError != "":
				tracking = "tracking unknown (" + w.TrackingError + ")"
			case len(w.Tracking) > 0:
				tracking = "tracked by " + strings.Join(w.Tracking, ", ")
			}
			lines = append(lines, fmt.Sprintf("%s  %s  %s  %s", w.Name, deref(w.Conclusion), deref(w.URL), tracking))
		}
		if w.Waiting != nil {
			env := w.Waiting.Environment
			if env == "" {
				env = "an unknown environment"
			}
			lines = append(lines, fmt.Sprintf("%s  waiting for approval of %s for %d h  %s", w.Name, env, w.Waiting.Hours, w.Waiting.URL))
		}
	}
	for _, e := range r.Errors {
		lines = append(lines, "error: "+e)
	}
	return lines
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
