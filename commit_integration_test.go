package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
)

// commitQuiet runs commitAndSyncRepo and returns its counts and output.
func commitQuiet(t *testing.T, repo, msg string, opts commitOptions) (c commitCounts, out string, err error) {
	t.Helper()
	out = captureStdout(t, func() { err = commitAndSyncRepo(repo, msg, opts, &c) })
	return c, out, err
}

func TestCommit_IntegratesLikeSync(t *testing.T) {
	t.Run("added lines are kept and pushed", func(t *testing.T) {
		origin, a, b := syncClones(t, "")
		pushFrom(t, b, "seed.txt", "seed\nremote\n", "from b")
		writeFile(t, filepath.Join(a, "seed.txt"), "seed\nlocal\n")
		c, out, err := commitQuiet(t, a, "feat: local", pathsCommitOpts(a, "seed.txt"))
		if err != nil || c.pushed != 1 || c.tally.err() != nil || !strings.Contains(out, "seed.txt: resolved") {
			t.Fatalf("got %+v, %v\n%s", c, err, out)
		}
		if got := gitLine(t, origin, "show", "main:seed.txt"); got != "seed\nremote\nlocal" {
			t.Errorf("merged file: %q", got)
		}
	})
	t.Run("a conflict exits 6 and keeps the commit", func(t *testing.T) {
		_, a, b := syncClones(t, "")
		pushFrom(t, b, "seed.txt", "remote\n", "from b")
		writeFile(t, filepath.Join(a, "seed.txt"), "local\n")
		c, _, err := commitQuiet(t, a, "feat: local", pathsCommitOpts(a, "seed.txt"))
		if err != nil || c.committedNotPushed != 1 || exitCodeOf(c.tally.err()) != exitConflict {
			t.Fatalf("got %+v, %v", c, err)
		}
		if got := gitLine(t, a, "log", "-1", "--format=%s"); got != "feat: local" {
			t.Errorf("the commit must stay local, HEAD is %q", got)
		}
	})
	t.Run("feature-branching publishes a new work branch with the trunk merged in", func(t *testing.T) {
		origin, a, b := syncClones(t, "feature-branching")
		pushFrom(t, b, "b.txt", "b\n", "from b")
		mustGit(t, a, "switch", "-q", "-c", "feature/1")
		writeFile(t, filepath.Join(a, "a.txt"), "a\n")
		c, _, err := commitQuiet(t, a, "feat: a", pathsCommitOpts(a, "a.txt"))
		if err != nil || c.pushed != 1 {
			t.Fatalf("got %+v, %v", c, err)
		}
		if gitLine(t, origin, "log", "--merges", "--format=%h", "feature/1") == "" {
			t.Error("want origin/main merged in")
		}
	})
	t.Run("a rehearsal branch commits locally only", func(t *testing.T) {
		origin, a, _ := syncClones(t, "")
		mustGit(t, a, "switch", "-q", "-c", "rehearsal/1")
		writeFile(t, filepath.Join(a, "a.txt"), "a\n")
		c, _, err := commitQuiet(t, a, "feat: a", pathsCommitOpts(a, "a.txt"))
		if err != nil || c.localOnly != 1 || c.tally.err() != nil {
			t.Fatalf("got %+v, %v", c, err)
		}
		if got := gitLine(t, origin, "for-each-ref", "--format=%(refname:short)"); got != "main" {
			t.Errorf("origin refs: %q", got)
		}
	})
}

func TestCommit_PRStrategiesRefuseTheDefaultBranch(t *testing.T) {
	for _, strategy := range []string{"scaled-trunk-based", "feature-branching"} {
		_, a, _ := syncClones(t, strategy)
		writeFile(t, filepath.Join(a, "seed.txt"), "changed\n")
		c, out, err := commitQuiet(t, a, "Add retry to export job (my-org/api#12)", pathsCommitOpts(a, "seed.txt"))
		if err != nil || c.committed != 0 || exitCodeOf(c.tally.err()) != exitRefused {
			t.Fatalf("%s: got %+v, %v", strategy, c, err)
		}
		if !strings.Contains(out, "switch -c issue-12-add-retry-to-export-job") {
			t.Errorf("%s: want the branch to create, got:\n%s", strategy, out)
		}
		if got := gitLine(t, a, "status", "--porcelain", "-uno"); got != "M seed.txt" {
			t.Errorf("%s: nothing may be staged, got %q", strategy, got)
		}
	}
	if got := workBranchName("no ticket"); got != "issue-<N>-<slug>" {
		t.Errorf("no ticket named: got %q", got)
	}
}

