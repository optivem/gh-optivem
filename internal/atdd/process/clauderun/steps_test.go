package clauderun

import (
	"fmt"
	"strings"
	"testing"
)

type stepInput struct{ got []string }

func (*stepInput) Open(Deliverer) {}
func (*stepInput) Read(string)    {}
func (*stepInput) Close()         {}
func (s *stepInput) Steps(steps []Step) {
	var all []string
	for _, step := range steps {
		all = append(all, step.Name+" "+step.State)
	}
	s.got = append(s.got, strings.Join(all, ", "))
}

// The lines are the ones claude 2.1.358 writes, without what is not read.
func TestLive_TheStepsAreTheTasksTheAgentNames(t *testing.T) {
	call := func(id, tool, input string) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"%s","name":"%s","input":%s}]}}`, id, tool, input)
	}
	result := func(id, res string) string {
		return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"%s","type":"tool_result","content":"text"}]},"tool_use_result":%s}`, id, res)
	}
	lines := []string{
		`{"type":"system","subtype":"init","tools":["TaskCreate"]}`,
		`{"type":"user","message":{"role":"user","content":"TaskCreate"}}`,
		call("a", "TaskCreate", `{"subject":"Read the page","description":"d"}`),
		call("b", "TaskCreate", `{"subject":" Change it ","description":"d"}`),
		// In one turn with the calls that create the tasks.
		call("c", "TaskUpdate", `{"taskId":"5","status":"in_progress"}`),
		result("a", `{"task":{"id":"5","subject":"Read the page"}}`),
		result("b", `{"task":{"id":"6","subject":"Change it"}}`),
		result("c", `{"success":true,"taskId":"5","statusChange":{"from":"pending","to":"in_progress"}}`),
		// No change: another tool, a refused call, a task of an earlier run, the same again.
		call("d", "TaskGet", `{"taskId":"5"}`), result("d", `{"task":{"id":"5","subject":"Read the page"}}`),
		call("e", "TaskUpdate", `{"taskId":"6","status":"completed"}`), result("e", `"Error: refused"`),
		call("f", "TaskUpdate", `{"taskId":"1","status":"completed"}`), result("f", `{"success":true,"taskId":"1"}`),
		call("g", "TaskUpdate", `{"taskId":"5","status":"in_progress"}`), result("g", `{"success":true,"taskId":"5"}`),
		call("h", "TaskUpdate", `{"taskId":"5","status":"completed"}`), result("h", `{"success":true,"taskId":"5"}`),
		call("i", "TaskUpdate", `{"taskId":"6","subject":"Change both"}`), result("i", `{"success":true,"taskId":"6"}`),
		call("j", "TaskUpdate", `{"taskId":"6","status":"deleted"}`), result("j", `{"success":true,"taskId":"6"}`),
	}
	in := &stepInput{}
	l := &live{input: in}
	if _, err := l.Write([]byte(strings.Join(lines, "\n") + "\n")); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Read the page pending",
		"Read the page pending, Change it pending",
		"Read the page in_progress, Change it pending",
		"Read the page completed, Change it pending",
		"Read the page completed, Change both pending",
		"Read the page completed",
	}
	if got := strings.Join(in.got, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("steps:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// Without the tools in the list, claude doesn't offer them to the agent.
func TestLiveArgsAllowTheStepTools(t *testing.T) {
	for _, tools := range [][]string{nil, {"Read"}} {
		opts := RunOpts{AllowedTools: tools}
		if got := strings.Join(headlessArgs(opts, "x"), " "); strings.Contains(got, "TaskCreate") {
			t.Errorf("nobody sees the steps of this run: %s", got)
		}
		opts.Input = &stepInput{}
		args := liveArgs(opts)
		if got := args[len(args)-1]; !strings.HasPrefix(got, "Read") || !strings.HasSuffix(got, ",TaskCreate,TaskUpdate") {
			t.Errorf("allowed tools: %s", got)
		}
	}
	if len(DefaultHeadlessAllowedTools) != 6 {
		t.Errorf("the default list changed: %v", DefaultHeadlessAllowedTools)
	}
}
