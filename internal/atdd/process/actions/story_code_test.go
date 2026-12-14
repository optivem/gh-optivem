package actions

import (
	"bytes"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The code side follows the ticket status (optivem/gh-optivem#393): Tests
// Approved brings trunk in and writes the code on it; Code In Progress is
// another run's; Development Done and later have nothing to do.
func TestCodeSideStage_FollowsTheTicketStatus(t *testing.T) {
	t.Run("tests approved", func(t *testing.T) {
		git := newFakeRunner(t, "git")
		git.on([]string{"-C", "repo", "symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, []byte("origin/main"), nil)
		git.on([]string{"-C", "repo", "fetch", "origin", "main"}, nil, nil)
		git.on([]string{"-C", "repo", "merge", "--ff-only", "FETCH_HEAD"}, nil, nil)
		ctx := storyCtx()
		if out := newActions(Deps{Tracker: &commentTracker{status: tracker.StatusTestsApproved}, Git: git, RepoPath: "repo", Stdout: &bytes.Buffer{}}).storyStage(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
		if ctx.GetString(CtxKeyStoryStage) != prstep.StageCode || ctx.Get(CtxKeyStoryFixRun) != false {
			t.Errorf("stage %q fix %v, want code, not a fix run", ctx.GetString(CtxKeyStoryStage), ctx.Get(CtxKeyStoryFixRun))
		}
		if len(git.calls) != 3 {
			t.Errorf("git calls = %q, want trunk brought in and nothing else (no PR read)", git.calls)
		}
	})
	t.Run("code in progress", func(t *testing.T) {
		tk := &commentTracker{status: tracker.StatusCodeInProgress}
		out := newActions(Deps{Tracker: tk, Stdout: &bytes.Buffer{}}).storyStage(storyCtx())
		if !errors.Is(out.Err, tracker.ErrClaimLost) || !strings.Contains(out.Err.Error(), "another run is writing its code") {
			t.Fatalf("err = %v, want the claim lost to another run", out.Err)
		}
		if len(tk.statuses) != 0 {
			t.Errorf("moves = %q, want the ticket unchanged", tk.statuses)
		}
	})
	for _, status := range []string{tracker.StatusDevelopmentDone, tracker.StatusInAcceptance, tracker.StatusDone} {
		t.Run(status, func(t *testing.T) {
			ctx := storyCtx()
			if out := newActions(Deps{Tracker: &commentTracker{status: status}, Stdout: &bytes.Buffer{}}).storyStage(ctx); out.Err != nil {
				t.Fatal(out.Err)
			}
			if ctx.GetString(CtxKeyStoryStage) != prstep.StageDone {
				t.Errorf("stage %q, want done", ctx.GetString(CtxKeyStoryStage))
			}
		})
	}
}

const codeSideJava = `package acceptance;

import org.junit.jupiter.api.Disabled;
import org.junit.jupiter.api.Test;

class GiftWrapTest {
    @Test
    @Disabled("#42")
    void shouldA() {
    }

    @Test
    @Disabled("#7")
    void shouldOther() {
    }
}
`

// codeSideRepo is a clone of a bare origin whose trunk holds the story's
// disabled test and the system code; it returns the actions over the clone
// with real git, the clone and the origin.
func codeSideRepo(t *testing.T) (actions, string, string) {
	t.Helper()
	root := t.TempDir()
	origin, work := filepath.Join(root, "origin.git"), filepath.Join(root, "work")
	runGit(t, root, "init", "-q", "--bare", "-b", "main", origin)
	runGit(t, root, "clone", "-q", origin, work)
	for k, v := range map[string]string{"user.name": "t", "user.email": "t@example.com", "core.autocrlf": "false", "commit.gpgsign": "false"} {
		runGit(t, work, "config", k, v)
	}
	writeRepoFile(t, work, "system-test/acceptance/GiftWrapTest.java", codeSideJava)
	writeRepoFile(t, work, "system/App.java", "class App {}\n")
	runGit(t, work, "add", "-A")
	runGit(t, work, "commit", "-q", "-m", "#42 Gift wrap - DISABLED TESTS")
	runGit(t, work, "push", "-q", "origin", "HEAD:refs/heads/main")
	runGit(t, work, "remote", "set-head", "origin", "main")
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Paths = map[string]string{"at-test": "system-test/acceptance"}
	return actions{deps: Deps{Config: cfg, RepoPath: work, Git: realGit{}, Stdout: &bytes.Buffer{}}.withDefaults()}, work, origin
}

// storyCodeCommit commits the story's code: App.java changed and the test
// file rewritten by edit.
func storyCodeCommit(t *testing.T, work string, edit func(string) string) {
	t.Helper()
	writeRepoFile(t, work, "system/App.java", "class App { int giftWrap() { return 5; } }\n")
	writeRepoFile(t, work, "system-test/acceptance/GiftWrapTest.java", edit(codeSideJava))
	runGit(t, work, "add", "-A")
	runGit(t, work, "commit", "-q", "-m", "#42 Gift wrap - SYSTEM")
}

func trunkHead(t *testing.T, origin string) string {
	t.Helper()
	return strings.TrimSpace(runGit(t, origin, "rev-parse", "main"))
}

// The story's code goes to trunk when the test side changes only by losing
// exactly the story's disable annotations; the pushed commit and the trunk
// commit it sits on go to State for the commit stage (optivem/gh-optivem#393).
func TestPushStoryCode_PushesWhenOnlyTheStorysDisableLinesGo(t *testing.T) {
	a, work, origin := codeSideRepo(t)
	before := trunkHead(t, origin)
	storyCodeCommit(t, work, func(s string) string { return strings.Replace(s, "    @Disabled(\"#42\")\n", "", 1) })
	ctx := pushCtx()
	if out := a.pushStoryCode(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	head := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
	if got := trunkHead(t, origin); got != head {
		t.Errorf("trunk = %s, want the story's commit %s", got, head)
	}
	if ctx.GetString(CtxKeyStoryCodeCommit) != head || ctx.GetString(CtxKeyStoryCodeBase) != before {
		t.Errorf("commit %q base %q, want %s on %s", ctx.GetString(CtxKeyStoryCodeCommit), ctx.GetString(CtxKeyStoryCodeBase), head, before)
	}
}

// No commit of the story's own: nothing is pushed and the run fails, so a
// trunk commit's green commit stage never moves the story
// (optivem/gh-optivem#393 review).
func TestPushStoryCode_NoStoryCommitFails(t *testing.T) {
	a, _, origin := codeSideRepo(t)
	before := trunkHead(t, origin)
	ctx := pushCtx()
	out := a.pushStoryCode(ctx)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "has no commit to push") {
		t.Fatalf("err = %v, want the missing story commit named", out.Err)
	}
	if got := trunkHead(t, origin); got != before {
		t.Errorf("trunk moved to %s", got)
	}
	if ctx.GetString(CtxKeyStoryCodeCommit) != "" {
		t.Errorf("a pushed commit was recorded: %q", ctx.GetString(CtxKeyStoryCodeCommit))
	}
}

// Any other test-side change refuses the push, naming the file and line:
// nothing reaches trunk (optivem/gh-optivem#393).
func TestPushStoryCode_TestEditBeyondTheDisableLinesPushesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(string) string
		want string
	}{
		"a test changed": {func(s string) string {
			return strings.Replace(strings.Replace(s, "    @Disabled(\"#42\")\n", "", 1), "void shouldA()", "void shouldAlwaysA()", 1)
		}, "system-test/acceptance/GiftWrapTest.java:8: changed beyond removing the disable annotations for #42"},
		"another story's annotation removed": {func(s string) string {
			return strings.Replace(s, "    @Disabled(\"#7\")\n", "", 1)
		}, "system-test/acceptance/GiftWrapTest.java:8: changed"},
	} {
		t.Run(name, func(t *testing.T) {
			a, work, origin := codeSideRepo(t)
			before := trunkHead(t, origin)
			storyCodeCommit(t, work, tc.edit)
			out := a.pushStoryCode(pushCtx())
			if out.Err == nil || !strings.Contains(out.Err.Error(), tc.want) || !strings.Contains(out.Err.Error(), "nothing was pushed") {
				t.Fatalf("err = %v, want the refused push naming %q", out.Err, tc.want)
			}
			if got := trunkHead(t, origin); got != before {
				t.Errorf("trunk moved to %s, want it left at %s", got, before)
			}
		})
	}
	t.Run("a new test-side file", func(t *testing.T) {
		a, work, origin := codeSideRepo(t)
		before := trunkHead(t, origin)
		writeRepoFile(t, work, "system-test/acceptance/MoreTest.java", "class MoreTest {}\n")
		storyCodeCommit(t, work, func(s string) string { return s })
		out := a.pushStoryCode(pushCtx())
		if out.Err == nil || !strings.Contains(out.Err.Error(), "system-test/acceptance/MoreTest.java:1: a new test-side file") {
			t.Fatalf("err = %v, want the new file named", out.Err)
		}
		if got := trunkHead(t, origin); got != before {
			t.Errorf("trunk moved to %s", got)
		}
	})
}

// fakeCommitStage answers CommitStageCI with a canned result.
type fakeCommitStage struct {
	res      prstep.CIResult
	err      error
	sha, wf  string
	appear   time.Duration
	answered int
}

func (f *fakeCommitStage) CommitStageCI(sha, workflow string, appear time.Duration) (prstep.CIResult, error) {
	f.sha, f.wf, f.appear = sha, workflow, appear
	f.answered++
	return f.res, f.err
}

func withCommitStage(t *testing.T, f *fakeCommitStage) {
	t.Helper()
	orig := commitStageHost
	commitStageHost = func(actions) prstep.CommitStageSource { return f }
	t.Cleanup(func() { commitStageHost = orig })
}

func commitStageCtx() *statemachine.Context {
	ctx := pushCtx()
	ctx.Set(CtxKeyStoryCodeCommit, "abc")
	ctx.Set(CtxKeyStoryCodeBase, "base")
	return ctx
}

// The commit stage of the pushed commit decides (optivem/gh-optivem#393):
// green stamps commit-stage-green; red stamps it false and gives the fixer
// the failed runs, their logs and the pushed change's files. The configured
// workflow and time limit are the ones asked for.
func TestWaitCommitStage(t *testing.T) {
	cfg := &projectconfig.Config{Stories: projectconfig.Stories{CommitStageWorkflow: "backend-commit-stage", CommitStageTimeout: "2m"}}
	t.Run("green", func(t *testing.T) {
		f := &fakeCommitStage{res: prstep.CIResult{Green: true, Runs: 1, Commit: "abc"}}
		withCommitStage(t, f)
		ctx := commitStageCtx()
		if out := newActions(Deps{Config: cfg, Stdout: &bytes.Buffer{}}).waitCommitStage(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
		if ctx.Get(CtxKeyCommitStageGreen) != true {
			t.Errorf("commit-stage-green = %v, want true", ctx.Get(CtxKeyCommitStageGreen))
		}
		if f.sha != "abc" || f.wf != "backend-commit-stage" || f.appear != 2*time.Minute {
			t.Errorf("asked %q %q %v, want abc backend-commit-stage 2m", f.sha, f.wf, f.appear)
		}
	})
	t.Run("red", func(t *testing.T) {
		withCommitStage(t, &fakeCommitStage{res: prstep.CIResult{Green: false, Runs: 1, Commit: "abc", Failed: []string{"backend-commit-stage (failure)"},
			Workflows: []prstep.CIRun{{ID: 5, Workflow: "backend-commit-stage", Conclusion: "failure"}}}})
		gh := newFakeRunner(t, "gh")
		gh.on([]string{"run", "view", "5", "--log-failed"}, []byte("App.java:3: cannot find symbol"), nil)
		git := newFakeRunner(t, "git")
		git.on([]string{"-C", "repo", "diff", "--name-only", "base", "abc"}, []byte("system/App.java\n"), nil)
		ctx := commitStageCtx()
		if out := newActions(Deps{Config: cfg, Gh: gh, Git: git, RepoPath: "repo", Stdout: &bytes.Buffer{}}).waitCommitStage(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
		reason := ctx.GetString("verify_failure_output")
		if ctx.Get(CtxKeyCommitStageGreen) != false || !strings.Contains(reason, "backend-commit-stage (failure)") || !strings.Contains(reason, "abc") || !strings.Contains(reason, "cannot find symbol") {
			t.Errorf("green %v, reason %q: want red with the failed run, the commit and its log", ctx.Get(CtxKeyCommitStageGreen), reason)
		}
		if got := ctx.GetString("phase-changed-files"); got != "system/App.java" {
			t.Errorf("phase-changed-files = %q, want the pushed change's files", got)
		}
	})
	t.Run("no commit stage run", func(t *testing.T) {
		withCommitStage(t, &fakeCommitStage{err: errors.New("no run of the backend-commit-stage workflow on commit abc started within 2m0s")})
		ctx := commitStageCtx()
		out := newActions(Deps{Config: cfg, Stdout: &bytes.Buffer{}}).waitCommitStage(ctx)
		if out.Err == nil || !strings.Contains(out.Err.Error(), "backend-commit-stage workflow on commit abc") {
			t.Fatalf("err = %v, want the missing run named by workflow and SHA", out.Err)
		}
		if _, ok := ctx.State[CtxKeyCommitStageGreen]; ok {
			t.Error("commit-stage-green set without a commit stage result")
		}
	})
	t.Run("no pushed commit", func(t *testing.T) {
		f := &fakeCommitStage{}
		withCommitStage(t, f)
		out := newActions(Deps{Config: cfg, Stdout: &bytes.Buffer{}}).waitCommitStage(pushCtx())
		if out.Err == nil || f.answered != 0 {
			t.Fatalf("err = %v after %d reads, want a failure before any read", out.Err, f.answered)
		}
	})
}

// A green commit stage moves the story to Development Done.
func TestMoveToDevelopmentDone(t *testing.T) {
	tk := &statusTracker{}
	if out := newActions(Deps{Tracker: tk, Stdout: &bytes.Buffer{}}).moveToDevelopmentDone(pushCtx()); out.Err != nil {
		t.Fatal(out.Err)
	}
	if want := []string{"o/r#42 " + tracker.StatusDevelopmentDone}; !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("moves = %q, want %q", tk.statuses, want)
	}
}
