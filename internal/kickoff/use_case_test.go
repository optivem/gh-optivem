package kickoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/spec"
)

// useCaseDiagram is the list as the agent leaves it, with the diagram kickoff
// draws from it.
var useCaseDiagram = spec.ParseUseCaseList("| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Book Class | Classes | Member | None |\n| UC-003 Cancel Class | Classes | Member | None |\n").Render(spec.ParseSystemContext(contextFile))

func narrativeOf(id string) string { return strings.ReplaceAll(narrative, "UC-001", id) }
func storyOf(id, s string) string  { return strings.ReplaceAll(s, "UC-001", id) }

// useCaseTracker is a tracker whose Publish can fail before or after the
// ticket with a given title exists.
type useCaseTracker struct {
	fakePublisher
	failBefore, failAfter string
	failStatus            string // the ticket exists, but its status can't be set
	files                 []string
	finished              []string
}

func (p *useCaseTracker) Finish(_ context.Context, id string) error {
	if p.failStatus != "" {
		return errors.New("gh: no status")
	}
	p.finished = append(p.finished, id)
	return nil
}

func (p *useCaseTracker) Publish(_ context.Context, drafts []StoryDraft) ([]Created, error) {
	var out []Created
	for _, d := range drafts {
		if d.Title == p.failBefore {
			return out, errors.New("gh: offline")
		}
		c := Created{ID: string(rune('1' + len(p.created))), Title: d.Title, Covers: d.Covers}
		p.created, p.files = append(p.created, c), append(p.files, d.File)
		if d.Title == p.failAfter {
			return out, errors.New("gh: killed")
		}
		out = append(out, c)
		if d.Title == p.failStatus {
			return out, errors.New("gh: no status")
		}
	}
	return out, nil
}

type useCaseFlow struct {
	Options
	out     *bytes.Buffer
	ran     []string
	vars    map[string]string
	tracker *useCaseTracker
	onRun   func(name string, vars map[string]string)
}

// newUseCaseFlow is a git repo with an approved and committed diagram.
func newUseCaseFlow(t *testing.T) *useCaseFlow {
	t.Helper()
	f := &useCaseFlow{out: &bytes.Buffer{}, tracker: &useCaseTracker{fakePublisher: fakePublisher{closed: map[string]bool{}}}}
	o, _, root := newCommitFlow(t, f.out, "")
	o.Publisher = f.tracker
	f.Options = o
	write(t, root, ProductFile, goodDescription)
	write(t, root, "docs/prototype/index.html", "proto")
	write(t, root, o.Layout.DiagramFile(), useCaseDiagram)
	if err := approved(t, o.Layout, PhasePrototype, PhaseDiagram).Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", "docs", ProgressFile)
	gitRun(t, root, "commit", "-q", "-m", "diagram", "--", "docs", ProgressFile)
	f.onRun = func(name string, vars map[string]string) {
		id := vars[useCaseVar]
		said := "\n" + strings.ReplaceAll(vars["feedback"], noFeedback, "")
		switch name {
		case AgentShortWriter:
			write(t, root, shortFileOf(id), shortOf(id, "")+said)
			return
		case AgentPrototyper:
			drawMockup(t, root, id, said)
			return
		case AgentUseCaseWriter:
			write(t, root, "docs/use-cases/"+id+"-book.md", narrativeOf(id)+said)
			return
		}
		write(t, root, vars["stories-dir"]+"/001-book.md", storyOf(id, goodStory))
		write(t, root, vars["stories-dir"]+"/002-full.md", storyOf(id, goodStory2))
	}
	f.Agents = agentFunc(func(name string, vars map[string]string) error {
		if _, _, err := RenderAgent(name, vars); err != nil {
			t.Error(err)
		}
		f.ran, f.vars = append(f.ran, name), vars
		f.onRun(name, vars)
		return nil
	})
	return f
}

func shortFileOf(id string) string { return "docs/use-cases/short-narratives/" + id + "-book.md" }

// shortOf is a short narrative; more goes in its front matter.
func shortOf(id, more string) string {
	return "---\nid: " + id + "\ntitle: Book Class\n" + more + "---\n\n# " + id + " Book Class\n\n## Main scenario\n1. Member books.\n"
}

