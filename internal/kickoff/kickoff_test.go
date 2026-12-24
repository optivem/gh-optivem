package kickoff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/spec"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const goodDescription = "A booking site for small yoga studios where members book and cancel classes."

const narrative = "---\nid: UC-001\ntitle: Book Class\n---\n\n# UC-001 Book Class\n\n## Main scenario\n1. Member books.\n\n- UC-001.1: A class is booked.\n\n## Extensions\n### 1a. Full\n- UC-001.2: A full class is refused.\n"

const goodStory = "# Book a class\n\n## Description\nA member books a class. Covers: UC-001.1\n\n## Acceptance Criteria\n@UC-001.1\nScenario: member books a class\n  Given a class with free seats\n  When a member books it\n  Then the booking is confirmed\n"

const goodStory2 = "# Refuse a full class\n\n## Description\nA full class is refused. Covers: UC-001.2\n\n## Acceptance Criteria\n@UC-001.2\nScenario: full class\n  Given a full class\n  When a member books it\n  Then the booking is refused\n"

func TestValidateDescription(t *testing.T) {
	for name, tc := range map[string]struct {
		in      string
		wantErr string
	}{
		"empty":     {"  \n", "empty"},
		"too short": {"a site", "too short"},
		"ok":        {goodDescription, ""},
		"too long":  {strings.Repeat("word ", 5000), "too long"},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateDescription(tc.in)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestCaptureDescriptionSharesValidationAcrossSources(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	file := filepath.Join(root, "in.txt")
	os.WriteFile(file, []byte("tiny"), 0o644)

	if err := CaptureDescription(l, DescriptionInput{Text: "tiny"}); err == nil {
		t.Fatal("flag text: want validation error")
	}
	if err := CaptureDescription(l, DescriptionInput{File: file}); err == nil {
		t.Fatal("file: want validation error")
	}
	if err := CaptureDescription(l, DescriptionInput{Prompt: func() (string, error) { return "tiny", nil }}); err == nil {
		t.Fatal("prompt: want validation error")
	}
	if err := CaptureDescription(l, DescriptionInput{}); err == nil {
		t.Fatal("no source: want error")
	}
	if err := CaptureDescription(l, DescriptionInput{Text: goodDescription, File: file}); err == nil {
		t.Fatal("both sources: want error")
	}
	if err := CaptureDescription(l, DescriptionInput{Text: goodDescription}); err != nil {
		t.Fatal(err)
	}
	if err := CaptureDescription(l, DescriptionInput{Text: goodDescription}); err == nil {
		t.Fatal("existing file must not be overwritten")
	}
}

func TestFingerprintStableAcrossLineEndingsAndChangesOnEdit(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	write(t, root, "docs/mockups/index.html", "<a>\n</a>\n")
	a, err := Fingerprint(l, PhaseMockup)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "docs/mockups/index.html", "<a>\r\n</a>\r\n")
	b, _ := Fingerprint(l, PhaseMockup)
	if a != b {
		t.Fatal("CRLF must not change the fingerprint")
	}
	write(t, root, "docs/mockups/two.html", "x")
	c, _ := Fingerprint(l, PhaseMockup)
	if a == c {
		t.Fatal("adding a file must change the fingerprint")
	}
	if _, err := Fingerprint(l, PhaseDiagram); err == nil {
		t.Fatal("missing diagram must be an error")
	}
}

func TestParseRedoPhase(t *testing.T) {
	for _, ok := range []string{"mockup", "use-case-diagram", "use-cases"} {
		if _, err := ParseRedoPhase(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"description", "remove-sample", "stories", "nonsense"} {
		if _, err := ParseRedoPhase(bad); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}

func approved(t *testing.T, l Layout, phases ...Phase) *Progress {
	t.Helper()
	p := &Progress{Approvals: map[string]Approval{}}
	for _, ph := range phases {
		if err := p.Approve(l, ph, "tester", time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestDetectDerivesFromFilesAndInvalidatesLaterApprovalsOnEdit(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	st, err := Detect(l, &Progress{Approvals: map[string]Approval{}}, Probes{})
	if err != nil || st.Next != PhaseDescription {
		t.Fatalf("empty repo: next=%q err=%v", st.Next, err)
	}

	write(t, root, ProductFile, goodDescription)
	write(t, root, "docs/mockups/index.html", "v1")
	write(t, root, Layout{}.DiagramFile(), "diagram v1")
	write(t, root, "docs/use-cases/UC-001-book.md", narrative)
	write(t, root, Layout{}.sampleUseCaseFile(), shopSample(t))

	prog := approved(t, l, PhaseMockup, PhaseDiagram, PhaseUseCases)
	st, _ = Detect(l, prog, Probes{})
	if st.Next != PhaseStories {
		t.Fatalf("all approved: next=%q, want %q\n%s", st.Next, PhaseStories, st.Describe())
	}

	write(t, root, "docs/mockups/index.html", "v2")
	st, _ = Detect(l, prog, Probes{})
	if st.Next != PhaseMockup {
		t.Fatalf("edited mockups: next=%q", st.Next)
	}
	if !strings.Contains(st.Status(PhaseMockup).Detail, "re-approval") {
		t.Fatalf("detail = %q", st.Status(PhaseMockup).Detail)
	}
	if st.Status(PhaseDiagram).Done || st.Status(PhaseUseCases).Done {
		t.Fatal("later approvals must be invalid once an earlier one is")
	}
}

func TestSampleUseCaseIsNotACountedNarrative(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	write(t, root, Layout{}.sampleUseCaseFile(), shopSample(t))
	files, _ := narrativeFiles(l)
	if len(files) != 0 {
		t.Fatalf("sample counted as narrative: %v", files)
	}
}

func TestProgressSaveLoadAndInvalidate(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	write(t, root, "docs/mockups/index.html", "v1")
	write(t, root, Layout{}.DiagramFile(), "d")
	prog := approved(t, l, PhaseMockup, PhaseDiagram)
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadProgress(l)
	if err != nil || len(loaded.Approvals) != 2 {
		t.Fatalf("loaded=%v err=%v", loaded, err)
	}
	loaded.Invalidate(PhaseMockup)
	if len(loaded.Approvals) != 0 {
		t.Fatalf("invalidate must drop later approvals too: %v", loaded.Approvals)
	}
	loaded.Save(l)
	if _, err := os.Stat(l.Abs(ProgressFile)); !os.IsNotExist(err) {
		t.Fatal("empty progress must remove the file")
	}
	write(t, root, ProgressFile, "approvals:\n  stories:\n    by: x\n")
	if _, err := LoadProgress(l); err == nil {
		t.Fatal("non-approval phase in progress file must be rejected")
	}
}

func TestRenderAgentFillsEveryPlaceholder(t *testing.T) {
	for _, name := range AgentNames {
		prompt, tuning, err := RenderAgent(name, agentVars(Layout{}, "make it blue"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if tuning.Model == "" || tuning.Effort == "" {
			t.Errorf("%s: tuning %+v", name, tuning)
		}
		if strings.Contains(prompt, "${") {
			t.Errorf("%s: unfilled placeholder", name)
		}
		if strings.HasPrefix(prompt, "---") {
			t.Errorf("%s: frontmatter leaked into the prompt", name)
		}
		if name != AgentStoryWriter && !strings.Contains(prompt, "make it blue") {
			t.Errorf("%s: feedback missing", name)
		}
	}
	prompt, _, _ := RenderAgent(AgentStoryWriter, agentVars(Layout{}, ""))
	if !strings.Contains(prompt, "Scenario") {
		t.Error("story-writer must embed the acceptance criteria format")
	}
}

func TestRenderAgentRejectsUnknownAndUnfilled(t *testing.T) {
	if _, _, err := RenderAgent("nope", nil); err == nil {
		t.Fatal("unknown agent must fail")
	}
	if _, _, err := RenderAgent(AgentPrototyper, map[string]string{}); err == nil {
		t.Fatal("unfilled placeholders must fail")
	}
}

func TestOutOfScope(t *testing.T) {
	before := map[string]string{"a.txt": "1"}
	after := map[string]string{"a.txt": "2", "docs/mockups/x.html": "h", "docs/other.md": "h"}
	got := outOfScope(before, after, []string{MockupsDir + "/"})
	if strings.Join(got, ",") != "a.txt,docs/other.md" {
		t.Fatalf("got %v", got)
	}
	if len(outOfScope(before, after, []string{"a.txt", "docs/"})) != 0 {
		t.Fatal("exact and prefix scopes must both allow")
	}
}

type fakeClaude struct {
	prompts  []string
	settings []string
	edit     func()
}

func (f *fakeClaude) Run(_ context.Context, o clauderun.RunOpts) (clauderun.RunResult, error) {
	f.prompts = append(f.prompts, o.Prompt)
	f.settings = append(f.settings, o.HookSettings)
	if f.edit != nil {
		f.edit()
	}
	return clauderun.RunResult{}, nil
}

func TestAgentRunnerEnforcesScope(t *testing.T) {
	root := t.TempDir()
	snap := map[string]string{}
	fc := &fakeClaude{edit: func() { snap["README.md"] = "changed" }}
	r := AgentRunner{Layout: Layout{Root: root}, Claude: fc, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		Snapshot: func(string) (map[string]string, error) {
			c := map[string]string{}
			for k, v := range snap {
				c[k] = v
			}
			return c, nil
		}}
	err := r.Run(context.Background(), AgentPrototyper, agentVars(Layout{}, ""))
	if err == nil || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("want out-of-scope error naming README.md, got %v", err)
	}
	if len(fc.prompts) != 1 {
		t.Fatal("agent must have run once")
	}
}

// optivem/gh-optivem#338: a kickoff agent runs with the PreToolUse path hook,
// whose write paths are the agent's write scope.
func TestAgentRunnerPassesWriteGuardHook(t *testing.T) {
	fc := &fakeClaude{}
	r := AgentRunner{Layout: Layout{Root: t.TempDir()}, Claude: fc, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		Snapshot: func(string) (map[string]string, error) { return map[string]string{}, nil }}
	if err := r.Run(context.Background(), AgentPrototyper, agentVars(Layout{}, "")); err != nil {
		t.Fatal(err)
	}
	if len(fc.settings) != 1 {
		t.Fatal("agent must have run once")
	}
	for _, want := range []string{"PreToolUse", clauderun.HookCommandName, `--write \"` + MockupsDir + `/\"`} {
		if !strings.Contains(fc.settings[0], want) {
			t.Errorf("hook settings %s lack %q", fc.settings[0], want)
		}
	}
}

func TestAgentRunnerKeepsUseCaseWriterOffTheDiagram(t *testing.T) {
	l := Layout{Root: t.TempDir(), UseCases: "docs/shared/specs/use-cases"}
	snap := map[string]string{}
	fc := &fakeClaude{edit: func() {
		snap[l.UseCasesRel()+"/UC-002-book.md"] = "new"
		snap[l.DiagramFile()] = "changed"
	}}
	r := AgentRunner{Layout: l, Claude: fc, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		Snapshot: func(string) (map[string]string, error) {
			c := map[string]string{}
			for k, v := range snap {
				c[k] = v
			}
			return c, nil
		}}
	err := r.Run(context.Background(), AgentUseCaseWriter, agentVars(l, ""))
	if err == nil || !strings.Contains(err.Error(), l.DiagramFile()) || strings.Contains(err.Error(), "UC-002-book.md") {
		t.Fatalf("want out-of-scope error naming only %s, got %v", l.DiagramFile(), err)
	}
}

type fakeAgents struct {
	root string
	ran  []string
	// onRun writes the agent's output.
	onRun func(name string)
}

func (f *fakeAgents) Run(_ context.Context, name string, _ map[string]string) error {
	f.ran = append(f.ran, name)
	f.onRun(name)
	return nil
}

func newFlowOptions(t *testing.T, root string, out *bytes.Buffer) (Options, *fakeAgents, *fakePublisher) {
	t.Helper()
	validateNarratives = func(Layout) error { return nil }
	t.Cleanup(func() { validateNarratives = nil })
	fa := &fakeAgents{root: root}
	fa.onRun = func(name string) {
		switch name {
		case AgentPrototyper:
			write(t, root, "docs/mockups/index.html", "proto")
		case AgentDiagramWriter:
			write(t, root, Layout{}.DiagramFile(), "diagram")
		case AgentUseCaseWriter:
			write(t, root, "docs/use-cases/UC-001-book.md", narrative)
		case AgentStoryWriter:
			write(t, root, StoriesDraft+"/001-book.md", goodStory)
			write(t, root, StoriesDraft+"/002-full.md", goodStory2)
		}
	}
	fp := &fakePublisher{}
	return Options{
		Layout: Layout{Root: root}, Stdout: out, Agents: fa, Publisher: fp,
		User: "tester", Now: func() time.Time { return time.Unix(0, 0) },
	}, fa, fp
}

type fakePublisher struct {
	created []Created
	closed  map[string]bool
}

func (p *fakePublisher) Publish(_ context.Context, d []StoryDraft) ([]Created, error) {
	for i, s := range d {
		p.created = append(p.created, Created{ID: string(rune('1' + i)), Title: s.Title})
	}
	return p.created, nil
}
func (p *fakePublisher) Finish(context.Context, string) error        { return nil }
func (p *fakePublisher) Existing(context.Context) ([]Created, error) { return p.created, nil }
func (p *fakePublisher) Open(context.Context) ([]Created, error) {
	var o []Created
	for _, c := range p.created {
		if !p.closed[c.ID] {
			o = append(o, c)
		}
	}
	return o, nil
}

func TestRunNonInteractiveStopsAtEachCheckpointAndResumes(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	o, fa, _ := newFlowOptions(t, root, &out)
	o.Description = DescriptionInput{Text: goodDescription}
	ctx := context.Background()

	if err := Run(ctx, o); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fa.ran, ",") != AgentPrototyper {
		t.Fatalf("first run ran %v", fa.ran)
	}
	o.Description = DescriptionInput{}

	// re-run without approval: no new agent run
	if err := Run(ctx, o); err != nil || len(fa.ran) != 1 {
		t.Fatalf("re-run must not regenerate: ran=%v err=%v", fa.ran, err)
	}
	o.Approve = true
	if err := Run(ctx, o); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fa.ran, ",") != AgentPrototyper+","+AgentDiagramWriter {
		t.Fatalf("after approve ran %v", fa.ran)
	}
	if _, err := os.Stat(filepath.Join(root, ProgressFile)); err != nil {
		t.Fatal("approval must be recorded")
	}
}

func TestRunFullFlowThroughStoriesAndAutopilot(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	o, fa, fp := newFlowOptions(t, root, &out)
	write(t, root, Layout{}.sampleUseCaseFile(), shopSample(t))
	o.Description = DescriptionInput{Text: goodDescription}
	var implemented []string
	o.Implement = func(_ context.Context, s Created) error {
		implemented = append(implemented, s.ID)
		return nil
	}
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		o.Approve = true
		if err := Run(ctx, o); err != nil {
			t.Fatalf("run %d: %v\n%s", i, err, out.String())
		}
	}
	if len(fp.created) != 2 {
		t.Fatalf("stories created = %v\nran %v\n%s", fp.created, fa.ran, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(Layout{}.sampleUseCaseFile()))); !os.IsNotExist(err) {
		t.Fatal("sample use case must be deleted before the narratives are written")
	}
	o.Approve = false
	o.Autopilot = true
	if err := Run(ctx, o); err != nil {
		t.Fatal(err)
	}
	if strings.Join(implemented, ",") != "1,2" {
		t.Fatalf("autopilot implemented %v", implemented)
	}
}

func TestAutopilotStopsOnFailureAndResumesWithRemaining(t *testing.T) {
	fp := &fakePublisher{created: []Created{{ID: "1", Title: "a"}, {ID: "2", Title: "b"}, {ID: "3", Title: "c"}}, closed: map[string]bool{}}
	var out bytes.Buffer
	var ran []string
	o := Options{Stdout: &out, Publisher: fp}
	o.Implement = func(_ context.Context, s Created) error {
		ran = append(ran, s.ID)
		if s.ID == "2" {
			return errors.New("red")
		}
		fp.closed[s.ID] = true
		return nil
	}
	err := RunAutopilot(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "story 2") {
		t.Fatalf("err = %v", err)
	}
	fp.closed["2"] = true
	ran = nil
	o.Implement = func(_ context.Context, s Created) error { ran = append(ran, s.ID); return nil }
	if err := RunAutopilot(context.Background(), o); err != nil || strings.Join(ran, ",") != "3" {
		t.Fatalf("resume ran %v err=%v", ran, err)
	}
}

func TestRunRedoDropsLaterApprovalsAndRegenerates(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	o, fa, _ := newFlowOptions(t, root, &out)
	l := o.Layout
	write(t, root, ProductFile, goodDescription)
	write(t, root, "docs/mockups/index.html", "proto")
	write(t, root, Layout{}.DiagramFile(), "diagram")
	prog := approved(t, l, PhaseMockup, PhaseDiagram)
	prog.Save(l)

	o.Redo = PhaseMockup
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(fa.ran) != 1 || fa.ran[0] != AgentPrototyper {
		t.Fatalf("redo must regenerate the mockups only: %v", fa.ran)
	}
	loaded, _ := LoadProgress(l)
	if len(loaded.Approvals) != 0 {
		t.Fatalf("approvals after redo: %v", loaded.Approvals)
	}
}

// greeterSample is the greeting sample of a greeter-based repo: its use case
// folder, the use cases index and one test per language, keyed by path.
var greeterSample = map[string]string{
	"docs/use-cases/README.md":                                  "# Use cases\n\n    Visitor --> GreetUser(UC-001 Greet User)\n\n| UC-001 | [Greet User](UC-001-greet-user/use-case-narrative.md) | Visitor | implemented |\n",
	"docs/use-cases/UC-001-greet-user/use-case-narrative.md":    "---\nid: UC-001\ntitle: Greet User\n---\n\n# UC-001 Greet User\n",
	"docs/use-cases/UC-001-greet-user/acceptance-criteria.md":   "---\nid: UC-001\n---\n\n@UC-001.1\nScenario: greeted\n",
	"system-test/java/src/test/java/GreetUserPositiveTest.java": "    @Tag(\"UC-001.1\")\n",
	"system-test/dotnet/SystemTests/GreetUserPositiveTest.cs":   "    [Trait(\"tag\", \"UC-001.2\")]\n",
	"system-test/typescript/tests/greet-user.spec.ts":           "test('greets', criteria('UC-001.3'), async () => {});\n",
	"system-test/typescript/node_modules/x/index.ts":            "criteria('UC-001.1')\n",
}

// greeterRenumbered is what greeterSample must hold after the renumbering.
var greeterRenumbered = map[string]string{
	"docs/use-cases/README.md":                                  "# Use cases\n\n    Visitor --> GreetUser(UC-000 Greet User)\n\n| UC-000 | [Greet User](UC-000-greet-user/use-case-narrative.md) | Visitor | implemented |\n",
	"docs/use-cases/UC-000-greet-user/use-case-narrative.md":    "---\nid: UC-000\ntitle: Greet User\n---\n\n# UC-000 Greet User\n",
	"docs/use-cases/UC-000-greet-user/acceptance-criteria.md":   "---\nid: UC-000\n---\n\n@UC-000.1\nScenario: greeted\n",
	"system-test/java/src/test/java/GreetUserPositiveTest.java": "    @Tag(\"UC-000.1\")\n",
	"system-test/dotnet/SystemTests/GreetUserPositiveTest.cs":   "    [Trait(\"tag\", \"UC-000.2\")]\n",
	"system-test/typescript/tests/greet-user.spec.ts":           "test('greets', criteria('UC-000.3'), async () => {});\n",
	"system-test/typescript/node_modules/x/index.ts":            "criteria('UC-001.1')\n",
}

func assertFiles(t *testing.T, root string, want map[string]string) {
	t.Helper()
	for rel, content := range want {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || string(got) != content {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, content)
		}
	}
}

func TestRunGreeterLayoutEndToEnd(t *testing.T) {
	root := t.TempDir()
	for rel, c := range greeterSample {
		write(t, root, rel, c)
	}
	var out bytes.Buffer
	o, fa, fp := newFlowOptions(t, root, &out)
	o.Description = DescriptionInput{Text: goodDescription}
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		o.Approve = true
		if err := Run(ctx, o); err != nil {
			t.Fatalf("run %d: %v\n%s", i, err, out.String())
		}
		o.Description = DescriptionInput{}
	}
	if len(fp.created) != 2 {
		t.Fatalf("stories created = %v\nran %v\n%s", fp.created, fa.ran, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "use-cases", "UC-001-greet-user")); !os.IsNotExist(err) {
		t.Fatal("the greeting sample's UC-001 folder must be renumbered")
	}
	assertFiles(t, root, greeterRenumbered)
	assertFiles(t, root, map[string]string{"docs/use-cases/UC-001-book.md": narrative})

	// A second pass (a re-run, --feedback, --redo use-cases) leaves the
	// product's UC-001 and the renumbered sample alone.
	if err := prepareSampleUseCases(o.Layout); err != nil {
		t.Fatal(err)
	}
	assertFiles(t, root, greeterRenumbered)
	assertFiles(t, root, map[string]string{"docs/use-cases/UC-001-book.md": narrative})
	st, err := Detect(o.Layout, mustLoadProgress(t, o.Layout), Probes{StoriesCreated: func() (bool, error) { return true, nil }})
	if err != nil || st.Next != "" {
		t.Fatalf("after the stories: next=%q err=%v\n%s", st.Next, err, st.Describe())
	}
}

func TestGreeterIndexIsNotACountedNarrative(t *testing.T) {
	root := t.TempDir()
	for rel, c := range greeterSample {
		write(t, root, rel, c)
	}
	if files, _ := narrativeFiles(Layout{Root: root}); len(files) != 0 {
		t.Fatalf("the greeter index or sample counted as narrative: %v", files)
	}
}

func mustLoadProgress(t *testing.T, l Layout) *Progress {
	t.Helper()
	p, err := LoadProgress(l)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadStoryDraftsValidation(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	write(t, root, "docs/use-cases/UC-001-book.md", narrative)

	if _, err := LoadStoryDrafts(l); err == nil || !strings.Contains(err.Error(), "no story drafts") {
		t.Fatalf("err = %v", err)
	}
	write(t, root, StoriesDraft+"/001-book.md", goodStory)
	if _, err := LoadStoryDrafts(l); err == nil || !strings.Contains(err.Error(), "UC-001.2") {
		t.Fatalf("uncovered criterion must be reported: %v", err)
	}
	write(t, root, StoriesDraft+"/002-full.md", goodStory2)
	d, err := LoadStoryDrafts(l)
	if err != nil || len(d) != 2 || d[0].Title != "Book a class" {
		t.Fatalf("drafts=%v err=%v", d, err)
	}
	write(t, root, StoriesDraft+"/003-bad.md", "# Bad\n\n## Description\nCovers UC-009.1\n\n## Acceptance Criteria\n@UC-009.1\nScenario: x\n  Given a\n  When b\n  Then c\n")
	if _, err := LoadStoryDrafts(l); err == nil || !strings.Contains(err.Error(), "UC-009.1") {
		t.Fatalf("unknown criterion must be reported: %v", err)
	}
	write(t, root, StoriesDraft+"/003-bad.md", "# Bad\n\n## Notes\nstuff\n")
	if _, err := LoadStoryDrafts(l); err == nil {
		t.Fatal("non-canonical section must be rejected by intake")
	}
}

type fakeGH struct {
	calls [][]string
	out   map[string]string
}

func (f *fakeGH) Run(_ context.Context, stdin string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	key := strings.Join(args[:2], " ")
	return []byte(f.out[key]), nil
}

func TestGitHubPublisher(t *testing.T) {
	gh := &fakeGH{out: map[string]string{
		"api --method": `{"number": 7, "html_url": "https://github.com/o/r/issues/7"}`,
		"api -H":       `{"number": 7, "labels": []}`,
		"api -X":       "",
		"issue list":   `[{"number":9,"title":"b","url":"u9"},{"number":7,"title":"a","url":"u7"}]`,
		"label create": "",
	}}
	p := GitHubPublisher{GH: gh, Repo: "o/r"}
	created, err := p.Publish(context.Background(), []StoryDraft{{Title: "a", Body: "b"}})
	if err != nil || len(created) != 1 || created[0].ID != "7" {
		t.Fatalf("created=%v err=%v", created, err)
	}
	var all []string
	for _, c := range gh.calls {
		all = append(all, strings.Join(c, " "))
	}
	joined := strings.Join(all, "\n")
	if !strings.Contains(joined, "-X PATCH repos/o/r/issues/7 -f status=") {
		t.Fatalf("no native status set on the story; calls:\n%s", joined)
	}
	if !strings.Contains(joined, "repos/o/r/issues/7/labels -f labels[]=status:acceptance-criteria-approved") {
		t.Fatalf("no status:acceptance-criteria-approved label on the story; calls:\n%s", joined)
	}
	for _, c := range all {
		if strings.HasPrefix(c, "project ") {
			t.Fatalf("kickoff must make no gh project call: %q", c)
		}
	}
	ex, _ := p.Existing(context.Background())
	if len(ex) != 2 || ex[0].ID != "7" {
		t.Fatalf("existing must be ordered by number: %v", ex)
	}
}

func TestMarkdownPublisher(t *testing.T) {
	board := t.TempDir()
	p := MarkdownPublisher{BoardDir: board}
	created, err := p.Publish(context.Background(), []StoryDraft{{File: "001-book.md", Title: "Book", Body: "## Description\nx\n"}})
	if err != nil || created[0].ID != "story-kickoff-001-book" {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if _, err := p.Publish(context.Background(), []StoryDraft{{File: "001-book.md", Title: "Book", Body: "x"}}); err == nil {
		t.Fatal("must not overwrite")
	}
	open, _ := p.Open(context.Background())
	if len(open) != 1 {
		t.Fatalf("open = %v", open)
	}
	os.Rename(filepath.Join(board, "acceptance-criteria-approved", "story-kickoff-001-book.md"), filepath.Join(board, "acceptance-criteria-approved", "x.md"))
	os.MkdirAll(filepath.Join(board, "done"), 0o755)
	os.Rename(filepath.Join(board, "acceptance-criteria-approved", "x.md"), filepath.Join(board, "done", "story-kickoff-001-book.md"))
	open, _ = p.Open(context.Background())
	ex, _ := p.Existing(context.Background())
	if len(open) != 0 || len(ex) != 1 {
		t.Fatalf("open=%v existing=%v", open, ex)
	}
}

func TestUntaggedScenarioIsRejected(t *testing.T) {
	_, err := parseDraft("001-x.md", strings.Replace(goodStory, "@UC-001.1\n", "", 1))
	if err == nil || !strings.Contains(err.Error(), "no @UC-NNN.M tag") {
		t.Fatalf("err = %v", err)
	}
}

// Generated stories must pass the story-merge no-op check, otherwise unattended
// runs stall on a merge approval.
func TestGeneratedStoriesPassStoryMergeNoOpCheck(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docs/use-cases/UC-001-book.md", narrative)
	ucs, err := spec.LoadDir(filepath.Join(root, "docs", "use-cases"))
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{goodStory, goodStory2} {
		d, err := parseDraft("001-x.md", body)
		if err != nil {
			t.Fatal(err)
		}
		res, err := intake.Parse(d.Body)
		if err != nil {
			t.Fatal(err)
		}
		merged, ids := spec.StoryAlreadyMerged(spec.StoryScenarios(res.AcceptanceCriteria.Body), ucs)
		if !merged || len(ids) == 0 {
			t.Fatalf("story would need a merge approval: merged=%v ids=%v", merged, ids)
		}
	}
}

func TestConfiguredUseCasesFolder(t *testing.T) {
	root := t.TempDir()
	const dir = "docs/shared/specs/use-cases"
	l := Layout{Root: root, UseCases: dir}
	if got := l.UseCasesRel(); got != dir {
		t.Fatalf("UseCasesRel = %q, want %q", got, dir)
	}
	if got := (Layout{}).UseCasesRel(); got != UseCasesDir {
		t.Fatalf("default UseCasesRel = %q, want %q", got, UseCasesDir)
	}

	write(t, root, dir+"/UC-001-place-order.md", shopSample(t))
	write(t, root, dir+"/UC-002-book.md", "narrative")
	write(t, root, UseCasesDir+"/UC-003-ignored.md", "narrative")
	if got, want := l.DiagramFile(), dir+"/use-cases.md"; got != want {
		t.Fatalf("DiagramFile = %q, want %q", got, want)
	}
	if got, want := (Layout{}).DiagramFile(), UseCasesDir+"/use-cases.md"; got != want {
		t.Fatalf("default DiagramFile = %q, want %q", got, want)
	}
	write(t, root, l.DiagramFile(), "diagram")
	if ok, err := generated(l, &Progress{}, PhaseDiagram); err != nil || !ok {
		t.Fatalf("diagram in %s not detected: %v %v", dir, ok, err)
	}
	if got := agentVars(l, "")["diagram-path"]; got != l.DiagramFile() {
		t.Fatalf("diagram-path var = %q, want %q", got, l.DiagramFile())
	}
	if got := agentWriteScope(l)[AgentDiagramWriter]; len(got) != 1 || got[0] != l.DiagramFile() {
		t.Fatalf("diagram writer scope = %v, want [%s]", got, l.DiagramFile())
	}
	if !strings.Contains(reviewHint(l, PhaseDiagram), l.DiagramFile()) {
		t.Fatalf("review hint does not name %s: %q", l.DiagramFile(), reviewHint(l, PhaseDiagram))
	}
	checkUseCasesInConfiguredFolder(t, root, l, dir)
}

// checkUseCasesInConfiguredFolder checks the use case side of a configured
// use cases folder: fingerprint, narratives, sample removal and agent vars.
func checkUseCasesInConfiguredFolder(t *testing.T, root string, l Layout, dir string) {
	t.Helper()
	fpBefore, err := Fingerprint(l, PhaseUseCases)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, l.DiagramFile(), "diagram v2")
	if fpAfter, err := Fingerprint(l, PhaseUseCases); err != nil || fpAfter != fpBefore {
		t.Fatalf("editing the diagram changed the use cases fingerprint (%v)", err)
	}
	files, err := narrativeFiles(l)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || filepath.Base(files[0]) != "UC-002-book.md" {
		t.Fatalf("narratives = %v, want only %s/UC-002-book.md", files, dir)
	}

	if err := prepareSampleUseCases(l); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Abs(dir + "/UC-001-place-order.md")); !os.IsNotExist(err) {
		t.Fatal("the sample use case in the configured folder must be removed")
	}

	if got := agentVars(l, "")["use-cases-dir"]; got != dir {
		t.Fatalf("use-cases-dir var = %q, want %q", got, dir)
	}
	if got := agentWriteScope(l)[AgentUseCaseWriter]; len(got) != 1 || got[0] != dir+"/" {
		t.Fatalf("use case writer scope = %v, want [%s/]", got, dir)
	}
	if !strings.Contains(reviewHint(l, PhaseUseCases), dir+"/") {
		t.Fatalf("review hint does not name %s: %q", dir, reviewHint(l, PhaseUseCases))
	}
}

func TestCaptureMockupsValidatesAndCopies(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	if err := CaptureMockups(l, ""); err != nil {
		t.Fatalf("no flag must be a no-op: %v", err)
	}
	if err := CaptureMockups(l, filepath.Join(root, "missing")); err == nil {
		t.Fatal("a missing folder must be rejected")
	}
	file := filepath.Join(root, "a.png")
	os.WriteFile(file, []byte("x"), 0o644)
	if err := CaptureMockups(l, file); err == nil {
		t.Fatal("a file instead of a folder must be rejected")
	}
	notes := filepath.Join(root, "notes")
	os.MkdirAll(notes, 0o755)
	os.WriteFile(filepath.Join(notes, "readme.txt"), []byte("x"), 0o644)
	if err := CaptureMockups(l, notes); err == nil {
		t.Fatal("a folder without images or HTML must be rejected")
	}
	src := filepath.Join(root, "src")
	os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	os.WriteFile(filepath.Join(src, "home.PNG"), []byte("img"), 0o644)
	os.WriteFile(filepath.Join(src, "sub", "form.html"), []byte("<p>"), 0o644)
	if err := CaptureMockups(l, src); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{MockupsDir + "/home.PNG", MockupsDir + "/sub/form.html"} {
		if _, err := os.Stat(l.Abs(rel)); err != nil {
			t.Errorf("not copied: %s", rel)
		}
	}
	if err := CaptureMockups(l, src); err != nil {
		t.Fatalf("re-running with the same folder must succeed: %v", err)
	}
	other := filepath.Join(root, "other")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "x.png"), []byte("different"), 0o644)
	if err := CaptureMockups(l, other); err == nil {
		t.Fatal("a different folder must not overwrite docs/mockups")
	}
	os.WriteFile(filepath.Join(src, "home.PNG"), []byte("changed"), 0o644)
	if err := CaptureMockups(l, src); err == nil {
		t.Fatal("same file names with different bytes must be refused")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "docs"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".mockups-tmp-") {
			t.Errorf("temp folder left behind: %s", e.Name())
		}
	}
}

