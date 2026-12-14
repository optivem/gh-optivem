package prstep

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The commit stage of a story's pushed code (optivem/gh-optivem#393): the
// code goes to trunk with no review, so the commit stage run of the pushed
// commit is its first check. Its result moves the story to Development Done
// (green) or back to a fix (red); no run, or a run that cannot be read, is
// never a guess.

// CommitStageSource is the Host side that reads the commit stage of one
// commit. GhHost implements it.
type CommitStageSource interface {
	// CommitStageCI waits up to appear for a run of the commit stage
	// workflow on commit sha, watches the matching runs to the end and
	// reports how they ended.
	CommitStageCI(sha, workflow string, appear time.Duration) (CIResult, error)
}

// IsCommitStageWorkflow reports whether a run of workflow name is the commit
// stage workflow: the name itself, or a name ending in "-" and it
// (backend-commit-stage, monolith-java-commit-stage for commit-stage).
func IsCommitStageWorkflow(name, workflow string) bool {
	name, workflow = strings.TrimSpace(name), strings.TrimSpace(workflow)
	return workflow != "" && (name == workflow || strings.HasSuffix(name, "-"+workflow))
}

type ghWorkflowRun struct {
	DatabaseID   int64  `json:"databaseId"`
	WorkflowName string `json:"workflowName"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
}

// CommitStageCI implements CommitStageSource over `gh run list --commit`:
// it polls (every ciPoll) until a run of workflow starts on sha, at most
// appear long, watches each matching run still going with `gh run watch`,
// lists once more after they end (a second commit stage workflow may start
// a little later), and reports green when every matching run ended success,
// skipped or neutral. Runs of other workflows are not read. No matching run
// within appear, or a list, parse or watch error, is an error naming the
// workflow and the commit.
func (h GhHost) CommitStageCI(sha, workflow string, appear time.Duration) (CIResult, error) {
	sha, workflow = strings.TrimSpace(sha), strings.TrimSpace(workflow)
	if sha == "" || workflow == "" {
		return CIResult{}, fmt.Errorf("commit stage: the commit (%q) and the workflow (%q) are required", sha, workflow)
	}
	wait := h.Wait
	if wait == nil {
		wait = time.Sleep
	}
	what := fmt.Sprintf("the %s workflow on commit %s", workflow, sha)
	tries := int(appear / ciPoll)
	if tries < 1 {
		tries = 1
	}
	settledAt := -1
	for attempt := 1; ; attempt++ {
		out, err := h.run("run", "list", "--commit", sha, "--json", "databaseId,workflowName,status,conclusion", "--limit", "100")
		if err != nil {
			return CIResult{}, fmt.Errorf("cannot read the runs of %s: %w", what, err)
		}
		var all []ghWorkflowRun
		if err := json.Unmarshal(out, &all); err != nil {
			return CIResult{}, fmt.Errorf("cannot read the runs of %s: %w (%q)", what, err, strings.TrimSpace(string(out)))
		}
		var runs []ghWorkflowRun
		for _, r := range all {
			if IsCommitStageWorkflow(r.WorkflowName, workflow) {
				runs = append(runs, r)
			}
		}
		if len(runs) == 0 {
			if attempt >= tries {
				return CIResult{}, fmt.Errorf("no run of %s started within %s: the commit stage result is unknown, so the story is not moved; check the workflow (stories.commit-stage-workflow in gh-optivem.yaml) and run again", what, appear)
			}
			wait(ciPoll)
			continue
		}
		var pending *ghWorkflowRun
		for i := range runs {
			if !strings.EqualFold(runs[i].Status, "completed") {
				pending = &runs[i]
				break
			}
		}
		if pending != nil {
			if _, err := h.run("run", "watch", strconv.FormatInt(pending.DatabaseID, 10), "--interval", "30"); err != nil {
				return CIResult{}, fmt.Errorf("cannot watch run %d of %s: %w", pending.DatabaseID, what, err)
			}
			settledAt = -1
			continue
		}
		if settledAt != len(runs) {
			settledAt = len(runs)
			wait(ciPoll)
			continue
		}
		res := CIResult{Green: true, Runs: len(runs), Commit: sha}
		passed := 0
		for _, r := range runs {
			res.Workflows = append(res.Workflows, CIRun{ID: r.DatabaseID, Workflow: r.WorkflowName, Conclusion: r.Conclusion})
			switch strings.ToLower(r.Conclusion) {
			case "success":
				passed++
			case "skipped", "neutral":
				// Ran no tests: no evidence either way.
			default:
				res.Green = false
				res.Failed = append(res.Failed, r.WorkflowName+" ("+r.Conclusion+")")
				res.FailedWorkflows = append(res.FailedWorkflows, r.WorkflowName)
			}
		}
		if res.Green && passed == 0 {
			// Every run was skipped or neutral: the commit stage tested
			// nothing, so the story is neither green nor red.
			return CIResult{}, fmt.Errorf("no run of the %s workflow on commit %s ran its tests (every run ended skipped or neutral): check the workflow's path filters and conditions", workflow, sha)
		}
		return res, nil
	}
}
