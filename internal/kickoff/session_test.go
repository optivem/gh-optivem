package kickoff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

// sessionClaude keeps the sessions it ran, as the claude CLI does.
type sessionClaude struct {
	t        *testing.T
	root     string
	known    map[string]bool
	runs     []clauderun.RunOpts
	edit     func() // what the next run writes; a new index.html when nil
	noRoutes bool   // it leaves out the list of use cases
	fail     error  // fails the next run, after it wrote its output
}

func (c *sessionClaude) Run(_ context.Context, o clauderun.RunOpts) (clauderun.RunResult, error) {
	c.runs = append(c.runs, o)
	if o.ResumeSession != "" && !c.known[o.ResumeSession] {
		return clauderun.RunResult{}, clauderun.ErrSessionNotFound
	}
	id := o.SessionID + o.ResumeSession
	c.known[id] = true
	edit, fail := c.edit, c.fail
	c.edit, c.fail = nil, nil
	if edit != nil {
		edit()
	} else {
		write(c.t, c.root, PrototypeDir+"/index.html", strings.Repeat("x", len(c.runs)))
	}
	if has, err := fileExists(filepath.Join(c.root, RoutesFile)); err != nil || !has && !c.noRoutes {
		write(c.t, c.root, RoutesFile, goodRoutes)
	}
	return clauderun.RunResult{SessionID: id}, fail
}

func (c *sessionClaude) last() clauderun.RunOpts { return c.runs[len(c.runs)-1] }

