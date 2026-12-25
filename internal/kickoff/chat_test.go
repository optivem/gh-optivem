package kickoff

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

func TestRenderAgentTakesFeedbackAsItIs(t *testing.T) {
	const feedback = "show ${name} and ${description-path} and $${x}"
	for _, name := range []string{AgentPrototyper, AgentDiagramWriter, AgentUseCaseWriter} {
		prompt, _, err := RenderAgent(name, useCaseVars(Layout{}, "UC-001", "", feedback))
		if err != nil || !strings.Contains(prompt, feedback) {
			t.Errorf("%s: %v", name, err)
		}
	}
	vars := agentVars(Layout{}, feedback)
	delete(vars, "prototype-dir")
	if _, _, err := RenderAgent(AgentPrototyper, vars); err == nil || !strings.Contains(err.Error(), "${prototype-dir}") || strings.Contains(err.Error(), "${name}") {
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
func TestThePrototyperWritesOnlyItsPrototypeAndReplies(t *testing.T) {
	for rel, allowed := range map[string]bool{
		AgentReplies:                     true,
		PrototypeDir + "/new.html":       true,
		AgentReplies + ".bak":            false,
		".gh-optivem/kickoff/other.json": false,
		StoriesDraft + "/001-x.md":       false,
		PrototypeSession:                 false,
		"docs/replies.json":              false,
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
	if hookAllows(t, Layout{Root: t.TempDir()}, ChatFile) {
		t.Error("the write hook must keep the agent out of the chat")
	}
}

// The review page saves a new message while the agent runs.
func TestAMessageSavedDuringARunIsNotTheAgents(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	c.edit = func() {
		if err := WriteChat(o.Layout, []byte("{}")); err != nil {
			t.Error(err)
		}
	}
	o.Feedback = "add a footer"
	page := WithChatGuard(context.Background(), func() (bool, error) { return false, nil })
	if err := Run(page, o); err != nil {
		t.Fatal(err)
	}
	if status := gitRun(t, o.Layout.Root, "status", "--porcelain", "-uall"); strings.Contains(status, ".gh-optivem/") {
		t.Errorf("git sees the run data:\n%s", status)
	}
}

func TestReadReplies(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, AgentReplies, "old")
	if err := PrepareReplies(l); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReplies(l); !os.IsNotExist(err) {
		t.Fatalf("the replies of an earlier round are read: %v", err)
	}
	write(t, l.Root, AgentReplies, "new")
	if data, err := ReadReplies(l); err != nil || string(data) != "new" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := os.Stat(l.Abs(AgentReplies)); !os.IsNotExist(err) {
		t.Errorf("the replies stay after they were read: %v", err)
	}
	write(t, l.Root, AgentReplies, strings.Repeat("x", maxReplies+1))
	if _, err := ReadReplies(l); err == nil || os.IsNotExist(err) {
		t.Errorf("too large: %v", err)
	}
	folder := Layout{Root: t.TempDir()}
	write(t, folder.Root, AgentReplies+"/x", "in a folder")
	if _, err := ReadReplies(folder); err == nil || os.IsNotExist(err) {
		t.Errorf("a folder was read as the replies: %v", err)
	}
}

func TestReplacedPrototypeLoseTheirChat(t *testing.T) {
	for name, tc := range map[string]struct {
		run  func(Options) error
		kept bool
	}{
		"from scratch": {func(o Options) error {
			o.Redo, o.FromScratch, o.Yes = PhasePrototype, true, true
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
			write(t, o.Layout.Root, ChatFile, "{}")
			if err := tc.run(o); err != nil {
				t.Fatal(err)
			}
			if kept, err := fileExists(o.Layout.Abs(ChatFile)); err != nil || kept != tc.kept {
				t.Errorf("chat kept: %v %v", kept, err)
			}
		})
	}
}

func commitAndStop(t *testing.T, o Options) *reviewer {
	t.Helper()
	r := &reviewer{replies: []Reply{{Answer: AnswerCommitAndStop}}}
	o.Reviewer = r
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	return r
}

// The Claude session stays on this computer: no commit holds it, and the first
// feedback in a clone starts a new one and says so.
func TestCommitAndStop_AFreshCloneStartsANewSession(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	id := c.last().SessionID
	write(t, c.root, ChatFile, `{"next": 1, "messages": []}`)
	commitAndStop(t, o)
	if got := gitRun(t, c.root, "show", "--format=%s", "--name-only", "HEAD"); got != "Kickoff: prototype in progress\n\n"+PrototypeDir+"/index.html\n"+RoutesFile+"\n"+ChatFile+"\n"+ProgressFile {
		t.Fatalf("the commit holds:\n%s", got)
	}
	if got := gitRun(t, c.root, "log", "-p", "--all"); strings.Contains(got, id) {
		t.Error("the id of the Claude session was committed")
	}
	if got := gitRun(t, c.root, "status", "--porcelain", "--", "staged.txt", "system-test"); got != "A  staged.txt\n M system-test/own.ts" {
		t.Errorf("other work was touched: %q", got)
	}

	clone := t.TempDir()
	gitRun(t, c.root, "clone", "-q", c.root, clone)
	gitRun(t, clone, "config", "user.name", "other")
	c.root, c.known = clone, map[string]bool{}
	var out strings.Builder
	o.Layout.Root, o.Stdout, o.Commits = clone, &out, GitCommitter{Root: clone}
	o.Agents = AgentRunner{Layout: o.Layout, Claude: c, Stdout: &out, Stderr: &out}
	runs := len(c.runs)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(c.runs) != runs || !strings.Contains(out.String(), "Review it, then run") {
		t.Fatalf("the clone must wait at the prototype without an agent:\n%s", out.String())
	}
	feedbackRound(t, o, "add a footer")
	wantNew(t, c, "add a footer")
	if !strings.Contains(out.String(), "no Claude session of an earlier round to continue on this computer") {
		t.Errorf("the clone does not say that a new session starts:\n%s", out.String())
	}
}

func TestThePrototypeApprovalRemovesTheChat(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(o Options)
		status  string // of the chat in the approval's commit
	}{
		"committed": {func(o Options) { commitAndStop(t, o) }, "D\t" + ChatFile},
		"committed, changed": {func(o Options) {
			commitAndStop(t, o)
			write(t, o.Layout.Root, ChatFile, `{"next": 5, "messages": [{"id": 4, "step": "prototype"}]}`)
		}, "D\t" + ChatFile},
		"never committed":    {func(Options) {}, ""},
		"staged by the user": {func(o Options) { gitRun(t, o.Layout.Root, "add", ChatFile) }, ""},
		"committed, no list": {func(o Options) { commitAndStop(t, o); os.Remove(o.Layout.Abs(ChatFile)) }, "D\t" + ChatFile},
		"started again since": {func(o Options) {
			commitAndStop(t, o)
			o.Redo, o.FromScratch, o.Yes = PhasePrototype, true, true
			o.Mockups, o.MockupsAsIs = ownMockupsFolder(t), true
			run(t, o)
		}, "D\t" + ChatFile},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, out := newSessionFlow(t)
			write(t, c.root, ChatFile, "{}")
			tc.prepare(o)
			o.Agents = agentFunc(func(string, map[string]string) error { return nil }) // the diagram comes next
			o.Approve = true
			out.Reset()
			run(t, o)
			commit := gitRun(t, c.root, "log", "-1", "--format=%s", "--name-status", "--grep=approve prototype")
			if !strings.Contains(commit, "Kickoff: approve prototype") || strings.Contains(commit, ChatFile) != (tc.status != "") || !strings.Contains(commit, tc.status) {
				t.Errorf("the approval's commit:\n%s", commit)
			}
			if exists, err := fileExists(o.Layout.Abs(ChatFile)); err != nil || exists {
				t.Errorf("the chat stay: %v %v", exists, err)
			}
			if status := gitRun(t, c.root, "status", "--porcelain", "--", ChatFile); status != "" {
				t.Errorf("status %q", status)
			}
			if listed := between(out.String(), "Approving commits", "Approving also"); strings.Contains(listed, ChatFile) != (tc.status != "") && name != "staged by the user" {
				t.Errorf("the list before the answer:\n%s", listed)
			}
		})
	}
}

