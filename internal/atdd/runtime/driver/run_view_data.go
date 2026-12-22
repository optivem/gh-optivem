// run_view_data.go exposes a run's sidecars (steps.jsonl, summary.jsonl) to
// the run view (`gh optivem run view`, package runview) as plain exported
// values, so the on-disk shape stays owned by this package.
package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// RunStep is one executed workflow step read from steps.jsonl.
type RunStep struct {
	// WorkflowStep is the diagram-facing step identity (agent task-name,
	// command MID, service action); Name is the legacy identity it falls
	// back to.
	WorkflowStep string
	Name         string
	Detail       string
	Channel      string
	// Kind is "agent", "command" or "service".
	Kind    string
	Elapsed time.Duration
	// Error is the step's error text; empty when it succeeded.
	Error string
	// StartedAt is zero for sidecars written before the field existed.
	StartedAt time.Time
	// Path is the "process/NODE" frames the step ran under, outermost first,
	// its own node last; empty for sidecars written before the field existed.
	Path []string
}

// RunDispatch is one agent dispatch read from summary.jsonl.
type RunDispatch struct {
	Agent         string
	Channel       string
	Model         string
	Effort        string
	Elapsed       time.Duration
	AttemptNumber int
	AttemptMax    int
	Ticket        string
	InputTokens   int
	OutputTokens  int
	CostUSD       float64
	// HasUsage is false for dispatches without a token envelope
	// (interactive mode, or a crash before the result event).
	HasUsage  bool
	Error     string
	StartedAt time.Time
}

// LoadRunSteps reads <runDir>/steps.jsonl. A missing file is not an error
// (a run that has not finished its first step yet): it returns no steps.
func LoadRunSteps(runDir string) ([]RunStep, error) {
	recs, err := loadSteps(filepath.Join(runDir, "steps.jsonl"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("load steps of %s: %w", runDir, err)
	}
	out := make([]RunStep, 0, len(recs))
	for _, r := range recs {
		s := RunStep{
			WorkflowStep: r.workflowStep,
			Name:         r.name,
			Detail:       r.detail,
			Channel:      r.channel,
			Kind:         string(r.kind),
			Elapsed:      r.elapsed,
			StartedAt:    r.startedAt,
			Path:         r.path,
		}
		if r.err != nil {
			s.Error = r.err.Error()
		}
		out = append(out, s)
	}
	return out, nil
}

// LoadRunDispatches reads <runDir>/summary.jsonl. A missing file is not an
// error (no agent has finished yet): it returns no dispatches.
func LoadRunDispatches(runDir string) ([]RunDispatch, error) {
	recs, err := loadSummary(filepath.Join(runDir, "summary.jsonl"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("load dispatches of %s: %w", runDir, err)
	}
	out := make([]RunDispatch, 0, len(recs))
	for _, r := range recs {
		d := RunDispatch{
			Agent:         r.agent,
			Channel:       r.channel,
			Model:         r.model,
			Effort:        r.effort,
			Elapsed:       r.elapsed,
			AttemptNumber: r.attemptNumber,
			AttemptMax:    r.attemptMax,
			Ticket:        r.ticketID,
			StartedAt:     r.startedAt,
		}
		if r.usage != nil {
			d.HasUsage = true
			d.InputTokens = r.usage.InputTokens + r.usage.CacheReadInputTokens + r.usage.CacheCreationInputTokens
			d.OutputTokens = r.usage.OutputTokens
			d.CostUSD = r.usage.TotalCostUSD
		}
		if r.err != nil {
			d.Error = r.err.Error()
		}
		out = append(out, d)
	}
	return out, nil
}

// RunCurrent is the run's step-start marker (current.json): the node stack
// executing now.
type RunCurrent struct {
	// Path is the "process/NODE" frames executing now, outermost first, the
	// node running now last.
	Path []string
	// StartedAt is when the node running now started; UpdatedAt is when the
	// marker was last written (node entry, exit or heartbeat). Zero when
	// the field is absent or malformed.
	StartedAt, UpdatedAt time.Time
}

// LoadRunCurrent reads <runDir>/current.json. A missing file is not an error
// (no node runs now, or the run predates the marker): it returns nil. A
// marker that is not valid JSON is an error.
func LoadRunCurrent(runDir string) (*RunCurrent, error) {
	path := filepath.Join(runDir, CurrentMarkerFile)
	data, err := readMarkerFile(path, markerReadWait)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read step-start marker: %w", err)
	}
	var m currentMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("decode step-start marker %s: %w", path, err)
	}
	return &RunCurrent{Path: m.Path, StartedAt: parseStartedAt(m.StartedAt), UpdatedAt: parseStartedAt(m.UpdatedAt)}, nil
}