func TestCommit_RefusesADetachedHEAD(t *testing.T) {
	for name, opts := range map[string]func(string) commitOptions{
		"paths":        func(a string) commitOptions { return pathsCommitOpts(a, "seed.txt") },
		"all":          func(string) commitOptions { return commitOptions{Yes: true, All: true} },
		"all, no push": func(string) commitOptions { return commitOptions{Yes: true, All: true, NoPush: true} },
	} {
		_, a, _ := syncClones(t, "")
		mustGit(t, a, "switch", "-q", "--detach")
		head := gitLine(t, a, "rev-parse", "HEAD")
		writeFile(t, filepath.Join(a, "seed.txt"), "changed\n")
		c, out, err := commitQuiet(t, a, "feat: x", opts(a))
		if err != nil || c.committed != 0 || exitCodeOf(c.tally.err()) != exitRefused {
			t.Fatalf("%s: got %+v, %v", name, c, err)
		}
		if !strings.Contains(out, "HEAD is detached") || !strings.Contains(out, " switch <branch>") {
			t.Errorf("%s: want why and the fix, got:\n%s", name, out)
		}
		if got := gitLine(t, a, "rev-parse", "HEAD"); got != head {
			t.Errorf("%s: HEAD moved", name)
		}
		if got := gitLine(t, a, "status", "--porcelain", "-uno"); got != "M seed.txt" {
			t.Errorf("%s: nothing may be staged, got %q", name, got)
		}
	}
}

func TestCommit_RefusesAStoppedRebase(t *testing.T) {
	_, a, _ := syncClones(t, "")
	writeFile(t, filepath.Join(a, "a.txt"), "a\n")
	mustGit(t, a, "add", "a.txt")
	mustGit(t, a, "commit", "-q", "-m", "a")
	// Stops on the last commit, with a clean tree and a detached HEAD.
	mustGit(t, a, "-c", "sequence.editor=sed -i -e s/^pick/edit/", "rebase", "-q", "-i", "HEAD~1")
	head := gitLine(t, a, "rev-parse", "HEAD")
	if out, err := runCommitCLI(t, a, processCommitCommand(t), "feat: x"); exitStatus(err) != exitRefused || !strings.Contains(out, "rebase --continue") {
		t.Errorf("--allow-detached must still refuse a stopped rebase, got %v\n%s", err, out)
	}
	for _, dirty := range []bool{false, true} {
		if dirty {
			writeFile(t, filepath.Join(a, "a.txt"), "changed\n")
		}
		for _, noPush := range []bool{false, true} {
			c, out, err := commitQuiet(t, a, "feat: x", commitOptions{Yes: true, All: true, NoPush: noPush})
			if err != nil || c.committed != 0 || exitCodeOf(c.tally.err()) != exitRefused {
				t.Fatalf("dirty %v: got %+v, %v\n%s", dirty, c, err, out)
			}
			if !strings.Contains(out, "rebase --continue") {
				t.Errorf("want the fix, got:\n%s", out)
			}
		}
	}
	if got := gitLine(t, a, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved")
	}
}

// exitStatus is the exit code of a finished child, 0 when it succeeded.
func exitStatus(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 0
}

// With status.showUntrackedFiles=no, git status shows no new file unless asked:
// a directory of new files is still a change.
func TestCommit_PathsDirectoryOfNewFilesWithUntrackedHidden(t *testing.T) {
	_, a, _ := syncClones(t, "")
	mustGit(t, a, "config", "status.showUntrackedFiles", "no")
	if err := os.MkdirAll(filepath.Join(a, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(a, "new", "a.txt"), "a\n")
	c, out, err := commitQuiet(t, a, "feat: new", pathsCommitOpts(a, "new"))
	if err != nil || c.committed != 1 {
		t.Fatalf("got %+v, %v\n%s", c, err, out)
	}
}

func TestHeadDetached(t *testing.T) {
	unborn := t.TempDir()
	mustGit(t, unborn, "init", "-q", "-b", "main")
	mustGit(t, unborn, "config", "user.email", "test@example.com")
	mustGit(t, unborn, "config", "user.name", "Test")
	if detached, err := headDetached(unborn); err != nil || detached {
		t.Errorf("an unborn branch: detached %v, %v", detached, err)
	}
	writeFile(t, filepath.Join(unborn, "a.txt"), "a\n")
	opts := pathsCommitOpts(unborn, "a.txt")
	opts.NoPush = true
	if c, out, err := commitQuiet(t, unborn, "feat: first", opts); err != nil || c.committed != 1 {
		t.Errorf("an unborn branch must be able to commit, got %+v, %v\n%s", c, err, out)
	}
	if _, err := headDetached(t.TempDir()); err == nil {
		t.Error("outside a repo git fails: want the error, not \"on a branch\"")
	}
}

func TestCommit_PathsThatMatchNoChangeAreRefused(t *testing.T) {
	_, a, _ := syncClones(t, "")
	head := gitLine(t, a, "rev-parse", "HEAD")
	check := func(paths string, want ...string) {
		t.Helper()
		for _, noPush := range []bool{false, true} {
			opts := pathsCommitOpts(a, paths)
			opts.NoPush = noPush
			c, _, err := commitQuiet(t, a, "feat: x", opts)
			if err == nil || exitCodeOf(err) != exitRefused || c.committed != 0 {
				t.Fatalf("%s: got %+v, %v", paths, c, err)
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), fmt.Sprintf("%q", w)) {
					t.Errorf("%s: %s is not named: %v", paths, w, err)
				}
			}
		}
	}
	// A clean tree: an unchanged file and a mistyped one.
	check("seed.txt nope.txt", "seed.txt", "nope.txt")
	// A changed file does not carry a mistyped one.
	writeFile(t, filepath.Join(a, "new.txt"), "x\n")
	check("new.txt nope.txt", "nope.txt")
	if got := gitLine(t, a, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved")
	}
}

