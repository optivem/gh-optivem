package humansession

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestRenderSkill_EveryReviewFillsItsPlaceholders(t *testing.T) {
	for _, r := range Reviews() {
		job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "12", Title: "Cancel an order"}, MayChange: []string{"system-test"},
			Values: map[string]string{orchestrate.OutputTestNames: "a.Test1,a.Test2"}, Failure: "story-tests-pass: red"}
		text, err := RenderSkill(r, job, "ann")
		if err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
		for _, want := range []string{"#12 Cancel an order", "ann", "a.Test1, a.Test2", "story-tests-pass: red", "never set the ticket's status"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: prompt misses %q", r.Name, want)
			}
		}
		if r.Name != AcceptanceTestsReview && r.Name != DesignReview && !strings.Contains(text, "blocked/12") {
			t.Errorf("%s: the prompt does not name the blocked branch", r.Name)
		}
		for _, banned := range []string{"gh optivem tickets", "gh project", "gh issue edit"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s: the review skill names %q, a command that sets a status", r.Name, banned)
			}
		}
	}
}

// The review skills cannot set a status: the interactive session denies every
// command that moves a ticket, and loads no settings file, the repo's
// included, so no setting can widen the allowlist (optivem/gh-optivem#477).
func TestClaudeArgs_DenyStatusMoves(t *testing.T) {
	args := ClaudeArgs("the prompt")
	if args[len(args)-1] != "the prompt" {
		t.Errorf("the prompt goes last: %v", args)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"Bash(gh optivem tickets *)", "Bash(gh project *)", "Bash(gh api *)", "Bash(gh issue edit *)", "Bash(git push *)", "Bash(gh optivem session *)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args miss %q: %v", want, args)
		}
	}
	i := slices.Index(args, "--setting-sources")
	if i < 0 || i+1 >= len(args) || args[i+1] != "" {
		t.Errorf("the session loads no settings file (--setting-sources \"\"): %v", args)
	}
	for _, src := range []string{"project", "local", "user"} {
		if strings.Contains(args[i+1], src) {
			t.Errorf("the session must not load the %s settings: %v", src, args)
		}
	}
	if !slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--disallowedTools=") }) {
		t.Errorf("the deny list is one --disallowedTools= value, so it cannot swallow the prompt: %v", args)
	}
}

func TestOutsideInside(t *testing.T) {
	changed := []string{"system/a.go", "system-test/x.java", "docs/r.md"}
	if got := outside(changed, []string{"system/", "system-test"}); !slices.Equal(got, []string{"docs/r.md"}) {
		t.Errorf("outside %v", got)
	}
	if got := inside(changed, []string{"system-test"}); !slices.Equal(got, []string{"system-test/x.java"}) {
		t.Errorf("inside %v", got)
	}
}

func TestTerminalPrompter(t *testing.T) {
	var out bytes.Buffer
	p := NewTerminalPrompter(strings.NewReader(" a \nlast"), &out)
	if a, err := p.Ask("approve?"); err != nil || a != "a" {
		t.Errorf("%q %v", a, err)
	}
	if a, err := p.Ask("comment?"); err != nil || a != "last" {
		t.Errorf("%q %v", a, err)
	}
	if _, err := p.Ask("more?"); err == nil {
		t.Error("no input left is an error")
	}
	if !strings.Contains(out.String(), "approve?: ") {
		t.Errorf("question not written: %q", out.String())
	}
}

// Two people race for one ticket: the loser's pick-up lands last, its claim
// is lost and it releases the pick-up, so the winner holds the ticket.
func TestHolder_ALostClaimsReleasedPickUpHoldsNothing(t *testing.T) {
	cs := []tracker.Comment{
		{Body: tracker.PickedUpBy(PickUp("ann"))},
		{Body: tracker.PickedUpBy(PickUp("bob"))},
		{Body: releasedByPrefix + PickUp("bob")},
	}
	if got := holder(cs); got != PickUp("ann") {
		t.Errorf("holder = %q, want ann's pick-up", got)
	}
	if got := holder(cs[:2]); got != PickUp("bob") {
		t.Errorf("without the release the newest pick-up holds: %q", got)
	}
	if got := holder(cs[1:]); got != "" {
		t.Errorf("a released pick-up holds nothing: %q", got)
	}
}