// newFinalFlow is newUseCaseFlow whose use cases are at their final narrative:
// their short ones are approved, and change no screen.
func newFinalFlow(t *testing.T) *useCaseFlow {
	t.Helper()
	f := newUseCaseFlow(t)
	f.approveShorts(t, "UC-001", "UC-003")
	return f
}

func (f *useCaseFlow) approveShorts(t *testing.T, ids ...string) {
	t.Helper()
	prog := mustLoadProgress(t, f.Layout)
	for _, id := range ids {
		write(t, f.Layout.Root, shortFileOf(id), shortOf(id, screensUnchanged+"\n"))
		if err := prog.approveShort(f.Layout, id, shortFileOf(id), "tester", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := prog.Save(f.Layout); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.Layout.Root, "add", "docs", ProgressFile)
	gitRun(t, f.Layout.Root, "commit", "-q", "-m", "short narratives", "--", "docs", ProgressFile)
}

type useCaseRun func(context.Context, Options, string) error

// run runs one command with the answers typed and returns what it printed.
func (f *useCaseFlow) run(run useCaseRun, id, answers string) (string, error) {
	f.out.Reset()
	o := f.Options
	o.Stdin = strings.NewReader(answers)
	err := run(context.Background(), o, id)
	return f.out.String(), err
}

func (f *useCaseFlow) mustRun(t *testing.T, run useCaseRun, id, answers string) string {
	t.Helper()
	out, err := f.run(run, id, answers)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return out
}

func wantRefusal(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("not refused, want %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("refusal %q lacks %q", err, p)
		}
	}
}

