package orchestrate

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// boardStub is a tracker backend in memory: what the real adapter reads.
type boardStub struct {
	tracker.Tracker
	byStatus map[string][]tracker.Issue
	kinds    map[string]string
	labels   map[string][]string
	body     string
	comments []string
	// timed are the comments Comments returns; AddComment adds to them,
	// written at at.
	timed []tracker.Comment
	at    time.Time
	// edited are the bodies EditComment wrote.
	edited []string
}

func (b *boardStub) ListByStatus(_ context.Context, status string) ([]tracker.Issue, error) {
	return b.byStatus[status], nil
}
func (b *boardStub) Classify(_ context.Context, i tracker.Issue) (string, bool, error) {
	k, ok := b.kinds[i.ID]
	return k, ok, nil
}
func (b *boardStub) Labels(_ context.Context, i tracker.Issue) ([]string, error) {
	return b.labels[i.ID], nil
}
func (b *boardStub) ReadBody(context.Context, tracker.Issue) (string, error) { return b.body, nil }
func (b *boardStub) Comments(context.Context, string) ([]tracker.Comment, error) {
	return b.timed, nil
}
func (b *boardStub) AddComment(_ context.Context, _, body string) (tracker.Comment, error) {
	b.comments = append(b.comments, body)
	c := tracker.Comment{ID: fmt.Sprintf("new%d", len(b.timed)), Body: body, Created: b.at}
	b.timed = append(b.timed, c)
	return c, nil
}
func (b *boardStub) EditComment(_ context.Context, _, id, body string) (tracker.Comment, error) {
	b.edited = append(b.edited, body)
	for i, c := range b.timed {
		if c.ID == id {
			b.timed[i].Body = body
			return b.timed[i], nil
		}
	}
	return tracker.Comment{}, nil
}

type listOnly struct{ tracker.Tracker }

func (listOnly) ListByStatus(context.Context, string) ([]tracker.Issue, error) { return nil, nil }

func TestNewTracker_NeedsAListingAndCommentingBackend(t *testing.T) {
	if _, err := NewTracker(struct{ tracker.Tracker }{}); err == nil || !strings.Contains(err.Error(), "by status") {
		t.Errorf("err = %v", err)
	}
	if _, err := NewTracker(listOnly{}); err == nil || !strings.Contains(err.Error(), "comment") {
		t.Errorf("err = %v", err)
	}
}

func TestRealTracker_QueueReadsTypeAndP0(t *testing.T) {
	b := &boardStub{
		byStatus: map[string][]tracker.Issue{tracker.StatusAcceptanceCriteriaApproved: {{ID: "1", Handle: "o/r#1"}, {ID: "2", Handle: "o/r#2"}, {ID: "3", Handle: "o/r#3"}}},
		kinds:    map[string]string{"1": "Feature", "2": "Bug"},
		labels:   map[string][]string{"2": {"p0", "regression"}},
	}
	tr, err := NewTracker(b)
	if err != nil {
		t.Fatal(err)
	}
	q, err := tr.Queue(context.Background(), tracker.StatusAcceptanceCriteriaApproved)
	if err != nil {
		t.Fatal(err)
	}
	want := []Ticket{{ID: "1", Handle: "o/r#1", Kind: "story"}, {ID: "2", Handle: "o/r#2", Kind: "bug", P0: true}, {ID: "3", Handle: "o/r#3"}}
	if !reflect.DeepEqual(q, want) {
		t.Errorf("queue = %+v", q)
	}
	n, _ := tr.Count(context.Background(), []string{tracker.StatusAcceptanceCriteriaApproved, tracker.StatusAcceptanceTestsDrafted})
	if n != 3 {
		t.Errorf("count = %d", n)
	}
}

