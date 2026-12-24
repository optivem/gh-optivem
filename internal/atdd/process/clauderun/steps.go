package clauderun

import (
	"encoding/json"
	"slices"
	"strings"
)

// Step is one step of its work as the agent named it.
type Step struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// The states of a Step, as claude names them.
const (
	StepPending   = "pending"
	StepWorking   = "in_progress"
	StepCompleted = "completed"
)

// stepTools are the tools an agent names its steps with. A headless claude
// (2.1.358) only offers them when --allowedTools names them.
var stepTools = []string{"TaskCreate", "TaskUpdate"}

// stepReader follows the agent's task list in claude's events. A call counts
// once its result says that it was carried out.
type stepReader struct {
	calls map[string]stepCall // calls without a result yet, by id
	steps []trackedStep
}

type trackedStep struct {
	id string // claude's id of the task
	Step
}

type stepCall struct {
	Name  string `json:"name"`
	Input struct {
		Subject string `json:"subject"`
		Status  string `json:"status"`
	} `json:"input"`
}

// event reads one line of claude's stdout and reports whether the steps changed.
func (r *stepReader) event(line []byte) bool {
	var e struct {
		Type    string `json:"type"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Result json.RawMessage `json:"tool_use_result"`
	}
	if json.Unmarshal(line, &e) != nil || (e.Type != "assistant" && e.Type != "user") {
		return false
	}
	var parts []struct {
		Type string `json:"type"`
		ID   string `json:"id"`          // of a call
		Of   string `json:"tool_use_id"` // the call a result belongs to
		stepCall
	}
	if json.Unmarshal(e.Message.Content, &parts) != nil {
		return false // plain text
	}
	changed := false
	for _, p := range parts {
		switch {
		case p.Type == "tool_use" && slices.Contains(stepTools, p.Name):
			if r.calls == nil {
				r.calls = map[string]stepCall{}
			}
			r.calls[p.ID] = p.stepCall
		case p.Type == "tool_result":
			if call, ok := r.calls[p.Of]; ok {
				delete(r.calls, p.Of)
				changed = r.apply(call, e.Result) || changed
			}
		}
	}
	return changed
}

func (r *stepReader) apply(call stepCall, result json.RawMessage) bool {
	var res struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
		Success bool   `json:"success"`
		TaskID  string `json:"taskId"`
	}
	if json.Unmarshal(result, &res) != nil {
		return false // a refused call has a text here
	}
	name := strings.TrimSpace(call.Input.Subject)
	if call.Name == "TaskCreate" {
		if res.Task.ID == "" || name == "" {
			return false
		}
		r.steps = append(r.steps, trackedStep{res.Task.ID, Step{name, StepPending}})
		return true
	}
	// A continued session may still update a task of an earlier run.
	i := slices.IndexFunc(r.steps, func(s trackedStep) bool { return s.id == res.TaskID })
	if !res.Success || i < 0 {
		return false
	}
	before := r.steps[i]
	switch call.Input.Status {
	case "deleted":
		r.steps = slices.Delete(r.steps, i, i+1)
		return true
	case StepPending, StepWorking, StepCompleted:
		r.steps[i].State = call.Input.Status
	}
	if name != "" {
		r.steps[i].Name = name
	}
	return r.steps[i] != before
}

func (r *stepReader) list() []Step {
	out := make([]Step, len(r.steps))
	for i, s := range r.steps {
		out[i] = s.Step
	}
	return out
}