func TestNarrative_WritesApprovesAndCommitsOneUseCase(t *testing.T) {
	f := newFinalFlow(t)
	root := f.Layout.Root
	write(t, root, "docs/use-cases/UC-001-other.md", narrative) // not approved
	out := f.mustRun(t, RunNarrative, "UC-003", "also show the price\ny\n")

	if strings.Join(f.ran, ",") != AgentUseCaseWriter+","+AgentUseCaseWriter || f.vars[useCaseVar] != "UC-003" {
		t.Fatalf("ran %v with %v", f.ran, f.vars)
	}
	for _, want := range []string{"UC-003.2: A full class is refused.", "What do you think of the final narrative of UC-003?", "also show the price", "gh optivem use-case stories UC-003"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	prog := mustLoadProgress(t, f.Layout)
	if len(prog.UseCases) != 1 || prog.UseCases["UC-003"].By != "tester" || len(prog.Approvals) != 3 {
		t.Fatalf("progress = %+v", prog)
	}
	if got := gitRun(t, root, "log", "-1", "--format=%s"); got != "Kickoff: approve UC-003 final narrative" {
		t.Errorf("commit = %q", got)
	}
	files := gitRun(t, root, "show", "--format=", "--name-only", "--no-renames", "HEAD")
	// The sample made room, so its renumbering is in; nothing unapproved is.
	for _, want := range []string{"docs/use-cases/UC-003-book.md", ProgressFile, "UC-001-greet-user", "UC-000-greet-user", "system-test/greet.ts"} {
		if !strings.Contains(files, want) {
			t.Errorf("commit lacks %s:\n%s", want, files)
		}
	}
	for _, not := range []string{"UC-001-other.md", "staged.txt", "own.ts"} {
		if strings.Contains(files, not) {
			t.Errorf("commit holds %s:\n%s", not, files)
		}
	}

	if out = f.mustRun(t, RunNarrative, "UC-003", ""); len(f.ran) != 2 || !strings.Contains(out, "UC-003 is approved") {
		t.Errorf("an approved use case ran an agent (%v) or was not named:\n%s", f.ran, out)
	}
}

func TestNarrative_ContinuesAfterAStop(t *testing.T) {
	f := newFinalFlow(t)
	if out := f.mustRun(t, RunNarrative, "UC-003", "\n"); !strings.Contains(out, "Re-run `gh optivem use-case narrative UC-003`") {
		t.Errorf("stop does not say how to continue:\n%s", out)
	}
	if len(mustLoadProgress(t, f.Layout).UseCases) != 0 {
		t.Fatal("a stop approved the use case")
	}
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	if len(f.ran) != 1 || len(mustLoadProgress(t, f.Layout).UseCases) != 1 {
		t.Fatalf("the second run must only ask: ran %v", f.ran)
	}
}

func TestNarrative_ApproveFlagTakesOnlyTextThatWasThere(t *testing.T) {
	f := newFinalFlow(t)
	f.Interactive, f.Approve = false, true
	if out := f.mustRun(t, RunNarrative, "UC-003", ""); !strings.Contains(out, "--approve is not used") || len(mustLoadProgress(t, f.Layout).UseCases) != 0 {
		t.Fatalf("new text was approved unseen:\n%s", out)
	}
	f.mustRun(t, RunNarrative, "UC-003", "")
	if len(mustLoadProgress(t, f.Layout).UseCases) != 1 {
		t.Fatal("--approve did not approve the text that was there")
	}
}

func TestNarrative_Refuses(t *testing.T) {
	f := newFinalFlow(t)
	_, err := f.run(RunNarrative, "UC-009", "") // not in the list
	wantRefusal(t, err, "not in the use case diagram", "UC-001, UC-003", "gh optivem use-case")

	write(t, f.Layout.Root, f.Layout.DiagramFile(), useCaseDiagram+"edited")
	_, err = f.run(RunNarrative, "UC-003", "")
	wantRefusal(t, err, "diagram is not approved yet", "`gh optivem kickoff`")
	if len(f.ran) != 0 {
		t.Errorf("a refusal ran %v", f.ran)
	}
}

func TestStories_CreatesTheTicketsOfOneUseCase(t *testing.T) {
	f := newFinalFlow(t)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	var asked string
	f.Confirm = func(q string) (bool, error) { asked = q; return true, nil }
	out := f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if asked != createStoriesQuestion || len(f.tracker.created) != 2 || f.tracker.files[0] != "uc-003-001-book.md" {
		t.Fatalf("asked %q, created %v from %v", asked, f.tracker.created, f.tracker.files)
	}
	for _, want := range []string{"covers UC-003.1", "Then the booking is confirmed", "Created 2 Refuse a full class", "gh optivem implement 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if there, _ := fileExists(f.Layout.Abs(useCaseDrafts("UC-003"))); there {
		t.Error("the drafts are still there")
	}
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "open stories", "1 Book a class", "2 Refuse a full class", "gh optivem implement 1")

	// A built story takes its criterion out of the use case, while the other is open.
	f.tracker.closed["1"] = true
	built := strings.Replace(narrativeOf("UC-003"), "- UC-003.1: A class is booked.\n", "", 1)
	write(t, f.Layout.Root, "docs/use-cases/UC-003-book.md", built)
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "open stories", "gh optivem implement 2")
	if strings.Contains(err.Error(), "Book a class") {
		t.Errorf("a closed story is listed: %v", err)
	}
	// With both closed, only what is not built yet needs a story.
	f.tracker.closed["2"] = true
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.onRun = func(_ string, vars map[string]string) {
		write(t, f.Layout.Root, vars["stories-dir"]+"/001-again.md", storyOf("UC-003", goodStory2))
	}
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.tracker.created) != 3 {
		t.Errorf("created %v", f.tracker.created)
	}
}

func TestStories_Refuses(t *testing.T) {
	f := newFinalFlow(t)
	next := "gh optivem use-case narrative UC-003"
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "not written yet", next)
	f.mustRun(t, RunNarrative, "UC-003", "\n")
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "not approved yet", next)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	write(t, f.Layout.Root, "docs/use-cases/UC-003-book.md", narrativeOf("UC-003")+"\nedited\n")
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "changed since its approval by tester", next)
	write(t, f.Layout.Root, "docs/use-cases/UC-003-book.md", "---\nid: UC-003\ntitle: Cancel\n---\nAll built.\n")
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "no criteria left to build", next)
	if len(f.ran) != 1 {
		t.Errorf("a refusal ran an agent: %v", f.ran)
	}
}