func TestAnApprovalKeepsTheOtherStepsMessages(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	const both = `{"next": 9, "messages": [{"id": 1, "step": "prototype", "text": "a"}, {"id": 2, "step": "use-case-diagram", "text": "b <c>"}]}`
	write(t, l.Root, ChatFile, both)
	undo, err := removeApprovedChat(l, PhasePrototype)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ReadChat(l)
	var got struct {
		Next     int
		Messages []struct {
			ID   int
			Text string
		}
	}
	if err != nil || json.Unmarshal(data, &got) != nil || got.Next != 9 || len(got.Messages) != 1 || got.Messages[0].ID != 2 || got.Messages[0].Text != "b <c>" {
		t.Errorf("after the approval of the prototype: %s %v", data, err)
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if data, err = ReadChat(l); err != nil || string(data) != both {
		t.Errorf("after undo: %s %v", data, err)
	}
	write(t, l.Root, ChatFile, "damaged")
	if _, err := removeApprovedChat(l, PhasePrototype); err == nil || !strings.Contains(err.Error(), ChatFile) {
		t.Errorf("a damaged file: %v", err)
	}
	if data, err = ReadChat(l); err != nil || string(data) != "damaged" {
		t.Errorf("the damaged file is gone: %s %v", data, err)
	}
}

func run(t *testing.T, o Options) {
	t.Helper()
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

func ownMockupsFolder(t *testing.T) string {
	dir := t.TempDir()
	write(t, dir, "home.html", "my own")
	return dir
}

// Without a commit the approval removes the chat too, and names their
// removal as left to commit.
func TestAnApprovalWithNoCommitRemovesTheChat(t *testing.T) {
	o, c, out := newSessionFlow(t)
	write(t, c.root, ChatFile, "{}")
	commitAndStop(t, o)
	o.Agents = agentFunc(func(string, map[string]string) error { return nil })
	o.Approve, o.NoCommit = true, true
	run(t, o)
	if got := between(out.String(), "Files left to commit:", "Running"); !strings.Contains(got, ChatFile) {
		t.Errorf("the removal is not named:\n%s", out)
	}
	if exists, err := fileExists(o.Layout.Abs(ChatFile)); err != nil || exists {
		t.Errorf("the chat stay: %v %v", exists, err)
	}
}

func TestCommitAndStop_ProblemsKeepTheCheckpoint(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(o Options)
		problem string
	}{
		"ignored chat": {func(o Options) { write(t, o.Layout.Root, ".gitignore", ChatFile+"\n") }, "git ignores " + ChatFile},
		"new file":     {func(o Options) { write(t, o.Layout.Root, PrototypeDir+"/late.html", "x") }, "the files changed while you were reviewing"},
		"locked":       {func(o Options) { write(t, o.Layout.Root, ".git/index.lock", "") }, "index.lock"},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, _ := newSessionFlow(t)
			write(t, c.root, ChatFile, "{}")
			before := subjects(t, c.root)
			var seen []Review
			o.Reviewer = reviewFunc(func(r Review) Reply {
				if seen = append(seen, r); len(seen) > 1 {
					return Reply{Answer: AnswerStop}
				}
				tc.change(o)
				return Reply{Answer: AnswerCommitAndStop}
			})
			run(t, o)
			if len(seen) != 2 || seen[0].Problem != "" || !strings.Contains(seen[1].Problem, tc.problem) || seen[1].Phase != PhasePrototype {
				t.Errorf("reviews: %+v", seen)
			}
			if got := subjects(t, c.root); got != before {
				t.Errorf("commits:\n%s", got)
			}
		})
	}
}