func TestCommit_IndexLockFailsWithTheFixAndStays(t *testing.T) {
	_, a, _ := syncClones(t, "")
	writeFile(t, filepath.Join(a, "seed.txt"), "changed\n")
	lock := filepath.Join(a, ".git", "index.lock")
	writeFile(t, lock, "")
	c, out, err := commitQuiet(t, a, "feat: x", pathsCommitOpts(a, "seed.txt"))
	if err != nil || c.committed != 0 || exitCodeOf(c.tally.err()) != 1 {
		t.Fatalf("got %+v, %v", c, err)
	}
	if !strings.Contains(out, "index.lock exists") || !strings.Contains(out, "remove it (rm ") {
		t.Errorf("want the fix, got:\n%s", out)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Errorf("index.lock was removed: %v", err)
	}
}

func TestCommit_TwoAtOnceInOneClone(t *testing.T) {
	origin, a, _ := syncClones(t, "")
	counts, errs := make([]commitCounts, 2), make([]error, 2)
	for i := range counts {
		writeFile(t, filepath.Join(a, fmt.Sprintf("f%d.txt", i)), "x\n")
	}
	captureStdout(t, func() {
		var wg sync.WaitGroup
		for i := range counts {
			wg.Go(func() {
				errs[i] = commitAndSyncRepo(a, fmt.Sprintf("feat: %d", i), pathsCommitOpts(a, fmt.Sprintf("f%d.txt", i)), &counts[i])
			})
		}
		wg.Wait()
	})
	for i := range counts {
		if errs[i] != nil || counts[i].pushed != 1 {
			t.Errorf("commit %d: %+v, %v", i, counts[i], errs[i])
		}
		rev := gitLine(t, origin, "log", "--format=%H", "--grep", fmt.Sprintf("feat: %d", i), "main")
		if got := gitLine(t, origin, "show", "--name-only", "--format=", rev); got != fmt.Sprintf("f%d.txt", i) {
			t.Errorf("commit %d holds %q", i, got)
		}
	}
}

func TestCommit_PathsFrom(t *testing.T) {
	_, a, _ := syncClones(t, "")
	names := []string{"with space.txt", "comma,name.txt"}
	// Far over Windows' 32k command line.
	for i := range 400 {
		names = append(names, fmt.Sprintf("%s-%03d.txt", strings.Repeat("long", 25), i))
	}
	for _, n := range names {
		writeFile(t, filepath.Join(a, n), "x\n")
	}
	writeFile(t, filepath.Join(a, "other.txt"), "x\n")
	list := filepath.Join(t.TempDir(), "list")
	writeFile(t, list, strings.Join(names, "\r\n")+"\r\n\r\n")
	opts := commitOptions{Repos: []string{"clone"}, Yes: true, FilesOnly: true, NoPush: true, PathsFrom: list}
	if err := opts.loadPathsFrom(nil); err != nil {
		t.Fatal(err)
	}
	// Something staged outside the list takes the path-limited commit.
	writeFile(t, filepath.Join(a, "seed.txt"), "foreign\n")
	mustGit(t, a, "add", "seed.txt")
	if c, _, err := commitQuiet(t, a, "feat: many", opts); err != nil || c.committed != 1 {
		t.Fatalf("got %+v, %v", c, err)
	}
	if got := strings.Split(gitLine(t, a, "show", "--name-only", "--format=", "HEAD"), "\n"); len(got) != len(names) {
		t.Errorf("committed %d files, want %d", len(got), len(names))
	}
	if got := gitLine(t, a, "status", "--porcelain"); got != "M  seed.txt\n?? other.txt" {
		t.Errorf("the rest must stay as it was, got %q", got)
	}
}