func TestPickedUpBy(t *testing.T) {
	if !pickedUpBy(PickUp("ann"), "ann") || pickedUpBy(PickUp("anna"), "ann") || pickedUpBy("gh optivem orchestrate on host", "ann") || pickedUpBy(PickUp("ann"), "") {
		t.Error("pickedUpBy matches only the person's own pick-up")
	}
}

// A value holding ${...} (a check's output, a test name) is kept as it is,
// never expanded again nor taken for an unfilled placeholder.
// TestRenderSkill_AcceptanceCriteriaReview: the people discover first, then AI
// writes up, then they approve (optivem/gh-optivem#569).
func TestRenderSkill_AcceptanceCriteriaReview(t *testing.T) {
	r := Review{Skill: "review-acceptance-criteria", Held: tracker.StatusAcceptanceCriteriaInReview}
	text, err := RenderSkill(r, &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "7"}, Values: map[string]string{}}, "ann")
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, step := range []string{"**Discovery** (Example Mapping)", "**Write-up**", "**Approval.**"} {
		at := strings.Index(text, step)
		if at <= last {
			t.Errorf("%q is missing or out of order", step)
		}
		last = at
	}
	if !strings.Contains(text, "You never approve") {
		t.Error("the skill must say AI never approves")
	}
}

func TestRenderSkill_ValuesWithPlaceholdersAreKept(t *testing.T) {
	job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "12", Title: "Total is ${ticket}"},
		Values: map[string]string{orchestrate.OutputTestNames: "a.${x}"}, Failure: "expected ${price} but was ${person}"}
	text, err := RenderSkill(Reviews()[0], job, "ann")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{"#12 Total is ${ticket}", "a.${x}", "expected ${price} but was ${person}"} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt misses %q", want)
		}
	}
	if _, err := fill("${known} ${unknown}", map[string]string{"known": "k"}); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Errorf("a template placeholder with no value is an error: %v", err)
	}
}

// The tests enabled for the checks must be put back; when they cannot be,
// the approve fails, so nothing is committed.
func TestCheckTests_RestoreFailureFailsTheApprove(t *testing.T) {
	dir := t.TempDir()
	src := "package a;\n\nclass CartTest {\n    @Disabled(\"#7\")\n    @Test\n    void place() {}\n}\n"
	if err := os.MkdirAll(filepath.Join(dir, "st"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "st", "CartTest.java")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	checked := false
	w := &RealWork{cfg: &projectconfig.Config{SystemTest: projectconfig.TierSpec{Path: "st"}}, dir: dir,
		deps: orchestrate.Deps{Checks: map[string]orchestrate.Step{"c": func(context.Context, *orchestrate.Job) error {
			b, _ := os.ReadFile(file)
			checked = !strings.Contains(string(b), "@Disabled")
			return nil
		}}}}
	job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "7"}, Values: map[string]string{}, Outputs: map[string][]string{}}
	r := Review{Name: AcceptanceTestsReview, Checks: []string{"c"}}

	if err := w.checkTests(context.Background(), r, job); err != nil || !checked {
		t.Fatalf("checks run with the tests enabled: %v, enabled %v", err, checked)
	}
	if b, _ := os.ReadFile(file); string(b) != src {
		t.Fatalf("the tests are put back disabled:\n%s", b)
	}

	writeFile = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	defer func() { writeFile = os.WriteFile }()
	err := w.checkTests(context.Background(), r, job)
	if err == nil || !strings.Contains(err.Error(), "disk full") || !strings.Contains(err.Error(), "back to disabled") {
		t.Errorf("a failed restore fails the approve: %v", err)
	}
}

func TestClaudeArgs_AllowlistOnlyNoMCP(t *testing.T) {
	args := ClaudeArgs("p")
	joined := strings.Join(args, " ")
	for _, want := range []string{"--strict-mcp-config", "--permission-mode dontAsk", "--allowedTools=Read,", "Bash(gh optivem system-test run *)", "Bash(git diff*)", "Bash(gh-optivem *)", "Bash(git -C *)", "Bash(git push)", "Bash(gh optivem migrate *)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args miss %q: %v", want, args)
		}
	}
	for _, a := range AllowedTools {
		for _, bad := range []string{"tickets", "gh api", "gh project", "git commit", "git push", "issue edit"} {
			if strings.Contains(a, bad) {
				t.Errorf("allowed tool %q lets the session reach %q", a, bad)
			}
		}
	}
}

