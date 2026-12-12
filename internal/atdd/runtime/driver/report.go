// report.go owns the machine-readable result of a headless run: the one JSON
// object `gh optivem implement --headless` ends with on stdout (#181), so a
// caller with no human at the terminal (the optivem plugin) can tell done from
// failed from needs-approval, read the commits made, and compare token cost per
// step (#183).
//
// The shape is additive: new fields may appear, existing ones keep their
// meaning. Documented in docs/cli-reference.md ("Headless result").
package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// Run outcomes, the value of RunReport.Result.
const (
	ResultDone          = "done"
	ResultFailed        = "failed"
	ResultNeedsApproval = "needs-approval"
	// ResultWaitingForReview: a unit of work opened a PR (the PR step,
	// optivem/gh-optivem#299) and waits for its merge; PR names it.
	ResultWaitingForReview = "waiting-for-review"
	// ResultHandedToHuman: a gate failed its one retry and handed the
	// ticket to a person (label human, a comment saying what to decide,
	// optivem/gh-optivem#289). A clean end, exit 0, but not done: Ticket,
	// Gate and Branch (the parked unfinished work) name it.
	ResultHandedToHuman = "handed-to-human"
)

// Process exit codes of a headless run, one per outcome. needs-approval shares
// ExitCodePendingHuman, the code a pending-human yield has always had.
const (
	ExitCodeDone   = 0
	ExitCodeFailed = 1
)

// PendingHumanError is the yield of a gate that needs a human. It is an
// ErrPendingHuman (errors.Is) that also names the gate, so the headless result
// can say which approval the run is waiting on.
type PendingHumanError struct {
	// Gate is the workflow node id of the gate (or the agent name of a human agent).
	Gate string
	// Question is the gate's expanded question, when it has one.
	Question string
}

func (e *PendingHumanError) Error() string {
	return fmt.Sprintf("%s (gate %s)", ErrPendingHuman.Error(), e.Gate)
}

// Is makes errors.Is(err, ErrPendingHuman) true for a PendingHumanError.
func (e *PendingHumanError) Is(target error) bool { return target == ErrPendingHuman }

// headlessPrompter is the Prompter of a headless run (#182): no human is at
// the terminal, so a question yields a PendingHumanError (the run ends
// needs-approval) instead of reading stdin. wrapHeadlessGateNames fills in the
// gate from the node that asked.
type headlessPrompter struct{}

func (headlessPrompter) Ask(prompt string) (string, error) {
	return "", &PendingHumanError{Question: strings.TrimSpace(prompt)}
}

// wrapHeadlessGateNames names the node a PendingHumanError came from, when the
// error does not carry a gate yet (a Prompter cannot know its node). Innermost
// node wins, so the gate is the node that asked.
func wrapHeadlessGateNames(eng *statemachine.Engine) {
	for _, process := range eng.Processes {
		for id, node := range process.Nodes {
			inner := node.Fn
			if inner == nil {
				continue
			}
			nodeID := id
			node.Fn = func(ctx *statemachine.Context) statemachine.Outcome {
				out := inner(ctx)
				var pending *PendingHumanError
				if errors.As(out.Err, &pending) && pending.Gate == "" {
					pending.Gate = nodeID
				}
				return out
			}
			process.Nodes[id] = node
		}
	}
}

// RunReport is the headless result printed as one JSON line on stdout.
type RunReport struct {
	// Result is "done", "failed", "needs-approval", "waiting-for-review" or
	// "handed-to-human".
	Result string `json:"result"`
	// Issue is the issue number the run was for.
	Issue int `json:"issue,omitempty"`
	// FailedStep / FailedChannel name the step that failed (result "failed"),
	// when a step can be named; Error is always set for a failure.
	FailedStep    string `json:"failed_step,omitempty"`
	FailedChannel string `json:"failed_channel,omitempty"`
	// Gate / Question name the approval the run stopped at (result
	// "needs-approval").
	Gate     string `json:"gate,omitempty"`
	Question string `json:"question,omitempty"`
	// PR is the review pull request a unit of work waits on (result
	// "waiting-for-review") or that was closed unmerged (result
	// "needs-approval", the ticket labelled human).
	PR string `json:"pr,omitempty"`
	// Ticket and Branch name the ticket handed to a person and the branch
	// holding the parked unfinished work (result "handed-to-human", Gate is
	// the gate that failed its retry).
	Ticket string `json:"ticket,omitempty"`
	Branch string `json:"branch,omitempty"`
	Error  string `json:"error,omitempty"`
	// Commits are the commits the run made, oldest first.
	Commits []ReportCommit `json:"commits"`
	// Steps is the token usage of each agent step, in execution order;
	// Tokens is their total.
	Steps  []ReportStep `json:"steps"`
	Tokens ReportTokens `json:"tokens"`
}