// newSessionFlow is a flow in a git repo whose first round made the prototype.
func newSessionFlow(t *testing.T) (Options, *sessionClaude, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	withDiagram(t, root)
	o.Interactive = false
	c := &sessionClaude{t: t, root: root, known: map[string]bool{}}
	o.Agents = AgentRunner{Layout: o.Layout, Claude: c, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	o.Description = DescriptionInput{Text: goodDescription}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	o.Description = DescriptionInput{}
	first := c.last()
	if len(c.runs) != 1 || first.SessionID == "" || first.ResumeSession != "" || !strings.Contains(first.Prompt, "You are the UX prototype writer") {
		t.Fatalf("the first round must start a session with the full instructions: %+v", c.runs)
	}
	out.Reset()
	return o, c, &out
}

func feedbackRound(t *testing.T, o Options, feedback string) {
	t.Helper()
	o.Feedback = feedback
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

func wantContinued(t *testing.T, c *sessionClaude, id string) {
	t.Helper()
	if r := c.last(); r.ResumeSession != id || r.SessionID != "" || strings.Contains(r.Prompt, "You are the UX prototype writer") {
		t.Fatalf("the round must continue session %s without the full instructions: %+v", id, r)
	}
}

func wantNew(t *testing.T, c *sessionClaude, feedback string) {
	t.Helper()
	r := c.last()
	if r.SessionID == "" || r.ResumeSession != "" || !strings.Contains(r.Prompt, "You are the UX prototype writer") || !strings.Contains(r.Prompt, feedback) {
		t.Fatalf("the round must start a new session with the full instructions and the feedback: %+v", r)
	}
	for _, old := range c.runs[:len(c.runs)-1] {
		if old.SessionID == r.SessionID {
			t.Fatal("the new session has the id of an earlier one")
		}
	}
}

// Each feedbackRound is a new kickoff run with only what is on disk.
func TestSession_LaterRunsContinueWithTheFeedbackAndTheChangedFiles(t *testing.T) {
	o, c, out := newSessionFlow(t)
	id := c.last().SessionID
	c.edit = func() {
		write(t, c.root, PrototypeDir+"/list.html", "list")
		write(t, c.root, PrototypeDir+"/old.html", "old")
	}
	feedbackRound(t, o, "make the title blue")
	wantContinued(t, c, id)
	if p := c.last().Prompt; !strings.Contains(p, "make the title blue") || !strings.Contains(p, "None: every prototype file is as you left it.") {
		t.Errorf("prompt: %s", p)
	}
	if !strings.Contains(out.String(), "continues the Claude session") {
		t.Errorf("output: %s", out)
	}

	write(t, c.root, PrototypeDir+"/list.html", "list, by hand")
	write(t, c.root, PrototypeDir+"/own.png", "mine")
	write(t, c.root, PrototypeDir+"/.DS_Store", "system")
	if err := os.Remove(o.Layout.Abs(PrototypeDir + "/old.html")); err != nil {
		t.Fatal(err)
	}
	feedbackRound(t, o, "add a footer")
	wantContinued(t, c, id)
	p := c.last().Prompt
	if want := "\n- docs/prototype/list.html\n- docs/prototype/old.html (removed)\n- docs/prototype/own.png\n"; !strings.HasSuffix(p, want) {
		t.Errorf("prompt must end with %q: %s", want, p)
	}
	if strings.Contains(p, "title blue") {
		t.Errorf("the feedback of the round before is sent again: %s", p)
	}
}

// reviewer answers like the review page.
type reviewer struct{ replies []Reply }

func (r *reviewer) Review(context.Context, Review) (Reply, error) {
	reply := r.replies[0]
	r.replies = r.replies[1:]
	return reply, nil
}

func TestSession_RoundsAtTheCheckpointContinue(t *testing.T) {
	for name, set := range map[string]func(*Options){
		"terminal": func(o *Options) { o.Interactive, o.Stdin = true, strings.NewReader("add a footer\nand a header\n\n") },
		"the page": func(o *Options) {
			o.Reviewer = &reviewer{[]Reply{{Answer: AnswerFeedback, Feedback: "add a footer"}, {Answer: AnswerFeedback, Feedback: "and a header"}, {Answer: AnswerStop}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, out := newSessionFlow(t)
			id := c.last().SessionID
			set(&o)
			if err := Run(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			wantContinued(t, c, id)
			if len(c.runs) != 3 || c.runs[1].ResumeSession != id || strings.Count(out.String(), "continues the Claude session") != 2 {
				t.Fatalf("runs %+v\n%s", c.runs, out)
			}
		})
	}
}

func TestSession_NewOneWhenItCannotBeContinued(t *testing.T) {
	for name, tc := range map[string]struct {
		lose func(*testing.T, Options, *sessionClaude)
		says string
		runs int
	}{
		"removed session": {func(_ *testing.T, _ Options, c *sessionClaude) { c.known = map[string]bool{} }, "claude no longer has it on this computer", 3},
		"another computer": {func(t *testing.T, o Options, _ *sessionClaude) {
			if err := os.RemoveAll(o.Layout.Abs(".gh-optivem")); err != nil {
				t.Fatal(err)
			}
		}, "There is no Claude session of an earlier round to continue on this computer", 2},
		"damaged file": {func(t *testing.T, o Options, _ *sessionClaude) {
			write(t, o.Layout.Root, PrototypeSession, `{"session_id":"--help"}`)
		}, PrototypeSession + " can't be read", 2},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, out := newSessionFlow(t)
			tc.lose(t, o, c)
			feedbackRound(t, o, "add a footer")
			wantNew(t, c, "add a footer")
			if len(c.runs) != tc.runs || !strings.Contains(out.String(), tc.says) || !strings.Contains(out.String(), "A new session starts") {
				t.Fatalf("%d runs\n%s", len(c.runs), out)
			}
			id := c.last().SessionID
			feedbackRound(t, o, "and a header")
			wantContinued(t, c, id)
		})
	}
}

func TestSession_AnotherFailureIsReportedAndTheSessionStays(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	id := c.last().SessionID
	c.fail = errors.New("the usage limit is reached")
	o.Feedback = "add a footer"
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "the usage limit is reached") {
		t.Fatalf("err = %v", err)
	}
	if len(c.runs) != 2 {
		t.Fatalf("a failed round must not start a new session: %+v", c.runs)
	}
	// What the failed round did write is named: the agent may not know it.
	feedbackRound(t, o, "add a footer")
	wantContinued(t, c, id)
	if !strings.HasSuffix(c.last().Prompt, "\n- docs/prototype/index.html\n") {
		t.Errorf("prompt: %s", c.last().Prompt)
	}
}

func TestSession_AFailedNewSessionIsNotStored(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	c.known = map[string]bool{}
	c.fail = errors.New("no network")
	o.Feedback = "add a footer"
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "no network") {
		t.Fatalf("err = %v", err)
	}
	if ok, err := fileExists(o.Layout.Abs(PrototypeSession)); ok || err != nil {
		t.Fatalf("stored = %v, %v", ok, err)
	}
	feedbackRound(t, o, "add a footer")
	wantNew(t, c, "add a footer")
}

