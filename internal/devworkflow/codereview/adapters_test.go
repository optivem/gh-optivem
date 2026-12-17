package codereview

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

type fakeGh struct {
	calls []string
	out   map[string]string // substring of argv -> stdout
	err   error
}

func (f *fakeGh) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.err != nil {
		return nil, f.err
	}
	for sub, out := range f.out {
		if strings.Contains(line, sub) {
			return []byte(out), nil
		}
	}
	return nil, nil
}

func TestGitHub_StoriesDoneSinceCountsClosedDoneStories(t *testing.T) {
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	gh := &fakeGh{out: map[string]string{"state=closed": strings.Join([]string{
		`{"number":1,"closed_at":"2026-12-02T00:00:00Z","type":{"name":"Story"},"status":{"name":"Done"}}`,
		`{"number":2,"closed_at":"2026-11-30T00:00:00Z","type":{"name":"Story"},"status":{"name":"Done"}}`,
		`{"number":3,"closed_at":"2026-12-02T00:00:00Z","type":{"name":"Bug"},"status":{"name":"Done"}}`,
		`{"number":4,"closed_at":"2026-12-02T00:00:00Z","type":{"name":"Story"},"status":{"name":"Todo"}}`,
		`{"number":5,"closed_at":"2026-12-02T00:00:00Z","type":{"name":"Story"},"status":{"name":"Done"},"pull_request":{"url":"x"}}`,
		`{"number":6,"closed_at":"2026-12-03T00:00:00Z","type":{"name":"story"},"status":{"name":"done"}}`,
	}, "\n")}}
	n, err := GitHub{Gh: gh, Repo: "o/r"}.StoriesDoneSince(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("stories = %d, want 2 (#1, #6)", n)
	}
	if !strings.Contains(gh.calls[0], "--paginate") || !strings.Contains(gh.calls[0], "since=2026-12-01T00%3A00%3A00Z") {
		t.Errorf("call = %q", gh.calls[0])
	}
}

func TestGitHub_FailedOrBadListingIsAnError(t *testing.T) {
	g := GitHub{Gh: &fakeGh{err: errors.New("HTTP 401")}, Repo: "o/r"}
	if _, err := g.StoriesDoneSince(context.Background(), time.Now()); err == nil {
		t.Error("failed listing counted as zero")
	}
	if _, _, err := g.OpenReview(context.Background()); err == nil {
		t.Error("failed listing read as no open review")
	}
	g = GitHub{Gh: &fakeGh{out: map[string]string{"issues": "not json"}}, Repo: "o/r"}
	if _, _, err := g.LatestClosedReview(context.Background()); err == nil {
		t.Error("unparseable listing read as no closed review")
	}
}

func TestGitHub_ReviewTickets(t *testing.T) {
	gh := &fakeGh{out: map[string]string{
		"state=open&labels=code-review":   `{"number":3,"html_url":"u3","state":"open","pull_request":{"url":"x"}}` + "\n" + `{"number":4,"html_url":"u4","state":"open"}`,
		"state=closed&labels=code-review": `{"number":2,"html_url":"u2","state":"closed","body":"b"}`,
		"-X POST":                         `{"number":9,"html_url":"u9","state":"open"}`,
	}}
	g := GitHub{Gh: gh, Repo: "o/r"}
	open, ok, err := g.OpenReview(context.Background())
	if err != nil || !ok || open.Number != 4 || !open.Open {
		t.Errorf("OpenReview = %+v, %v, %v; want #4 (the PR skipped)", open, ok, err)
	}
	closed, ok, err := g.LatestClosedReview(context.Background())
	if err != nil || !ok || closed.Number != 2 || closed.Open || closed.Body != "b" {
		t.Errorf("LatestClosedReview = %+v, %v, %v", closed, ok, err)
	}
	if !strings.Contains(gh.calls[1], "direction=desc") {
		t.Errorf("closed listing not newest first: %q", gh.calls[1])
	}
	created, err := g.CreateReview(context.Background(), "T", "B")
	if err != nil || created.Number != 9 {
		t.Fatalf("CreateReview = %+v, %v", created, err)
	}
	last := gh.calls[len(gh.calls)-1]
	for _, want := range []string{"repos/o/r/issues", "title=T", "body=B", "labels[]=code-review"} {
		if !strings.Contains(last, want) {
			t.Errorf("create call %q lacks %q", last, want)
		}
	}
}

func TestSumNumstat(t *testing.T) {
	n, err := sumNumstat("3\t1\ta.go\n-\t-\timg.png\n10\t0\tb.go\n")
	if err != nil || n != 14 {
		t.Errorf("sumNumstat = %d, %v; want 14", n, err)
	}
	if _, err := sumNumstat("garbage"); err == nil {
		t.Error("garbage numstat counted")
	}
}