// ReportCommit is one commit the run made.
type ReportCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// ReportTokens are the usage buckets of the exit banner and the agent summary
// table: input, cache read, cache write (cache creation) and output tokens,
// plus the notional API cost.
type ReportTokens struct {
	InputTokens              int     `json:"input_tokens"`
	CacheReadInputTokens     int     `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int     `json:"cache_creation_input_tokens"`
	OutputTokens             int     `json:"output_tokens"`
	CostUSD                  float64 `json:"cost_usd"`
}

// ReportStep is one agent step's identity and token usage.
type ReportStep struct {
	Step    string `json:"step"`
	Channel string `json:"channel,omitempty"`
	// Attempt / AttemptMax are the loop position of a fix-loop step.
	Attempt    int    `json:"attempt,omitempty"`
	AttemptMax int    `json:"attempt_max,omitempty"`
	Model      string `json:"model,omitempty"`
	// Auth is the step's apiKeySource (#162); empty when not recorded.
	Auth string `json:"auth,omitempty"`
	// Failed marks a step that returned an error.
	Failed bool `json:"failed,omitempty"`
	ReportTokens
}

// ExitCode is the process exit code for the report's outcome: 0 done and
// handed-to-human, 1
// failed, ExitCodePendingHuman (2) needs-approval and waiting-for-review.
func (r RunReport) ExitCode() int {
	switch r.Result {
	case ResultDone, ResultHandedToHuman:
		return ExitCodeDone
	case ResultNeedsApproval, ResultWaitingForReview:
		return ExitCodePendingHuman
	default:
		return ExitCodeFailed
	}
}

// Write prints the report as one compact JSON line (preceded by nothing,
// followed by a newline) so a caller can take the last line of stdout.
func (r RunReport) Write(w io.Writer) error {
	if r.Commits == nil {
		r.Commits = []ReportCommit{}
	}
	if r.Steps == nil {
		r.Steps = []ReportStep{}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("marshal headless result: %w", err)
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

// NewFailedReport is the result for a failure the driver never reported: one
// before it started walking (preflight, config), named by step.
func NewFailedReport(issue int, step string, err error) RunReport {
	r := RunReport{Result: ResultFailed, Issue: issue, FailedStep: step}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

// reviewYield makes a review pause (a unit waiting for its PR's review, or a
// PR closed unmerged and handed to a human) a pending-human yield, so the run
// ends with ExitCodePendingHuman instead of failing; the headless result
// still tells the two apart from a gate (buildRunReport checks them first).
type reviewYield struct{ err error }

func (y *reviewYield) Error() string        { return y.err.Error() }
func (y *reviewYield) Unwrap() error        { return y.err }
func (y *reviewYield) Is(target error) bool { return target == ErrPendingHuman }

// asReviewYield wraps a review pause as a reviewYield; any other error is
// returned unchanged.
func asReviewYield(err error) error {
	var waiting *statemachine.WaitingForReviewError
	var closed *statemachine.ReviewClosedError
	if errors.As(err, &waiting) || errors.As(err, &closed) {
		return &reviewYield{err: err}
	}
	return err
}

// buildRunReport assembles the result from the run's end state. commits are
// in git-log order (newest first) and are reversed here.
func buildRunReport(issue int, rs *runState, commits []commitInfo, runErr error) RunReport {
	r := RunReport{Issue: issue}
	for i := len(commits) - 1; i >= 0; i-- {
		r.Commits = append(r.Commits, ReportCommit{SHA: commits[i].shortSHA, Subject: commits[i].subject})
	}
	for _, rec := range rs.snapshotRecords() {
		step := ReportStep{
			Step: rec.agent, Channel: rec.channel,
			Attempt: rec.attemptNumber, AttemptMax: rec.attemptMax,
			Model: rec.model, Failed: rec.err != nil,
		}
		if rec.usage != nil {
			step.Auth = rec.usage.APIKeySource
			step.ReportTokens = tokensOf(rec.usage)
		}
		r.Steps = append(r.Steps, step)
		r.Tokens.add(step.ReportTokens)
	}

	var pending *PendingHumanError
	var waiting *statemachine.WaitingForReviewError
	var closed *statemachine.ReviewClosedError
	var handed *statemachine.HandedToHumanError
	switch {
	case runErr == nil:
		r.Result = ResultDone
	case errors.As(runErr, &handed):
		r.Result = ResultHandedToHuman
		r.Gate, r.Ticket, r.Branch = handed.Gate, handed.Ticket, handed.Branch
		r.Error = handed.Error()
	case errors.As(runErr, &waiting):
		r.Result = ResultWaitingForReview
		r.PR = waiting.PR
		r.Error = runErr.Error()
	case errors.As(runErr, &closed):
		r.Result = ResultNeedsApproval
		r.Gate = closed.Unit
		r.PR = closed.PR
		r.Error = runErr.Error()
	case errors.Is(runErr, ErrPendingHuman):
		r.Result = ResultNeedsApproval
		r.Error = runErr.Error()
		if errors.As(runErr, &pending) {
			r.Gate, r.Question = pending.Gate, pending.Question
		}
	default:
		r.Result = ResultFailed
		r.Error = runErr.Error()
		steps := rs.snapshotSteps()
		for i := len(steps) - 1; i >= 0; i-- {
			if steps[i].err == nil {
				continue
			}
			r.FailedStep = steps[i].workflowStep
			if r.FailedStep == "" {
				r.FailedStep = steps[i].name
			}
			r.FailedChannel = steps[i].channel
			break
		}
	}
	return r
}

func tokensOf(u *clauderun.TokenUsage) ReportTokens {
	return ReportTokens{
		InputTokens:              u.InputTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens,
		OutputTokens:             u.OutputTokens,
		CostUSD:                  u.TotalCostUSD,
	}
}

func (t *ReportTokens) add(o ReportTokens) {
	t.InputTokens += o.InputTokens
	t.CacheReadInputTokens += o.CacheReadInputTokens
	t.CacheCreationInputTokens += o.CacheCreationInputTokens
	t.OutputTokens += o.OutputTokens
	t.CostUSD += o.CostUSD
}