func TestStories_DraftsMustCoverThisUseCaseOnly(t *testing.T) {
	f := newFinalFlow(t)
	write(t, f.Layout.Root, "docs/use-cases/UC-001-other.md", narrative)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.onRun = func(_ string, vars map[string]string) {
		write(t, f.Layout.Root, vars["stories-dir"]+"/001-book.md", strings.Replace(storyOf("UC-003", goodStory), "with free seats", "booked as in UC-001", 1))
	}
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "001-book.md: names UC-001", "not covered by any story: UC-003.2", "gh optivem use-case stories UC-003")
	if strings.Contains(err.Error(), "UC-001.1") {
		t.Errorf("only the criteria of UC-003 count: %v", err)
	}
	// Fixed by hand, the same command goes on without the agent.
	dir := useCaseDrafts("UC-003")
	write(t, f.Layout.Root, dir+"/001-book.md", storyOf("UC-003", goodStory))
	write(t, f.Layout.Root, dir+"/002-full.md", storyOf("UC-003", goodStory2))
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.ran) != 2 || len(f.tracker.created) != 2 {
		t.Errorf("ran %v, created %v", f.ran, f.tracker.created)
	}
}

func TestStories_ContinuesAfterANoAndAFailure(t *testing.T) {
	f := newFinalFlow(t)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	answer := false
	f.Confirm = func(string) (bool, error) { return answer, nil }
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "no stories created", "gh optivem use-case stories UC-003")
	answer = true
	f.tracker.failBefore = "Refuse a full class"
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "1 of 2 stories created", "gh: offline", "gh optivem use-case stories UC-003")
	// This time the ticket is created, but the command never hears of it.
	f.tracker.failBefore, f.tracker.failAfter = "", "Refuse a full class"
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "gh: killed")
	f.tracker.failAfter = ""
	out := f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.tracker.created) != 2 || len(f.ran) != 2 || !strings.Contains(out, "2 of the 2 stories") {
		t.Fatalf("created %v, ran %v\n%s", f.tracker.created, f.ran, out)
	}
}

func TestStories_MovesDraftsFromBeforeTheLatestApprovalAside(t *testing.T) {
	f := newFinalFlow(t)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.Confirm = func(string) (bool, error) { return false, nil }
	if _, err := f.run(RunUseCaseStories, "UC-003", ""); err == nil {
		t.Fatal("declined, want an error")
	}
	f.Feedback = "add the price"
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.Feedback, f.Confirm = "", nil
	out := f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if !strings.Contains(out, "from before its latest approval: moved to") || strings.Join(f.ran, ",") != strings.Join([]string{AgentUseCaseWriter, AgentStoryWriter, AgentUseCaseWriter, AgentStoryWriter}, ",") {
		t.Fatalf("ran %v\n%s", f.ran, out)
	}
	old, err := filepath.Glob(f.Layout.Abs(StoriesDraft + "-old-*-UC-003/001-book.md"))
	if err != nil || len(old) != 1 {
		t.Errorf("old drafts = %v, %v", old, err)
	}
}

func TestStories_TakesTheApprovalOfAnEarlierKickoff(t *testing.T) {
	f := newUseCaseFlow(t)
	l := f.Layout
	write(t, l.Root, "docs/use-cases/UC-001-book.md", narrative)
	write(t, l.Root, "docs/use-cases/UC-003-cancel.md", narrativeOf("UC-003"))
	if err := earlierKickoff(t, l).Save(l); err != nil {
		t.Fatal(err)
	}
	f.mustRun(t, RunUseCaseStories, "UC-001", "")
	// Building UC-001 changes it; UC-003 stays approved.
	write(t, l.Root, "docs/use-cases/UC-001-book.md", strings.Replace(narrative, "- UC-001.1: A class is booked.\n", "", 1))
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.tracker.created) != 4 {
		t.Fatalf("created %v", f.tracker.created)
	}
}

func TestUseCase_RunsBothStepsInOrder(t *testing.T) {
	f := newFinalFlow(t)
	if out := f.mustRun(t, RunUseCase, "UC-003", "\n"); len(f.ran) != 1 || !strings.Contains(out, "Re-run `gh optivem use-case UC-003`") {
		t.Fatalf("a stop must end before the stories: ran %v\n%s", f.ran, out)
	}
	f.mustRun(t, RunUseCase, "UC-003", "y\n")
	if strings.Join(f.ran, ",") != AgentUseCaseWriter+","+AgentStoryWriter || len(f.tracker.created) != 2 {
		t.Errorf("ran %v, created %v", f.ran, f.tracker.created)
	}
}