func TestMockupsReachMockupAndDiagramPrompts(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	if got := agentVars(l, "")["mockups-dir"]; got != "(none)" {
		t.Fatalf("no mockups: got %q", got)
	}
	os.MkdirAll(l.Abs(MockupsDir), 0o755)
	if got := agentVars(l, "")["mockups-dir"]; got != "(none)" {
		t.Fatalf("an empty folder holds no mockups: got %q", got)
	}
	prompt, _, err := RenderAgent(AgentPrototyper, agentVars(l, ""))
	if err != nil || !strings.Contains(prompt, "Output folder: `docs/mockups/`") || !strings.Contains(prompt, "outside `docs/mockups/`") {
		t.Fatalf("the first run must name the output folder (err %v):\n%s", err, prompt)
	}
	write(t, root, MockupsDir+"/own.png", "img")
	if got := agentVars(l, "")["mockups-dir"]; got != MockupsDir {
		t.Fatalf("mockups present: got %q", got)
	}
	for _, name := range []string{AgentPrototyper, AgentDiagramWriter} {
		prompt, _, err := RenderAgent(name, agentVars(l, ""))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prompt, "`"+MockupsDir+"`") {
			t.Errorf("%s prompt does not name %s", name, MockupsDir)
		}
	}
}

func TestRunPhaseCapturesMockups(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "home.png"), []byte("img"), 0o644)
	var seen string
	o := Options{Layout: Layout{Root: root}, Mockups: src, Agents: agentFunc(func(name string, vars map[string]string) error {
		seen = vars["mockups-dir"]
		return nil
	})}
	if err := RunPhase(context.Background(), o, PhaseMockup); err != nil {
		t.Fatal(err)
	}
	if seen != MockupsDir {
		t.Fatalf("mockup agent saw mockups-dir %q, want %q", seen, MockupsDir)
	}
	o.Mockups = filepath.Join(root, "nope")
	if err := RunPhase(context.Background(), o, PhaseMockup); err == nil {
		t.Fatal("an invalid mockups folder must fail the run")
	}
}