func TestSessionEnv_DropsTrackerTokens(t *testing.T) {
	env := SessionEnv([]string{"PATH=/bin", "GH_TOKEN=a", "GITHUB_TOKEN=b", "GH_ENTERPRISE_TOKEN=c", "HOME=/h"}, []string{"GITHUB_ENTERPRISE_TOKEN=d", "X=1"})
	if !slices.Equal(env, []string{"PATH=/bin", "HOME=/h", "X=1"}) {
		t.Errorf("env %v", env)
	}
}

// storyTestsBoard keeps a ticket's comments; it lists no ticket.
type storyTestsBoard struct {
	tracker.Tracker
	comments []tracker.Comment
	edited   []string
}

func (b *storyTestsBoard) ListByStatus(context.Context, string) ([]tracker.Issue, error) {
	return nil, nil
}
func (b *storyTestsBoard) Comments(context.Context, string) ([]tracker.Comment, error) {
	return b.comments, nil
}
func (b *storyTestsBoard) AddComment(_ context.Context, _, body string) (tracker.Comment, error) {
	c := tracker.Comment{ID: "new", Body: body}
	b.comments = append(b.comments, c)
	return c, nil
}
func (b *storyTestsBoard) EditComment(_ context.Context, _, id, body string) (tracker.Comment, error) {
	b.edited = append(b.edited, body)
	for i := range b.comments {
		if b.comments[i].ID == id {
			b.comments[i].Body = body
		}
	}
	return tracker.Comment{ID: id, Body: body}, nil
}

// changedFiles is a workspace whose checkout changed files.
type changedFiles struct {
	orchestrate.Workspace
	files []string
}

func (c changedFiles) Changed(context.Context, orchestrate.Snapshot) ([]string, error) {
	return c.files, nil
}

// Approving a review that renamed a story's test updates the ticket's Story
// tests comment with the new name, so the code writer looks for it.
func TestApprove_ARenamedTestUpdatesTheStoryTestsComment(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "st"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package a;\n\nclass CartTest {\n    @Disabled(\"#7\")\n    @Test\n    void placeOrder() {}\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "st", "CartTest.java"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	b := &storyTestsBoard{comments: []tracker.Comment{{ID: "st", Body: tracker.FormatStoryTests("7", "abc1234", []string{"a.CartTest#place"})}}}
	cfg := &projectconfig.Config{SystemTest: projectconfig.TierSpec{Path: "st"}}
	d, err := (&orchestrate.Real{Cfg: cfg, Dir: dir, Tracker: b}).Deps()
	if err != nil {
		t.Fatal(err)
	}
	d.Workspace = changedFiles{files: []string{"st/CartTest.java"}}
	d.Actions[orchestrate.ActionCommit] = func(context.Context, *orchestrate.Job) error { return nil }
	d.Actions[orchestrate.ActionPush] = func(_ context.Context, job *orchestrate.Job) error {
		job.Values[orchestrate.ValuePushed] = "def5678"
		return nil
	}
	w := &RealWork{cfg: cfg, dir: dir, tracker: b, deps: d}
	r := Review{Name: AcceptanceTestsReview, Agent: orchestrate.AcceptanceTestsWriter,
		SuccessAction: []string{orchestrate.ActionCommit, orchestrate.ActionPush, orchestrate.ActionRecordTests}}
	job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "7", Handle: "h7"}, MayChange: []string{"st"}, Values: map[string]string{}, Outputs: map[string][]string{}}
	if err := w.Approve(context.Background(), r, job); err != nil {
		t.Fatal(err)
	}
	if len(b.edited) != 1 || len(b.comments) != 1 {
		t.Fatalf("edited %q, comments %d: the one Story tests comment is edited", b.edited, len(b.comments))
	}
	names, _ := tracker.ParseStoryTests(b.comments[0].Body)
	if !slices.Equal(names, []string{"placeOrder"}) || !strings.Contains(b.comments[0].Body, "def5678") {
		t.Errorf("Story tests comment =\n%s", b.comments[0].Body)
	}
}