func TestLoadPathsFrom_StdinAndEmptyList(t *testing.T) {
	opts := commitOptions{PathsFrom: "-"}
	if err := opts.loadPathsFrom(strings.NewReader("a b\nc")); err != nil || strings.Join(opts.paths(), "|") != "a b|c" {
		t.Errorf("got %q, %v", opts.paths(), err)
	}
	if err := commitPathsRepoError(opts); err == nil {
		t.Error("--paths-from needs exactly one --repo, like --paths")
	}
	empty := commitOptions{PathsFrom: "-"}
	if err := empty.loadPathsFrom(strings.NewReader("\n\r\n")); err == nil {
		t.Error("an empty list must be an error, never a commit of everything")
	}
	missing := commitOptions{PathsFrom: filepath.Join(t.TempDir(), "nope")}
	if err := missing.loadPathsFrom(nil); err == nil {
		t.Error("a missing file must be an error")
	}
}

func TestCommit_StagedModeOnlyChange(t *testing.T) {
	_, a, _ := syncClones(t, "")
	mustGit(t, a, "config", "core.filemode", "false")
	mustGit(t, a, "update-index", "--chmod=+x", "seed.txt")
	writeFile(t, filepath.Join(a, "other.txt"), "x\n")
	mustGit(t, a, "add", "other.txt")
	if _, _, err := commitQuiet(t, a, "chmod", pathsCommitOpts(a, "seed.txt")); err == nil || !strings.Contains(err.Error(), "other.txt") {
		t.Fatalf("something else is staged: want an error naming it, got %v", err)
	}
	mustGit(t, a, "restore", "--staged", "other.txt")
	if c, _, err := commitQuiet(t, a, "chmod", pathsCommitOpts(a, "seed.txt")); err != nil || c.pushed != 1 {
		t.Fatalf("got %+v, %v", c, err)
	}
	if got := gitLine(t, a, "ls-tree", "HEAD", "seed.txt"); !strings.HasPrefix(got, "100755") {
		t.Errorf("the mode was not committed: %q", got)
	}
}

// A repo that fails to commit neither stops the repos after it nor hides the
// conflict of the one before it.
func TestCommitFolders_GoesOnAfterAFailure(t *testing.T) {
	_, conflicted, other := syncClones(t, "")
	pushFrom(t, other, "seed.txt", "theirs\n", "from other")
	writeFile(t, filepath.Join(conflicted, "seed.txt"), "ours\n")
	_, rejected := initBareAndClone(t)
	hook := filepath.Join(rejected, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(rejected, "seed.txt"), "x\n")
	origin, fine := initBareAndClone(t)
	writeFile(t, filepath.Join(fine, "seed.txt"), "y\n")

	var err error
	out := captureStdout(t, func() {
		err = commitFolders([]string{conflicted, rejected, fine}, "feat: everywhere", commitOptions{Yes: true, All: true})
	})
	if err == nil || exitCodeOf(err) != exitConflict {
		t.Errorf("want exit %d, got %v\n%s", exitConflict, err, out)
	}
	if !strings.Contains(out, "1 NOT committed") {
		t.Errorf("the rejected repo is not in the summary:\n%s", out)
	}
	if got := gitLine(t, origin, "log", "-1", "--format=%s", "main"); got != "feat: everywhere" {
		t.Errorf("the last repo was not committed: %q", got)
	}
}

func TestReportSyncFailure_AKeptStashIsAFailure(t *testing.T) {
	_, a, _ := syncClones(t, "")
	for _, kept := range []bool{false, true} {
		var c commitCounts
		captureStdout(t, func() {
			reportSyncFailure(a, true, syncResult{state: syncFailed, msg: "x", stashKept: kept}, &c)
		})
		if failed := c.tally.err() != nil; failed != kept {
			t.Errorf("stash kept %v: failed %v", kept, failed)
		}
	}
}

// runCommitCLI runs `gh optivem <command> <msg>` for real, in the re-executed
// test binary, with dir as its working directory.
func runCommitCLI(t *testing.T, dir, command, msg string) (string, error) {
	t.Helper()
	args, ok := strings.CutPrefix(command, "gh optivem ")
	if !ok {
		t.Fatalf("not a gh optivem command: %q", command)
	}
	home := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHeadlessChildProcess$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), headlessChildEnv+"="+strings.Join(append(strings.Fields(args), msg), "|"), "HOME="+home, "USERPROFILE="+home)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// processCommitCommand is the command the process's own commit step runs.