type agentFunc func(name string, vars map[string]string) error

func (f agentFunc) Run(_ context.Context, name string, vars map[string]string) error {
	return f(name, vars)
}

func TestAutopilotStopAtCheckpointNeedsApproval(t *testing.T) {
	root := t.TempDir()
	o := Options{Layout: Layout{Root: root}, Autopilot: true}
	err := checkpointYield(o, PhaseMockup)
	var na *NeedsApprovalError
	if !errors.As(err, &na) || na.Gate != string(PhaseMockup) {
		t.Fatalf("autopilot checkpoint stop must be needs-approval, got %v", err)
	}
	o.Autopilot = false
	if err := checkpointYield(o, PhaseMockup); err != nil {
		t.Fatalf("an attended stop is not an error: %v", err)
	}
}

func TestLastLineWriterKeepsFinalJSONLine(t *testing.T) {
	var sink bytes.Buffer
	w := &lastLineWriter{w: &sink}
	w.Write([]byte("progress\n{\"result\":\"fai"))
	w.Write([]byte("led\"}\n"))
	if got := w.Last(); got != `{"result":"failed"}` {
		t.Fatalf("last = %q", got)
	}
	if !strings.Contains(sink.String(), "progress") {
		t.Fatal("output must still be forwarded")
	}
}