func TestParsePorcelainZ(t *testing.T) {
	got := parsePorcelainZ(" M a/b.go\x00?? new.txt\x00R  to.go\x00from.go\x00 D gone.go\x00")
	want := []string{"a/b.go", "gone.go", "new.txt", "to.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestCommitStageRed(t *testing.T) {
	runs := `[
	 {"workflowName":"monolith-java-commit-stage","status":"in_progress","conclusion":"","headSha":"c3"},
	 {"workflowName":"monolith-java-commit-stage","status":"completed","conclusion":"failure","headSha":"c2c2c2c2c2","url":"u2"},
	 {"workflowName":"monolith-java-commit-stage","status":"completed","conclusion":"success","headSha":"c1"},
	 {"workflowName":"acceptance-stage","status":"completed","conclusion":"failure","headSha":"c1"},
	 {"workflowName":"commit-stage","status":"completed","conclusion":"success","headSha":"c2"}]`
	red, why, err := commitStageRed([]byte(runs), "commit-stage")
	if err != nil || !red || !strings.Contains(why, "monolith-java-commit-stage failure on c2c2c2c") {
		t.Errorf("red=%v why=%q err=%v", red, why, err)
	}
	green := `[{"workflowName":"commit-stage","status":"completed","conclusion":"success","headSha":"c3"},
	 {"workflowName":"commit-stage","status":"completed","conclusion":"failure","headSha":"c2"}]`
	if red, _, err := commitStageRed([]byte(green), "commit-stage"); err != nil || red {
		t.Errorf("the newest finished run decides: red=%v err=%v", red, err)
	}
	if _, _, err := commitStageRed([]byte("not json"), "commit-stage"); err == nil {
		t.Error("an unreadable list is an error, never green")
	}
}

func shopConfig(t *testing.T) *projectconfig.Config {
	t.Helper()
	cfg, err := projectconfig.LoadFromPath(filepath.Join("..", "..", "..", "testdata", "shop", "gh-optivem-monolith-java.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPaths_TheTestsAndTheSystemLists(t *testing.T) {
	r := &Real{Cfg: shopConfig(t)}
	tests, err := r.Paths([]string{PathsTests})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tests, "system-test/java") || slices.Contains(tests, "system/monolith/java") {
		t.Errorf("tests = %v", tests)
	}
	sys, err := r.Paths([]string{PathsSystem, PathsUseCases})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"system/monolith/java", "system/db/migrations", r.Cfg.UseCasesPath()} {
		if !slices.Contains(sys, p) {
			t.Errorf("system and use cases = %v, missing %s", sys, p)
		}
	}
	if _, err := r.Paths([]string{"dsl"}); err == nil {
		t.Error("an unknown path list is an error")
	}
}

func TestAgentOptions_EachAgentsPromptRenders(t *testing.T) {
	r := &Real{Cfg: shopConfig(t), Dir: t.TempDir(), LogDir: t.TempDir(), Tracker: &boardStub{body: "## Acceptance Criteria\n- UC-001.4 ..."}}
	for _, s := range Settings() {
		job := Job{Setting: s, Ticket: Ticket{ID: "72", Title: "Cancel an order"}, Attempt: 2, Attempts: 2, Failure: "story-tests-pass: shouldCancel failed",
			Values: map[string]string{OutputTestNames: "shouldCancel"}}
		opts, err := r.agentOptions(context.Background(), job)
		if err != nil {
			t.Fatalf("%s: %v", s.Agent, err)
		}
		prompt, err := clauderun.RenderPrompt(opts)
		if err != nil {
			t.Fatalf("%s: %v", s.Agent, err)
		}
		if s.Agent == AcceptanceTestsWriter && !strings.Contains(prompt, "UC-001.4") {
			t.Errorf("%s: the prompt has the ticket's criteria", s.Agent)
		}
		if !strings.Contains(opts.OverrideText, "Never commit") {
			t.Errorf("%s: the session's rules are added to the instructions", s.Agent)
		}
		if opts.Agent != s.Instructions || !opts.Headless || opts.VerifyFailureOutput == "" {
			t.Errorf("%s: options = %+v", s.Agent, opts)
		}
	}
}

func gitRepo(t *testing.T) *Real {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	r := &Real{Dir: dir, Exec: RunCommand, Out: io.Discard}
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "t"}, {"config", "core.autocrlf", "false"}} {
		if _, err := r.git(context.Background(), args...); err != nil {
			t.Fatal(err)
		}
	}
	write(t, dir, "tracked.txt", "one")
	if _, err := r.git(context.Background(), "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := r.git(context.Background(), "commit", "-q", "-m", "init"); err != nil {
		t.Fatal(err)
	}
	return r
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspace_ChangedSinceTheSnapshot(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	if err := r.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, r.Dir, "before.txt", "x")
	if err := r.Ready(ctx); err == nil || !strings.Contains(err.Error(), "before.txt") {
		t.Errorf("a dirty checkout is not ready: %v", err)
	}
	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	write(t, r.Dir, "tracked.txt", "two")
	write(t, r.Dir, "dir/new.txt", "n")
	got, err := r.Changed(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"dir/new.txt", "tracked.txt"}) {
		t.Errorf("changed = %v (before.txt was dirty before and is unchanged)", got)
	}
}