// The repo of the test has no .gitignore.
func TestSession_IsNeverSeenByGit(t *testing.T) {
	o, _, _ := newSessionFlow(t)
	if ok, err := fileExists(o.Layout.Abs(PrototypeSession)); !ok || err != nil {
		t.Fatalf("stored = %v, %v", ok, err)
	}
	if status := gitRun(t, o.Layout.Root, "status", "--porcelain", "-uall"); strings.Contains(status, ".gh-optivem") {
		t.Errorf("git sees the session:\n%s", status)
	}
}

func TestSession_StartingThePrototypeAgainBeginsANewOne(t *testing.T) {
	for name, set := range map[string]func(*Options){
		"from scratch": func(o *Options) { o.FromScratch, o.Yes = true, true },
		"from scratch with own mockups": func(o *Options) {
			o.FromScratch, o.Yes, o.Mockups, o.Feedback = true, true, zipOf(t, nil, "index.html", "own"), "add a footer"
		},
		"redo without feedback": func(*Options) {},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, _ := newSessionFlow(t)
			o.Redo = PhasePrototype
			set(&o)
			if err := Run(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			if len(c.runs) != 2 {
				t.Fatalf("%d runs", len(c.runs))
			}
			wantNew(t, c, o.Feedback)
		})
	}
}

func TestSession_WriteLimitsHoldInAContinuedRound(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	id := c.last().SessionID
	c.edit = func() { write(t, c.root, "README.md", "changed") }
	o.Feedback = "add a footer"
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("want an out-of-scope error naming README.md, got %v", err)
	}
	wantContinued(t, c, id)
	if s := c.last().HookSettings; !strings.Contains(s, clauderun.HookCommandName) || !strings.Contains(s, PrototypeDir) {
		t.Errorf("no write hook: %s", s)
	}
}

func TestSession_AChangedProductDescriptionIsNamed(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	id := c.last().SessionID
	feedbackRound(t, o, "add a footer")
	wantContinued(t, c, id)
	if p := c.last().Prompt; strings.Contains(p, ProductFile) || !strings.HasSuffix(p, "None: every prototype file is as you left it.\n") {
		t.Errorf("an unchanged description is named: %s", p)
	}

	write(t, c.root, ProductFile, productText(t, o)+"\nTeachers also take attendance.\n")
	o.Approve = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	o.Approve = false
	feedbackRound(t, o, "add a header")
	wantContinued(t, c, id)
	if p, want := c.last().Prompt, ProductFile+" changed since you last read it. Read it again"; !strings.Contains(p, want) {
		t.Errorf("prompt must say %q: %s", want, p)
	}

	// The round that was told has read it.
	feedbackRound(t, o, "and a list")
	wantContinued(t, c, id)
	if p := c.last().Prompt; strings.Contains(p, ProductFile) {
		t.Errorf("the description is named again: %s", p)
	}
}

func productText(t *testing.T, o Options) string {
	t.Helper()
	text, there, err := readDescription(o.Layout)
	if err != nil || !there {
		t.Fatalf("%s: there = %v, %v", ProductFile, there, err)
	}
	return text
}