func processCommitCommand(t *testing.T) string {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatal(err)
	}
	command := eng.Processes["commit"].Nodes["EXECUTE_COMMAND"].Raw.Params["command"]
	if command == "" {
		t.Fatal("the commit process has no command")
	}
	return command
}

// detachedWorktree is a linked worktree as implement and orchestrate create
// one for a story: detached at trunk (optivem/gh-optivem#581).
func detachedWorktree(t *testing.T) string {
	t.Helper()
	_, a, _ := syncClones(t, "")
	wt := filepath.Join(t.TempDir(), "story")
	mustGit(t, a, "worktree", "add", "-q", "--detach", wt, "main")
	return wt
}

func TestCommit_TheProcessCommitsInADetachedWorktree(t *testing.T) {
	command := processCommitCommand(t)
	wt := detachedWorktree(t)
	head := gitLine(t, wt, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(wt, "new.txt"), "x\n")
	out, err := runCommitCLI(t, wt, command, "#1 story")
	if err != nil {
		t.Fatalf("%q in a detached worktree: %v\n%s", command, err, out)
	}
	if got := gitLine(t, wt, "rev-parse", "HEAD~1"); got != head {
		t.Errorf("want one commit on top of trunk\n%s", out)
	}
	if !strings.Contains(out, "not pushed") || !strings.Contains(out, "detached HEAD") {
		t.Errorf("want it to say the commit stays local, got:\n%s", out)
	}
}

// commit --repo <path> takes a clone that no workspace file names
// (optivem/gh-optivem#584).
func TestCommit_RepoPathOutsideTheWorkspace(t *testing.T) {
	t.Setenv("GH_OPTIVEM_WORKSPACE", "")
	_, a, b := syncClones(t, "")
	slash := filepath.ToSlash
	calls := 0
	commitRepo := func(dir, repo string) (string, error) {
		calls++ // new content each time, so every call has a change to commit
		writeFile(t, filepath.Join(a, "new.txt"), fmt.Sprintf("call %d\n", calls))
		return runCommitCLI(t, dir, "gh optivem commit --yes --no-push --paths new.txt --repo "+repo, "take-a-path")
	}
	committed := func(t *testing.T, before, out string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := gitLine(t, a, "rev-parse", "HEAD~1"); got != before {
			t.Errorf("want one commit in the clone\n%s", out)
		}
	}
	workspaceOf := func(t *testing.T, body string) string {
		t.Helper()
		ws := t.TempDir()
		writeFile(t, filepath.Join(ws, "test.code-workspace"), body)
		return ws
	}
	namesB := `{"folders":[{"path":"` + slash(b) + `"}]}`

	t.Run("no workspace file", func(t *testing.T) {
		before := gitLine(t, a, "rev-parse", "HEAD")
		out, err := commitRepo(t.TempDir(), slash(a))
		committed(t, before, out, err)
		if !strings.Contains(out, "Mode: clones by path (1, no workspace)") {
			t.Errorf("banner:\n%s", out)
		}
	})
	t.Run("relative path", func(t *testing.T) {
		before := gitLine(t, a, "rev-parse", "HEAD")
		out, err := commitRepo(filepath.Dir(a), "./"+filepath.Base(a))
		committed(t, before, out, err)
	})
	t.Run("a workspace that does not name it", func(t *testing.T) {
		before, other := gitLine(t, a, "rev-parse", "HEAD"), gitLine(t, b, "rev-parse", "HEAD")
		out, err := commitRepo(workspaceOf(t, namesB), slash(a))
		committed(t, before, out, err)
		if gitLine(t, b, "rev-parse", "HEAD") != other {
			t.Error("the workspace repo must stay untouched")
		}
	})
	t.Run("a broken workspace file is reported, not used", func(t *testing.T) {
		before := gitLine(t, a, "rev-parse", "HEAD")
		out, err := commitRepo(workspaceOf(t, "{"), slash(a))
		committed(t, before, out, err)
		if !strings.Contains(out, "Workspace not used") {
			t.Errorf("want the workspace error named:\n%s", out)
		}
	})

	t.Run("a bare name is never a folder here", func(t *testing.T) {
		before := gitLine(t, a, "rev-parse", "HEAD")
		out, err := commitRepo(filepath.Dir(a), filepath.Base(a))
		if err == nil || !strings.Contains(out, "write ./"+filepath.Base(a)) {
			t.Fatalf("want a failure naming the ./ form, got %v:\n%s", err, out)
		}
		if gitLine(t, a, "rev-parse", "HEAD") != before {
			t.Error("nothing may be committed")
		}
	})

	sub := filepath.Join(a, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		workspace, repo string
		want            []string
	}{
		"not a clone":               {"", slash(t.TempDir()), []string{"not a usable git clone"}},
		"no such directory":         {"", slash(filepath.Join(t.TempDir(), "gone")), []string{"no such directory"}},
		"a folder inside a clone":   {"", slash(sub), []string{"not its top folder"}},
		"unknown name, workspace":   {namesB, "nope", []string{`"nope"`, "the workspace repos are: " + filepath.Base(b)}},
		"unknown name, none":        {"", "nope", []string{`"nope"`, "no *.code-workspace file found"}},
		"a name, broken workspace":  {"{", "nope", []string{"code-workspace"}},
		"explicit --workspace gone": {"", slash(a) + " --workspace=" + slash(t.TempDir()), []string{"no *.code-workspace file in"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.workspace != "" {
				dir = workspaceOf(t, tc.workspace)
			}
			before := gitLine(t, a, "rev-parse", "HEAD")
			out, err := commitRepo(dir, tc.repo)
			if err == nil {
				t.Fatalf("want a failure:\n%s", out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("want %q in:\n%s", w, out)
				}
			}
			if gitLine(t, a, "rev-parse", "HEAD") != before {
				t.Error("nothing may be committed")
			}
		})
	}
}