func TestAgentRunner_LimitsARunToOneUseCase(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	for _, tc := range []struct {
		agent, dir, good, bad string
	}{
		{AgentShortWriter, "docs/use-cases/short-narratives", shortFileOf("UC-003"), shortFileOf("UC-001")},
		{AgentUseCaseWriter, "docs/use-cases", "docs/use-cases/UC-003-cancel.md", "docs/use-cases/UC-001-book.md"},
		{AgentStoryWriter, StoriesDraft + "/UC-003", StoriesDraft + "/UC-003/001-a.md", StoriesDraft + "/001-a.md"},
	} {
		scope := useCaseWriteScope(l, tc.agent, "UC-003")
		if bad := outOfScope(nil, map[string]string{tc.good: "x", tc.bad: "x"}, scope); strings.Join(bad, ",") != tc.bad {
			t.Errorf("%s: out of scope = %v", tc.agent, bad)
		}
		snap := map[string]string{}
		fc := &fakeClaude{edit: func() { snap[tc.bad] = "x" }}
		r := AgentRunner{Layout: l, Claude: fc, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Snapshot: func(string) (map[string]string, error) {
			c := map[string]string{}
			for k, v := range snap {
				c[k] = v
			}
			return c, nil
		}}
		err := r.Run(context.Background(), tc.agent, useCaseVars(l, "UC-003", "", ""))
		if tc.agent == AgentUseCaseWriter && (err == nil || !strings.Contains(err.Error(), tc.bad)) {
			t.Errorf("%s wrote %s: %v", tc.agent, tc.bad, err)
		}
		if !strings.Contains(fc.settings[0], scope[0]) {
			t.Errorf("%s: the hook does not get %v: %s", tc.agent, scope, fc.settings[0])
		}
	}
	policy := clauderun.PathPolicy{Root: l.Root, Write: useCaseWriteScope(l, AgentUseCaseWriter, "UC-003")}
	for file, want := range map[string]bool{"UC-003-cancel.md": true, "UC-001-book.md": false, "../../" + AgentReplies: true} {
		in, err := json.Marshal(map[string]any{"tool_name": "Write", "cwd": l.Root, "tool_input": map[string]any{"file_path": l.Abs("docs/use-cases/" + file)}})
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := policy.Decide(in); ok != want {
			t.Errorf("the hook allows %s: %v", file, ok)
		}
	}
}