// withOrigin gives the repo a bare origin.
func withOrigin(t *testing.T, r *Real) string {
	t.Helper()
	bare := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := r.git(context.Background(), "remote", "add", "origin", bare); err != nil {
		t.Fatal(err)
	}
	return bare
}

func TestPark_PushesTheUnfinishedWorkToItsBlockedBranch(t *testing.T) {
	r := gitRepo(t)
	bare := withOrigin(t, r)
	ctx := context.Background()
	park := func(body string) *Job {
		write(t, r.Dir, "tracked.txt", body)
		write(t, r.Dir, "dir/new.txt", body)
		job := &Job{Ticket: Ticket{ID: "5", Title: "Pay"}, Setting: Setting{Agent: CodeWriter}, Attempt: 2, MayChange: []string{"tracked.txt", "dir"}, Values: map[string]string{}}
		if err := r.park(ctx, job); err != nil {
			t.Fatal(err)
		}
		if err := r.Ready(ctx); err != nil {
			t.Errorf("parking leaves a clean checkout: %v", err)
		}
		return job
	}
	job := park("wip")
	if !strings.Contains(job.Values[ValueParked], "`blocked/5`") {
		t.Errorf("parked = %q", job.Values[ValueParked])
	}
	out, err := exec.Command("git", "-C", bare, "show", "blocked/5:dir/new.txt").CombinedOutput()
	if err != nil || string(out) != "wip" {
		t.Errorf("the branch holds the work: %s %v", out, err)
	}
	if b, _ := r.git(ctx, "branch", "--show-current"); strings.TrimSpace(b) == "blocked/5" {
		t.Error("the checkout stays where it was")
	}
	job = park("other")
	if !strings.Contains(job.Values[ValueParked], "blocked/5-") {
		t.Errorf("a blocked branch with other work is kept, the work goes next to it: %q", job.Values[ValueParked])
	}
}

func TestPark_KeepsTheWorkInAStashWhenNoPushWorks(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	write(t, r.Dir, "tracked.txt", "wip")
	job := &Job{Ticket: Ticket{ID: "5"}, Setting: Setting{Agent: CodeWriter}, Attempt: 1, MayChange: []string{"tracked.txt"}, Values: map[string]string{}}
	if err := r.park(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := r.Ready(ctx); err != nil {
		t.Errorf("clean checkout: %v", err)
	}
	out, _ := r.git(ctx, "stash", "list")
	if !strings.Contains(out, "#5") || !strings.Contains(job.Values[ValueParked], "local git stash") {
		t.Errorf("stash list = %q, parked = %q", out, job.Values[ValueParked])
	}
}

func TestCommit_NamesTheTicketAndOnlyTheStepsPaths(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	write(t, r.Dir, "tests/AT.java", "t")
	write(t, r.Dir, "other.txt", "o")
	job := &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "9", Title: "Cancel"}, MayChange: []string{"tests"}, Values: map[string]string{}}
	if err := r.commit(ctx, job); err != nil {
		t.Fatal(err)
	}
	out, _ := r.git(ctx, "log", "-1", "--name-only", "--format=%s")
	if !strings.Contains(out, "Acceptance tests for #9 Cancel") || !strings.Contains(out, "tests/AT.java") || strings.Contains(out, "other.txt") {
		t.Errorf("last commit = %q", out)
	}
	err := r.commit(ctx, job)
	var f *Failure
	if err == nil || !strings.Contains(err.Error(), "changed no file") {
		t.Errorf("nothing to commit is a failure: %v %v", err, f)
	}
}