func TestSelectRepos_OutsideClonesComeAfterTheWorkspaceOnce(t *testing.T) {
	_, a, b := syncClones(t, "")
	got, err := selectRepos([]string{b}, []string{a, filepath.Base(b), a + string(filepath.Separator)}, cloneAt)
	if err != nil || len(got) != 2 || got[0] != b || !sameDir(got[1], a) {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := selectRepos([]string{b}, []string{a, "nope"}, cloneAt); err == nil || got != nil {
		t.Fatalf("one unknown value must select nothing, got %v, %v", got, err)
	}
	if _, err := selectCommitRepos([]string{b}, []string{a}); err == nil {
		t.Error("sync --repo takes workspace clones only")
	}
}

// Another process staging a file between the staged-files check and the commit
// must not get it into a --paths commit (optivem/gh-optivem#600). The confirm
// step sits between the two, so the test stages from there.
func TestCommit_PathsLeaveOutAFileStagedWhileItRuns(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, repo string) // leaves a change to seed.txt
		mode  string                          // of seed.txt in the commit
	}{
		{"content", func(t *testing.T, repo string) {
			writeFile(t, filepath.Join(repo, "seed.txt"), "mine\n")
		}, "100644"},
		{"staged mode change, core.filemode=false", func(t *testing.T, repo string) {
			mustGit(t, repo, "config", "core.filemode", "false")
			mustGit(t, repo, "update-index", "--chmod=+x", "seed.txt")
		}, "100755"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, repo, _ := syncClones(t, "")
			c.setup(t, repo)
			orig := confirmCommit
			t.Cleanup(func() { confirmCommit = orig })
			confirmCommit = func(string, commitOptions) (bool, error) {
				writeFile(t, filepath.Join(repo, "other.txt"), "theirs\n")
				mustGit(t, repo, "add", "other.txt")
				return true, nil
			}
			opts := pathsCommitOpts(repo, "seed.txt")
			opts.NoPush = true
			if counts, out, err := commitQuiet(t, repo, "feat: mine", opts); err != nil || counts.committed != 1 {
				t.Fatalf("got %+v, %v\n%s", counts, err, out)
			}
			if got := gitLine(t, repo, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"); got != "seed.txt" {
				t.Errorf("the commit holds %q, want only seed.txt", got)
			}
			if got := gitLine(t, repo, "ls-tree", "HEAD", "seed.txt"); !strings.HasPrefix(got, c.mode) {
				t.Errorf("seed.txt in the commit: %q, want mode %s", got, c.mode)
			}
			if got := gitLine(t, repo, "diff", "--cached", "--name-only"); got != "other.txt" {
				t.Errorf("staged afterwards: %q, want other.txt", got)
			}
		})
	}
}

// git refuses a commit limited to paths during a merge, so naming every merged
// file must still conclude it.
func TestCommit_PathsConcludeAMerge(t *testing.T) {
	_, repo, _ := syncClones(t, "")
	mustGit(t, repo, "switch", "-q", "-c", "side")
	writeFile(t, filepath.Join(repo, "side.txt"), "side\n")
	mustGit(t, repo, "add", "side.txt")
	mustGit(t, repo, "commit", "-q", "-m", "side")
	mustGit(t, repo, "switch", "-q", "main")
	mustGit(t, repo, "merge", "-q", "--no-ff", "--no-commit", "side")
	opts := pathsCommitOpts(repo, "side.txt")
	opts.NoPush = true
	if counts, out, err := commitQuiet(t, repo, "feat: merge side", opts); err != nil || counts.committed != 1 {
		t.Fatalf("got %+v, %v\n%s", counts, err, out)
	}
	if got := gitLine(t, repo, "rev-list", "--parents", "-n1", "HEAD"); len(strings.Fields(got)) != 3 {
		t.Errorf("want a merge commit, got %q", got)
	}
	if got := gitLine(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("left over: %q", got)
	}
}