func TestMarkdownPublisher_ReadsTitleAndCriteriaBack(t *testing.T) {
	p := MarkdownPublisher{BoardDir: t.TempDir()}
	d, err := parseDraft("uc-003-001-book.md", storyOf("UC-003", goodStory))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(context.Background(), []StoryDraft{d}); err != nil {
		t.Fatal(err)
	}
	open, err := p.Open(context.Background())
	if err != nil || len(open) != 1 || open[0].Title != "Book a class" || strings.Join(open[0].Covers, ",") != "UC-003.1" {
		t.Fatalf("open = %+v, %v", open, err)
	}
	if err := os.MkdirAll(filepath.Join(p.BoardDir, "done"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(p.BoardDir, "acceptance-criteria-approved", open[0].ID+".md"), filepath.Join(p.BoardDir, "done", open[0].ID+".md")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(context.Background(), []StoryDraft{d}); err == nil {
		t.Error("a done story's name was used again")
	}
}

func TestTicketCovers(t *testing.T) {
	for body, want := range map[string]string{
		goodStory[len("# Book a class\n"):] + "  # like UC-004.1\n": "UC-001.1",
		"Free text about UC-002.3":                                  "UC-002.3",
		"nothing":                                                   "",
	} {
		if got := strings.Join(ticketCovers(body), ","); got != want {
			t.Errorf("%q covers %q, want %q", body, got, want)
		}
	}
}

func TestParseUseCaseID(t *testing.T) {
	if id, err := ParseUseCaseID("uc-003"); err != nil || id != "UC-003" {
		t.Errorf("got %q, %v", id, err)
	}
	for _, bad := range []string{"", "3", "UC-003.1", "../UC-003"} {
		if _, err := ParseUseCaseID(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func shopSample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("testdata/shop-sample.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The user's first use case can be "Place Order" too.
func TestUseCase_KeepsTheUsersOwnFileNamedLikeTheSample(t *testing.T) {
	own := narrativeOf("UC-001") + "\nMine.\n"
	for name, tc := range map[string]struct {
		text, answers, refusal string
		sample                 bool
	}{
		"the user's own":     {text: own, answers: "y\n"},
		"the shop sample":    {text: shopSample(t), answers: "y\n", sample: true},
		"with CRLF":          {text: strings.ReplaceAll(shopSample(t), "\n", "\r\n"), answers: "y\n", sample: true},
		"the sample, edited": {text: shopSample(t) + "- UC-001.15: Mine.\n", refusal: "may be yours or the shop sample's"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUseCaseFlow(t)
			file := f.Layout.sampleUseCaseFile()
			write(t, f.Layout.Root, file, tc.text)
			_, err := f.run(RunNarrative, "UC-001", tc.answers)
			if tc.refusal != "" {
				wantRefusal(t, err, tc.refusal, file)
			} else if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(f.Layout.Abs(file))
			if kept := err == nil && string(got) == tc.text; kept == tc.sample {
				t.Errorf("kept = %v, content now %q, %v", kept, got, err)
			}
			if ran := len(f.ran) > 0; ran != tc.sample {
				t.Errorf("ran %v", f.ran)
			}
			if err := prepareSampleUseCases(f.Layout); err != nil {
				t.Fatal(err)
			}
			if there, _ := fileExists(f.Layout.Abs(file)); there == tc.sample {
				t.Errorf("kickoff's own preparation: file there = %v", there)
			}
			if !tc.sample && tc.refusal == "" {
				f.mustRun(t, RunUseCaseStories, "UC-001", "")
			}
		})
	}
}

func TestStories_FinishesATicketWithoutAStatus(t *testing.T) {
	f := newFinalFlow(t)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.tracker.failStatus = "Refuse a full class"
	for range 2 { // still offline the second time
		_, err := f.run(RunUseCaseStories, "UC-003", "")
		wantRefusal(t, err, "2", "gh: no status", "gh optivem use-case stories UC-003")
	}
	f.tracker.failStatus = ""
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.tracker.created) != 2 || strings.Join(f.tracker.finished, ",") != "2" {
		t.Errorf("created %v, finished %v", f.tracker.created, f.tracker.finished)
	}
}

func TestStories_FinishesATicketItOnlyKnowsByItsTitle(t *testing.T) {
	f := newFinalFlow(t)
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.tracker.failAfter = "Refuse a full class"
	if _, err := f.run(RunUseCaseStories, "UC-003", ""); err == nil {
		t.Fatal("want the failure")
	}
	f.tracker.failAfter = ""
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.tracker.created) != 2 || strings.Join(f.tracker.finished, ",") != "2" {
		t.Errorf("created %v, finished %v", f.tracker.created, f.tracker.finished)
	}
}

type ghFunc func(args string) (string, error)

func (f ghFunc) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	out, err := f(strings.Join(args, " "))
	return []byte(out), err
}

func TestGitHubPublisher_FinishSetsOnlyAMissingStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		issue string
		set   bool
	}{
		"no status":     {`{"number":7,"state":"open","labels":[{"name":"kickoff"}]}`, true},
		"being built":   {`{"number":7,"state":"open","labels":[{"name":"status: in-progress"}]}`, false},
		"done meantime": {`{"number":7,"state":"closed","labels":[]}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			set := false
			p := GitHubPublisher{Repo: "o/r", GH: ghFunc(func(args string) (string, error) {
				set = set || strings.Contains(args, "PATCH")
				return tc.issue, nil
			})}
			if err := p.Finish(context.Background(), "7"); err != nil || set != tc.set {
				t.Errorf("set = %v, %v", set, err)
			}
		})
	}
}

// outdatedUseCases is a kickoff whose prototype was replaced after UC-001 and
// UC-003 were written, with a new diagram approved since.
func outdatedUseCases(t *testing.T) *useCaseFlow {
	t.Helper()
	f := newUseCaseFlow(t)
	l := f.Layout
	write(t, l.Root, "docs/use-cases/UC-001-book.md", narrative)
	write(t, l.Root, "docs/use-cases/UC-003-book.md", narrativeOf("UC-003"))
	prog := mustLoadProgress(t, l)
	if err := prog.markOldPrototype(l); err != nil {
		t.Fatal(err)
	}
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestNarrative_SaysThatItComesFromReplacedPrototype(t *testing.T) {
	const notice = "from an earlier prototype"
	f := outdatedUseCases(t)
	f.Approve, f.Interactive = true, false
	_, err := f.run(RunNarrative, "UC-003", "")
	wantRefusal(t, err, notice, "--approve", "gh optivem use-case narrative UC-003 --feedback")
	f.Approve, f.Interactive = false, true
	out := f.mustRun(t, RunNarrative, "UC-003", "\n")
	if at := strings.Index(out, notice); at < 0 || at > strings.Index(out, "What do you think") || len(f.ran) != 0 {
		t.Errorf("no notice before the question, or an agent ran (%v):\n%s", f.ran, out)
	}
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	if out = f.mustRun(t, RunNarrative, "UC-003", ""); strings.Contains(out, notice) {
		t.Errorf("still marked after its approval:\n%s", out)
	}
	// Only that one is cleared; writing it again clears the other.
	f.Feedback = "bring it in line"
	if out = f.mustRun(t, RunNarrative, "UC-001", "\n"); !strings.Contains(f.vars["feedback"], "prototype changed") {
		t.Errorf("the agent is not told: %q", f.vars["feedback"])
	}
	f.Feedback = ""
	if out = f.mustRun(t, RunNarrative, "UC-001", "\n"); strings.Contains(out, notice) {
		t.Errorf("still marked after it was written again:\n%s", out)
	}
	f.Approve = true
	f.mustRun(t, RunNarrative, "UC-001", "")
}

// A use case written now comes from the current prototype, also when an earlier
// kickoff left its use cases marked as outdated.
func TestNarrative_NewUseCaseIsNotFromReplacedPrototype(t *testing.T) {
	const notice = "from an earlier prototype"
	f := outdatedUseCases(t)
	if err := os.Remove(f.Layout.Abs("docs/use-cases/UC-003-book.md")); err != nil {
		t.Fatal(err)
	}
	f.approveShorts(t, "UC-003")
	f.mustRun(t, RunNarrative, "UC-003", "\n") // written, and stopped at the question
	f.Approve, f.Interactive = true, false
	if out := f.mustRun(t, RunNarrative, "UC-003", ""); strings.Contains(out, notice) || !strings.Contains(out, "Approved the final narrative of UC-003") {
		t.Errorf("not approved as current:\n%s", out)
	}
	_, err := f.run(RunNarrative, "UC-001", "")
	wantRefusal(t, err, notice, "--approve")
}

// The approval's commit would miss the file.
func TestNarrative_IsNotApprovedWhenGitIgnoresIt(t *testing.T) {
	const file = "docs/use-cases/UC-003-book.md"
	f := newUseCaseFlow(t)
	write(t, f.Layout.Root, file, narrativeOf("UC-003"))
	write(t, f.Layout.Root, ".git/info/exclude", "UC-003-*.md\n")
	f.Approve, f.Interactive = true, false
	_, err := f.run(RunNarrative, "UC-003", "")
	wantRefusal(t, err, "the final narrative of UC-003 is not approved", "git ignores "+file)
	if prog := mustLoadProgress(t, f.Layout); len(prog.UseCases) != 0 {
		t.Errorf("approved: %+v", prog.UseCases)
	}
}

func TestUseCase_SaysWhyKickoffsApprovalNoLongerCounts(t *testing.T) {
	f := newUseCaseFlow(t)
	l := f.Layout
	write(t, l.Root, "docs/use-cases/UC-001-book.md", narrative)
	write(t, l.Root, "docs/use-cases/UC-003-book.md", narrativeOf("UC-003"))
	prog := mustLoadProgress(t, l)
	prog.Approvals["use-cases"] = Approval{By: "anna", At: "2026-12-01T10:00:00Z", Fingerprint: "sha256:other"}
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	const why = "kickoff's approval of the use cases by anna at 2026-12-01T10:00:00Z no longer counts, because files changed since"
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, why, "gh optivem use-case narrative UC-003")
	if out := f.mustRun(t, RunNarrative, "UC-003", "\n"); !strings.Contains(out, why) {
		t.Errorf("not said:\n%s", out)
	}
}

func TestDraftFileNames_NamesTheFolderItWasGiven(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{dir, filepath.Join(dir, "none")} {
		if _, err := draftFileNames(d, useCaseDrafts("UC-003")); err == nil || !strings.Contains(err.Error(), StoriesDraft+"/UC-003") {
			t.Errorf("error = %v", err)
		}
	}
}