// TestExecGit_TagOnTheRemote runs the real git against a local bare remote.
func TestExecGit_TagOnTheRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	remote, work := filepath.Join(dir, "remote.git"), filepath.Join(dir, "work")
	git := func(in string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = in
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(dir, "init", "--bare", "-q", remote)
	git(dir, "init", "-q", work)
	git(work, "remote", "add", "origin", remote)
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "1\n2\n")
	git(work, "add", ".")
	git(work, "commit", "-q", "-m", "one")
	first := git(work, "rev-parse", "HEAD")
	write("a.txt", "1\nx\n3\n")
	git(work, "add", ".")
	git(work, "commit", "-q", "-m", "two")
	second := git(work, "rev-parse", "HEAD")
	git(work, "push", "-q", "origin", "HEAD:refs/heads/main")

	g := ExecGit{Dir: work}
	ctx := context.Background()
	if _, found, err := g.TagCommit(ctx, Tag); err != nil || found {
		t.Fatalf("no tag: found %v err %v", found, err)
	}
	if err := g.MoveTag(ctx, Tag, first); err != nil {
		t.Fatal(err)
	}
	sha, found, err := g.TagCommit(ctx, Tag)
	if err != nil || !found || sha != first {
		t.Fatalf("TagCommit = %q %v %v, want %s", sha, found, err, first)
	}
	if head, err := g.Head(ctx); err != nil || head != second {
		t.Errorf("Head = %q %v", head, err)
	}
	if n, err := g.ChangedLines(ctx, first, second); err != nil || n != 3 {
		t.Errorf("ChangedLines = %d %v, want 3 (1 deleted, 2 added)", n, err)
	}
	if ts, err := g.CommitTime(ctx, first); err != nil || time.Since(ts) > time.Hour {
		t.Errorf("CommitTime = %v %v", ts, err)
	}

	bad := ExecGit{Dir: work, Remote: "nowhere"}
	if _, _, err := bad.TagCommit(ctx, Tag); err == nil {
		t.Error("unreachable remote read as no tag")
	}
}

type fakeClaude struct {
	opts    clauderun.RunOpts
	res     clauderun.RunResult
	err     error
	replies []string // when set, one ResultText per run; the last repeats
	runs    int
}

func (f *fakeClaude) Run(_ context.Context, o clauderun.RunOpts) (clauderun.RunResult, error) {
	f.opts = o
	f.runs++
	if len(f.replies) > 0 {
		i := min(f.runs, len(f.replies)) - 1
		return clauderun.RunResult{ResultText: f.replies[i]}, f.err
	}
	return f.res, f.err
}

const interimReply = "The three script reviewers are still running. I'll write the final review once they report."

func TestClaudeReviewer_InterimThenFinal_ReturnsFinal(t *testing.T) {
	fc := &fakeClaude{replies: []string{interimReply, firstPass}}
	got, err := ClaudeReviewer{Claude: fc}.FirstPass(context.Background(), tagSHA, headSHA)
	if err != nil || got != firstPass {
		t.Fatalf("FirstPass = %q, %v; want the final review", got, err)
	}
	if fc.runs != 2 {
		t.Errorf("runs = %d, want 2", fc.runs)
	}
}

func TestClaudeReviewer_OnlyInterim_FailsLoud(t *testing.T) {
	fc := &fakeClaude{replies: []string{interimReply}}
	got, err := ClaudeReviewer{Claude: fc}.FirstPass(context.Background(), tagSHA, headSHA)
	if err == nil {
		t.Fatalf("FirstPass = %q, want an error, never the interim message", got)
	}
	if !strings.Contains(err.Error(), "still running") || fc.runs != firstPassAttempts {
		t.Errorf("err = %v, runs = %d; want the last answer named after %d runs", err, fc.runs, firstPassAttempts)
	}
}

func TestRenderFirstPass(t *testing.T) {
	for _, base := range []string{"", tagSHA} {
		prompt, tuning, err := RenderFirstPass(base, headSHA)
		if err != nil {
			t.Fatal(err)
		}
		if tuning.Model == "" || len(tuning.Tools) == 0 {
			t.Errorf("tuning = %+v", tuning)
		}
		for _, want := range []string{headSHA, "Test-gaming check", "Tests weakened or deleted", "Assertions removed", "Tests still disabled", "Test-only branches in production code", "Hard-coded expected values"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("base %q: prompt lacks %q", base, want)
			}
		}
		if strings.HasPrefix(prompt, "---") {
			t.Error("frontmatter left in the prompt")
		}
	}
}

func TestClaudeReviewer(t *testing.T) {
	fc := &fakeClaude{res: clauderun.RunResult{ResultText: firstPass}}
	got, err := ClaudeReviewer{Claude: fc}.FirstPass(context.Background(), tagSHA, headSHA)
	if err != nil || got != firstPass {
		t.Fatalf("FirstPass = %q, %v", got, err)
	}
	if !fc.opts.Headless || len(fc.opts.AllowedTools) == 0 {
		t.Errorf("run opts = %+v, want headless with the agent's read-only tools", fc.opts)
	}
	if _, err := (ClaudeReviewer{Claude: &fakeClaude{err: errors.New("exit 1")}}).FirstPass(context.Background(), "", headSHA); err == nil {
		t.Error("failed claude run returned no error")
	}
	if _, err := (ClaudeReviewer{Claude: &fakeClaude{}}).FirstPass(context.Background(), "", headSHA); err == nil {
		t.Error("empty review returned no error")
	}
}