// A pre-commit hook that reformats and re-adds a file must not leave the old
// content staged.
func TestCommit_PathsKeepWhatAHookStaged(t *testing.T) {
	_, repo, _ := syncClones(t, "")
	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho formatted > seed.txt\ngit add seed.txt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "seed.txt"), "mine\n")
	opts := pathsCommitOpts(repo, "seed.txt")
	opts.NoPush = true
	if counts, out, err := commitQuiet(t, repo, "feat: mine", opts); err != nil || counts.committed != 1 {
		t.Fatalf("got %+v, %v\n%s", counts, err, out)
	}
	if got := gitLine(t, repo, "show", "HEAD:seed.txt"); got != "formatted" {
		t.Errorf("committed %q", got)
	}
	if got := gitLine(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("left over: %q", got)
	}
}

// A declined or failed --paths commit takes back only what it staged itself:
// what another process staged meanwhile stays staged (optivem/gh-optivem#604).
func TestCommit_PathsNotCommittedKeepsWhatAnotherProcessStaged(t *testing.T) {
	refuse := errors.New("no answer")
	for _, c := range []struct {
		name    string
		confirm func() (bool, error)
		hook    string // of pre-commit
	}{
		{"declined", func() (bool, error) { return false, nil }, ""},
		{"confirm fails", func() (bool, error) { return false, refuse }, ""},
		{"commit fails", func() (bool, error) { return true, nil }, "#!/bin/sh\nexit 1\n"},
		{"hook stages, then fails", func() (bool, error) { return true, nil }, "#!/bin/sh\necho formatted > edited.txt\ngit add edited.txt\nexit 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, repo, _ := syncClones(t, "")
			for _, f := range []string{"gone.txt", "edited.txt", "shared.txt"} {
				writeFile(t, filepath.Join(repo, f), "old\n")
			}
			mustGit(t, repo, "add", ".")
			mustGit(t, repo, "commit", "-q", "-m", "files")
			if c.hook != "" {
				hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
				if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(hook, []byte(c.hook), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			// edited.txt has an earlier version staged, which must come back.
			writeFile(t, filepath.Join(repo, "edited.txt"), "staged before\n")
			mustGit(t, repo, "add", "edited.txt")
			writeFile(t, filepath.Join(repo, "edited.txt"), "edited\n")
			writeFile(t, filepath.Join(repo, "shared.txt"), "mine\n")
			writeFile(t, filepath.Join(repo, "new file.txt"), "new\n")
			writeFile(t, filepath.Join(repo, "intent.txt"), "intent\n")
			mustGit(t, repo, "add", "-N", "intent.txt")
			if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
				t.Fatal(err)
			}
			orig := confirmCommit
			t.Cleanup(func() { confirmCommit = orig })
			confirmCommit = func(string, commitOptions) (bool, error) {
				writeFile(t, filepath.Join(repo, "other.txt"), "theirs\n")
				writeFile(t, filepath.Join(repo, "shared.txt"), "theirs\n")
				mustGit(t, repo, "add", "other.txt", "shared.txt")
				return c.confirm()
			}
			opts := pathsCommitOpts(repo, "gone.txt edited.txt shared.txt intent.txt")
			opts.Paths = append(opts.Paths, "new*")
			opts.NoPush = true
			counts, out, err := commitQuiet(t, repo, "feat: mine", opts)
			if counts.committed != 0 || (err == nil) != (c.name == "declined") {
				t.Fatalf("got %+v, %v\n%s", counts, err, out)
			}
			want := "A  other.txt\nM  shared.txt\nMM edited.txt\n A intent.txt\n D gone.txt\n?? new file.txt"
			got, err := captureGit(repo, "-c", "core.quotePath=false", "status", "--porcelain", "-z")
			if err != nil {
				t.Fatal(err)
			}
			gotLines := strings.Split(strings.TrimSuffix(got, "\x00"), "\x00")
			wantLines := strings.Split(want, "\n")
			slices.Sort(gotLines)
			slices.Sort(wantLines)
			if !slices.Equal(gotLines, wantLines) {
				t.Errorf("status afterwards:\n%s\nwant:\n%s", strings.Join(gotLines, "\n"), strings.Join(wantLines, "\n"))
			}
			if got := gitLine(t, repo, "show", ":edited.txt"); got != "staged before" {
				t.Errorf("edited.txt is staged as %q, want the version staged before the run", got)
			}
			if got := gitLine(t, repo, "show", ":shared.txt"); got != "theirs" {
				t.Errorf("shared.txt is staged as %q, want the other process's version", got)
			}
			if left, _ := filepath.Glob(filepath.Join(repo, ".git", "index.*")); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// An error after git commit made the commit must not take the staging back:
// the index would then hold the commit reversed (optivem/gh-optivem#683).
func TestCommit_PathsErrorAfterTheCommitKeepsTheIndex(t *testing.T) {
	for _, noPush := range []bool{true, false} {
		t.Run(fmt.Sprintf("no-push=%t", noPush), func(t *testing.T) {
			_, repo, _ := syncClones(t, "")
			for _, f := range []string{"gone.txt", "shared.txt"} {
				writeFile(t, filepath.Join(repo, f), "old\n")
			}
			mustGit(t, repo, "add", ".")
			mustGit(t, repo, "commit", "-q", "-m", "files")
			// The hook adds a file, so the index needs a reset, and git reset
			// (unlike the other commands here) dies on a bad submodule.recurse.
			writeHook(t, repo, "pre-commit", "echo made > generated.txt\ngit add generated.txt\n")
			writeHook(t, repo, "post-commit", "git config submodule.recurse broken\n")
			writeFile(t, filepath.Join(repo, "seed.txt"), "mine\n")
			writeFile(t, filepath.Join(repo, "shared.txt"), "mine\n")
			writeFile(t, filepath.Join(repo, "new.txt"), "mine\n")
			if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
				t.Fatal(err)
			}
			orig := confirmCommit
			t.Cleanup(func() { confirmCommit = orig })
			confirmCommit = func(string, commitOptions) (bool, error) {
				writeFile(t, filepath.Join(repo, "other.txt"), "theirs\n")
				writeFile(t, filepath.Join(repo, "shared.txt"), "theirs\n")
				mustGit(t, repo, "add", "other.txt", "shared.txt")
				return true, nil
			}
			opts := pathsCommitOpts(repo, "seed.txt shared.txt new.txt gone.txt")
			opts.NoPush = noPush
			c, out, err := commitQuiet(t, repo, "feat: mine", opts)
			mustGit(t, repo, "config", "--unset", "submodule.recurse")

			if got := gitLine(t, repo, "log", "-1", "--format=%s"); got != "feat: mine" {
				t.Fatalf("no commit: HEAD is %q\n%s", got, out)
			}
			if got := gitLine(t, repo, "diff", "--cached", "--name-only", "--", "seed.txt", "new.txt", "gone.txt"); got != "" {
				t.Errorf("the index differs from the commit in %q", got)
			}
			if got := gitLine(t, repo, "show", ":shared.txt"); got != "theirs" {
				t.Errorf("shared.txt is staged as %q, want the other process's version", got)
			}
			if got := gitLine(t, repo, "show", ":other.txt"); got != "theirs" {
				t.Errorf("other.txt is staged as %q, want the other process's version", got)
			}
			if err != nil || c.committed != 1 || c.notCommitted != 0 || c.pushed != 0 || exitCodeOf(c.tally.err()) != 1 {
				t.Errorf("want one commit, not pushed, and exit 1; got %+v, %v", c, err)
			}
			if !strings.Contains(out, "Committed, but") || !strings.Contains(out, "reset -q -- ") || strings.Contains(out, "✓ Committed") {
				t.Errorf("want a message that the commit exists, with the fix, got:\n%s", out)
			}
		})
	}
}

// Another git process often holds index.lock for a moment only.
func TestCommit_PathsWaitForABriefIndexLockAfterTheCommit(t *testing.T) {
	_, repo, _ := syncClones(t, "")
	writeHook(t, repo, "pre-commit", "echo formatted > seed.txt\ngit add seed.txt\n")
	writeHook(t, repo, "post-commit", "lock=\"$(git rev-parse --absolute-git-dir)/index.lock\"\n: > \"$lock\"\n(sleep 1; rm \"$lock\") >/dev/null 2>&1 &\n")
	writeFile(t, filepath.Join(repo, "seed.txt"), "mine\n")
	opts := pathsCommitOpts(repo, "seed.txt")
	opts.NoPush = true
	if c, out, err := commitQuiet(t, repo, "feat: mine", opts); err != nil || c.committed != 1 || c.tally.err() != nil {
		t.Fatalf("got %+v, %v\n%s", c, err, out)
	}
	if got := gitLine(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("left over: %q", got)
	}
}

func writeHook(t *testing.T, repo, name, body string) {
	t.Helper()
	hook := filepath.Join(repo, ".git", "hooks", name)
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}