func TestCaptureMockupsLeavesNoPartialFolderOnCopyError(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	src := filepath.Join(root, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "a.png"), []byte("img"), 0o644)
	// A file where the copy needs a directory makes the copy fail half-way.
	os.MkdirAll(l.Abs("docs"), 0o755)
	os.MkdirAll(filepath.Join(src, "z"), 0o755)
	os.WriteFile(filepath.Join(src, "z", "b.png"), []byte("img"), 0o644)
	os.Remove(filepath.Join(src, "z", "b.png"))
	os.Chmod(filepath.Join(src, "a.png"), 0o000)
	err := CaptureMockups(l, src)
	os.Chmod(filepath.Join(src, "a.png"), 0o644)
	if err == nil {
		t.Skip("cannot force a copy error on this platform")
	}
	if _, statErr := os.Stat(l.Abs(MockupsDir)); statErr == nil {
		t.Fatal("a failed copy must not leave docs/mockups behind")
	}
	entries, _ := os.ReadDir(l.Abs("docs"))
	if len(entries) != 0 {
		t.Fatalf("a failed copy must leave no temp folder, found %d entries", len(entries))
	}
}

func TestUserMockupsWithIndexAreNotGenerated(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	write(t, root, "docs/mockups/index.html", "user's own")
	prog := &Progress{Approvals: map[string]Approval{}}
	if ok, err := generated(l, prog, PhaseMockup); err != nil || ok {
		t.Fatalf("user mockups must not count as generated: ok=%v err=%v", ok, err)
	}
	prog.MockupGenerated = true
	if ok, _ := generated(l, prog, PhaseMockup); !ok {
		t.Fatal("recorded output must count as generated")
	}
}
