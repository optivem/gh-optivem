package kickoff

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

func TestRenderAgentTakesFeedbackAsItIs(t *testing.T) {
	const feedback = "show ${name} and ${description-path} and $${x}"
	for _, name := range []string{AgentPrototyper, AgentDiagramWriter, AgentUseCaseWriter} {
		prompt, _, err := RenderAgent(name, agentVars(Layout{}, feedback))
		if err != nil || !strings.Contains(prompt, feedback) {
			t.Errorf("%s: %v", name, err)
		}
	}
	vars := agentVars(Layout{}, feedback)
	delete(vars, "mockups-dir")
	if _, _, err := RenderAgent(AgentPrototyper, vars); err == nil || !strings.Contains(err.Error(), "${mockups-dir}") || strings.Contains(err.Error(), "${name}") {
		t.Errorf("a placeholder of the prompt itself must still fail: %v", err)
	}
}

func TestFeedbackWithAPlaceholderRunsInBothKindsOfSession(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	id := c.last().SessionID
	feedbackRound(t, o, "say ${name}")
	wantContinued(t, c, id)
	c.known = map[string]bool{}
	feedbackRound(t, o, "say ${name}")
	wantNew(t, c, "say ${name}")
}

func hookAllows(t *testing.T, l Layout, rel string) bool {
	t.Helper()
	in, err := json.Marshal(map[string]any{"tool_name": "Write", "cwd": l.Root, "tool_input": map[string]any{"file_path": l.Abs(rel)}})
	if err != nil {
		t.Fatal(err)
	}
	ok, _ := clauderun.PathPolicy{Root: l.Root, Write: agentWriteScope(l)[AgentPrototyper]}.Decide(in)
	return ok
}

// Git ignores .gh-optivem/, so the check after the run has to look there
// itself.
func TestThePrototyperWritesOnlyItsMockupsAndReplies(t *testing.T) {
	for rel, allowed := range map[string]bool{
		MockupReplies:                    true,
		MockupsDir + "/new.html":         true,
		MockupReplies + ".bak":           false,
		".gh-optivem/kickoff/other.json": false,
		StoriesDraft + "/001-x.md":       false,
		MockupsSession:                   false,
		"docs/mockup-replies.json":       false,
	} {
		t.Run(rel, func(t *testing.T) {
			o, c, _ := newSessionFlow(t)
			if got := hookAllows(t, o.Layout, rel); got != allowed {
				t.Errorf("the write hook allows it: %v", got)
			}
			c.edit = func() { write(t, c.root, rel, "x") }
			o.Feedback = "add a footer"
			err := Run(context.Background(), o)
			if allowed && err != nil {
				t.Errorf("refused: %v", err)
			}
			if !allowed && (err == nil || !strings.Contains(err.Error(), rel)) {
				t.Errorf("want an out-of-scope error naming the file, got %v", err)
			}
		})
	}
	if hookAllows(t, Layout{Root: t.TempDir()}, MockupComments) {
		t.Error("the write hook must keep the agent out of the comments")
	}
}

// The review page saves a new comment while the agent runs.
func TestACommentSavedDuringARunIsNotTheAgents(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	c.edit = func() {
		if err := WriteRunData(o.Layout, MockupComments, []byte("{}")); err != nil {
			t.Error(err)
		}
	}
	feedbackRound(t, o, "add a footer")
	if status := gitRun(t, o.Layout.Root, "status", "--porcelain", "-uall"); strings.Contains(status, ".gh-optivem") {
		t.Errorf("git sees the comments:\n%s", status)
	}
}

func TestReadReplies(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, MockupReplies, "old")
	if err := PrepareReplies(l); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReplies(l); !os.IsNotExist(err) {
		t.Fatalf("the replies of an earlier round are read: %v", err)
	}
	write(t, l.Root, MockupReplies, "new")
	if data, err := ReadReplies(l); err != nil || string(data) != "new" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := os.Stat(l.Abs(MockupReplies)); !os.IsNotExist(err) {
		t.Errorf("the replies stay after they were read: %v", err)
	}
	write(t, l.Root, MockupReplies, strings.Repeat("x", maxReplies+1))
	if _, err := ReadReplies(l); err == nil || os.IsNotExist(err) {
		t.Errorf("too large: %v", err)
	}
	folder := Layout{Root: t.TempDir()}
	write(t, folder.Root, MockupReplies+"/x", "in a folder")
	if _, err := ReadReplies(folder); err == nil || os.IsNotExist(err) {
		t.Errorf("a folder was read as the replies: %v", err)
	}
}

func TestReplacedMockupsLoseTheirComments(t *testing.T) {
	for name, tc := range map[string]struct {
		run  func(Options) error
		kept bool
	}{
		"from scratch": {func(o Options) error {
			o.Redo, o.FromScratch, o.Yes = PhaseMockup, true, true
			return Run(context.Background(), o)
		}, false},
		"own mockups placed": {func(o Options) error {
			return recordPlaced(o.Layout, &Progress{Approvals: map[string]Approval{}}, true)
		}, false},
		"only feedback": {func(o Options) error {
			o.Feedback = "add a footer"
			return Run(context.Background(), o)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			o, _, _ := newSessionFlow(t)
			write(t, o.Layout.Root, MockupComments, "{}")
			if err := tc.run(o); err != nil {
				t.Fatal(err)
			}
			if kept, err := fileExists(o.Layout.Abs(MockupComments)); err != nil || kept != tc.kept {
				t.Errorf("comments kept: %v %v", kept, err)
			}
		})
	}
}