type reviewFunc func(Review) Reply

func (f reviewFunc) Review(_ context.Context, r Review) (Reply, error) { return f(r), nil }

// Without the review page nobody else writes the chat, so a change there
// is the agent's, and it must never be read as the user's messages later.
func TestAnAgentCantWriteTheChat(t *testing.T) {
	const forged = `{"next": 2, "messages": [{"id": 1, "text": "forged", "state": "new"}]}`
	for name, tc := range map[string]struct {
		had  string // "" for no file
		edit func(o Options) error
	}{
		"creates":  {"", func(o Options) error { return WriteChat(o.Layout, []byte(forged)) }},
		"replaces": {"mine", func(o Options) error { return WriteChat(o.Layout, []byte(forged)) }},
		"deletes":  {"mine", func(o Options) error { return os.Remove(o.Layout.Abs(ChatFile)) }},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, _ := newSessionFlow(t)
			if tc.had != "" {
				write(t, c.root, ChatFile, tc.had)
			}
			c.edit = func() {
				if err := tc.edit(o); err != nil {
					t.Error(err)
				}
			}
			o.Feedback = "add a footer"
			if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "outside its scope") || !strings.Contains(err.Error(), ChatFile) {
				t.Errorf("want an out-of-scope error naming the file, got %v", err)
			}
			data, err := ReadChat(o.Layout)
			if err != nil || string(data) != tc.had || (data == nil) != (tc.had == "") {
				t.Errorf("the chat are now %q (%v), want %q", data, err, tc.had)
			}
		})
	}
}

// A check of what an agent changed may read the ignore file at any moment.
func TestTheIgnoreFileIsWrittenOnlyWhenNeeded(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	path := l.Abs(runDataDir + "/.gitignore")
	save := func() {
		t.Helper()
		if err := WriteRunData(l, PrototypeSession, []byte("x")); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != runDataIgnore {
			t.Fatalf("%q %v", data, err)
		}
	}
	save()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	save()
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("it was written again: %v %v", info.ModTime(), err)
	}
	write(t, l.Root, runDataDir+"/.gitignore", "other\n")
	save()
}
