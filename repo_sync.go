// repo_sync.go integrates one repo with its remote (pull and push) the way the
// clone's branchingStrategy setting says. Callers hold the clone lock
// (lockClone) around it.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/optivem/gh-optivem/internal/devworkflow/clonelock"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
)

// Exit codes of `sync` and `commit`, beside 1 (failed).
const (
	exitConflict = 6
	exitRefused  = 7
)

const (
	originRemote     = "origin"
	refsOriginPrefix = "refs/remotes/origin/"
	gitFlagAutostash = "--autostash"
	// localBranchPrefix marks throwaway rehearsal branches
	// (scripts/atdd-rehearsal.sh): they are never published.
	localBranchPrefix = "rehearsal/"
)

type syncState int

const (
	syncDone    syncState = iota // integrated: pushed or up to date
	syncSkipped                  // nothing was pulled or pushed, on purpose
	syncLocal                    // like syncSkipped: the branch has nowhere to go
	syncHeld                     // the clone's pushes are held by a run
	syncFailed
	syncConflict // rebase or merge conflict, aborted
	syncRefused
)

// syncResult is the outcome of integrating one repo.
type syncResult struct {
	state    syncState
	msg      string
	resolved []string // files whose added-lines conflict was resolved
	// stashKept: local changes were left in a git stash and need restoring.
	stashKept bool
}

func (r syncResult) ok() bool { return r.state <= syncHeld }

// line is the one-line outcome, naming each resolved file.
func (r syncResult) line() string {
	var b strings.Builder
	b.WriteString(r.msg)
	for _, f := range r.resolved {
		fmt.Fprintf(&b, "; %s: resolved: both sides added lines, kept both", f)
	}
	return b.String()
}

// syncTally counts the failed outcomes over several repos.
type syncTally struct{ conflicts, refused, failed int }

func (t *syncTally) add(s syncState) {
	switch s {
	case syncConflict:
		t.conflicts++
	case syncRefused:
		t.refused++
	case syncFailed:
		t.failed++
	}
}

// err is nil when nothing failed; otherwise it exits with 6 when any repo
// conflicted, else 7 when any was refused, else 1.
func (t syncTally) err() error {
	if t == (syncTally{}) {
		return nil
	}
	e := &codedError{code: 1, err: fmt.Errorf("%d conflict(s), %d refused, %d failed — see the per-repo warnings above", t.conflicts, t.refused, t.failed)}
	switch {
	case t.conflicts > 0:
		e.code = exitConflict
	case t.refused > 0:
		e.code = exitRefused
	}
	return e
}

// lockClone takes repo's clone lock and returns its release. An interrupted
// command releases it too.
func lockClone(repo string) (release func(), err error) {
	l, err := clonelock.Acquire(repo, os.Stderr)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	done := make(chan struct{})
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case sig := <-ch:
			once.Do(l.Release)
			os.Exit(interruptExitCode(sig))
		case <-done:
		}
	}()
	return func() {
		once.Do(func() {
			signal.Stop(ch)
			close(done)
			l.Release()
		})
	}, nil
}

// repoIntegration is one integrateRepo call.
type repoIntegration struct {
	repo      string
	strategy  string
	branch    string
	main      string // the remote's default branch
	autostash bool
	resolved  []string
}

// integrateRepo pulls and pushes repo per its branchingStrategy. autostash
// integrates over uncommitted changes, stashing them around the rebase or
// merge; without it such a repo is skipped.
func integrateRepo(repo string, autostash bool) syncResult {
	if err := staleAutostash(repo); err != nil {
		return syncResult{state: syncFailed, msg: err.Error()}
	}
	branch := currentBranch(repo)
	if branch == "" || branch == "HEAD" {
		return syncResult{state: syncSkipped, msg: "skipped: detached HEAD"}
	}
	strategy, err := branchingStrategy(repo)
	if err != nil {
		return syncResult{state: syncFailed, msg: err.Error()}
	}
	if !autostash {
		dirty, err := captureGit(repo, "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			return syncResult{state: syncFailed, msg: "git status failed: " + err.Error()}
		}
		if strings.TrimSpace(dirty) != "" {
			return syncResult{state: syncSkipped, msg: "skipped: uncommitted changes (commit them first)"}
		}
	}
	holder, path, held, err := pushHold(repo)
	if err != nil {
		return syncResult{state: syncFailed, msg: fmt.Sprintf("the push hold could not be checked: %v", err)}
	}
	if held {
		return syncResult{state: syncHeld, msg: pushHoldLine(holder, path)}
	}
	s := &repoIntegration{repo: repo, strategy: strategy, branch: branch, main: originDefaultBranch(repo), autostash: autostash}
	r := s.integrate()
	r.resolved = s.resolved
	return r
}

func branchingStrategy(repo string) (string, error) {
	settings, err := pluginsettings.Load(repo)
	if err != nil {
		return "", err
	}
	return settings.BranchingStrategy()
}

// syncModeBanner names how repo is integrated.
func syncModeBanner(repo string) string {
	strategy, err := branchingStrategy(repo)
	if err != nil || strategy == pluginsettings.TrunkBased {
		return tbdModeBanner(repo)
	}
	return fmt.Sprintf("%s (on `%s`)", strategy, currentBranch(repo))
}

func (s *repoIntegration) integrate() syncResult {
	if s.strategy == pluginsettings.TrunkBased || s.branch == s.main {
		return s.integrateTracked()
	}
	if s.branch == "main" || s.branch == "master" {
		return s.result(syncRefused, "refused: %s is a trunk name, not a work branch", s.branch)
	}
	if !hasRemote(s.repo, originRemote) {
		return s.result(syncLocal, "skipped: no remote")
	}
	if err := runGit(s.repo, "fetch", gitFlagQuiet, "--no-write-fetch-head", originRemote); err != nil {
		return s.result(syncFailed, "git fetch origin failed: %v", err)
	}
	if s.strategy == pluginsettings.ScaledTrunkBased {
		return s.integrateScaled()
	}
	return s.integrateFeature()
}

// integrateTracked is trunk-based (any branch), or the trunk itself under a PR
// strategy, where it is only pulled.
func (s *repoIntegration) integrateTracked() syncResult {
	trunkBased := s.strategy == pluginsettings.TrunkBased
	if !hasUpstream(s.repo) {
		return s.publish(trunkBased)
	}
	remote, branch, err := upstreamRemoteBranch(s.repo)
	if err != nil {
		return s.result(syncFailed, "%v", err)
	}
	target, err := fetchUpstreamRef(s.repo, remote, branch)
	if err != nil {
		return s.result(syncFailed, "%v", err)
	}
	// Nothing new on the upstream: no rebase, so a merge commit made by hand
	// is pushed as it is.
	if !isAncestor(s.repo, target, "HEAD") {
		if r, ok := s.pull(target); !ok {
			return r
		}
	}
	ahead, err := commitsAhead(s.repo, target)
	if err != nil {
		return s.result(syncFailed, "%v", err)
	}
	if ahead == "0" {
		return s.result(syncDone, "up to date (%s, %s)", s.strategy, s.branch)
	}
	if !trunkBased {
		return s.result(syncRefused, "refused: %s local commit(s) on %s; with %s work goes into %s through a PR. Move them to a branch (git switch -c issue-<N>-<slug>)", ahead, s.branch, s.strategy, s.branch)
	}
	// Someone pushing in between is pulled in and the push retried.
	var pulled *syncResult
	err = pushWithPullRetry(s.repo, func(string) error {
		t, err := fetchUpstreamRef(s.repo, remote, branch)
		if err != nil {
			return err
		}
		if r, ok := s.pull(t); !ok {
			pulled = &r
			return errors.New(r.msg)
		}
		return nil
	})
	if pulled != nil {
		return *pulled
	}
	if err != nil {
		return s.result(syncFailed, "%v", err)
	}
	return s.result(syncDone, "pushed %s commit(s) to %s (%s)", ahead, strings.TrimPrefix(target, "refs/remotes/"), s.strategy)
}

// publish handles a branch with no upstream: trunk-based pushes it and sets
// the upstream; a PR strategy never pushes the trunk.
func (s *repoIntegration) publish(trunkBased bool) syncResult {
	switch {
	case !hasRemote(s.repo, originRemote):
		return s.result(syncLocal, "skipped: no remote")
	case strings.HasPrefix(s.branch, localBranchPrefix):
		return s.result(syncLocal, "skipped: %s is a throwaway rehearsal branch and is never pushed", s.branch)
	case !trunkBased:
		return s.result(syncSkipped, "skipped: %s has no upstream", s.branch)
	}
	if err := runGit(s.repo, "push", gitFlagQuiet, "-u", originRemote, s.branch); err != nil {
		return s.result(syncFailed, "git push -u origin %s failed: %v", s.branch, err)
	}
	return s.result(syncDone, "pushed %s to origin/%s, upstream set (%s)", s.branch, s.branch, s.strategy)
}

// pull brings target into the branch: a merge under feature-branching, else a
// rebase that resolves conflicts where both sides only added lines.
func (s *repoIntegration) pull(target string) (syncResult, bool) {
	if s.strategy == pluginsettings.FeatureBranching {
		return s.bringIn("merge", target, false)
	}
	return s.bringIn("rebase", target, true)
}

// integrateScaled rebases the work branch on the trunk. A rebase that rewrote
// pushed commits is pushed with a lease, only to a branch whose remote commits
// are all the user's own.
func (s *repoIntegration) integrateScaled() syncResult {
	remote := refsOriginPrefix + s.branch
	trunk := refsOriginPrefix + s.main
	pushed := hasRef(s.repo, remote)
	// First the commits pushed to the branch from elsewhere.
	if pushed && !isAncestor(s.repo, remote, "HEAD") {
		if r, ok := s.bringIn("rebase", remote, false); !ok {
			return r
		}
	}
	if r, ok := s.bringIn("rebase", trunk, false); !ok {
		return r
	}
	done := fmt.Sprintf("pushed %s, rebased on origin/%s (%s)", s.branch, s.main, s.strategy)
	if !pushed || isAncestor(s.repo, remote, "HEAD") {
		if pushed && revParse(s.repo, remote) == revParse(s.repo, "HEAD") {
			return s.result(syncDone, "up to date (%s, %s)", s.strategy, s.branch)
		}
		return s.push(done)
	}
	others, err := otherAuthors(s.repo, trunk+".."+remote)
	if err != nil {
		return s.result(syncFailed, "%v", err)
	}
	if len(others) > 0 {
		return s.result(syncRefused, "refused: origin/%s has commits by %s; force-pushing it would rewrite someone else's branch", s.branch, strings.Join(others, ", "))
	}
	return s.push(done, fmt.Sprintf("--force-with-lease=%s%s:%s", refsHeadsPrefix, s.branch, revParse(s.repo, remote)))
}

// integrateFeature merges the remote branch and the trunk in; it never forces.
func (s *repoIntegration) integrateFeature() syncResult {
	remote := refsOriginPrefix + s.branch
	pushed := hasRef(s.repo, remote)
	if pushed && !isAncestor(s.repo, remote, "HEAD") {
		if r, ok := s.bringIn("merge", remote, false); !ok {
			return r
		}
	}
	if r, ok := s.bringIn("merge", refsOriginPrefix+s.main, false); !ok {
		return r
	}
	if pushed && revParse(s.repo, remote) == revParse(s.repo, "HEAD") {
		return s.result(syncDone, "up to date (%s, %s)", s.strategy, s.branch)
	}
	return s.push(fmt.Sprintf("pushed %s, merged origin/%s in (%s)", s.branch, s.main, s.strategy))
}

func (s *repoIntegration) push(done string, flags ...string) syncResult {
	args := append([]string{"push", gitFlagQuiet}, flags...)
	if err := runGit(s.repo, append(args, "-u", originRemote, s.branch)...); err != nil {
		return s.result(syncFailed, "git %s failed: %v", strings.Join(args, " "), err)
	}
	return s.result(syncDone, "%s", done)
}

func (s *repoIntegration) result(state syncState, format string, args ...any) syncResult {
	return syncResult{state: state, msg: fmt.Sprintf(format, args...)}
}

// bringIn rebases onto (op "rebase") or merges (op "merge") target. A conflict
// aborts, leaving the repo as it was, and names the files; resolveAdded first
// tries the one conflict that is resolved (see resolveAdditions). The result
// matters only when ok is false.
func (s *repoIntegration) bringIn(op, target string, resolveAdded bool) (_ syncResult, ok bool) {
	args := []string{op}
	if op == "merge" {
		args = append(args, "--no-edit")
	}
	if s.autostash {
		args = append(args, gitFlagAutostash)
	}
	short := strings.TrimPrefix(target, "refs/remotes/")
	stashBefore, err := stashTip(s.repo)
	if err != nil {
		return s.result(syncFailed, "%v", err), false
	}
	resolvedBefore := len(s.resolved)
	runErr := runGit(s.repo, append(args, target)...)
	for runErr != nil && resolveAdded && inProgress(s.repo, op) {
		files, ok := resolveAdditions(s.repo)
		if !ok {
			break
		}
		for _, f := range files {
			if !slices.Contains(s.resolved, f) {
				s.resolved = append(s.resolved, f)
			}
		}
		// Each replayed commit may stop on its own conflict.
		cont := exec.Command("git", "-C", s.repo, "rebase", "--continue")
		cont.Env = append(os.Environ(), "GIT_EDITOR=true")
		cont.Stdout, cont.Stderr = os.Stdout, os.Stderr
		runErr = cont.Run()
	}
	if runErr != nil {
		if !inProgress(s.repo, op) {
			return s.result(syncFailed, "git %s %s failed: %v", op, short, runErr), false
		}
		s.resolved = s.resolved[:resolvedBefore]
		in := ""
		if files := unmergedFiles(s.repo); len(files) > 0 {
			in = " in " + strings.Join(files, ", ")
		}
		if err := runGit(s.repo, op, "--abort"); err != nil {
			return s.result(syncFailed, "conflict bringing %s into %s (%s)%s, and git %s --abort failed: %v", short, s.branch, op, in, op, err), false
		}
		return s.result(syncConflict, "conflict bringing %s into %s (%s)%s; aborted, nothing changed. Resolve it yourself", short, s.branch, op, in), false
	}
	if s.autostash {
		// A conflicting autostash pop exits 0 and keeps the stash entry.
		after, err := stashTip(s.repo)
		if err != nil {
			return s.result(syncFailed, "%v", err), false
		}
		if after != "" && after != stashBefore {
			r := s.result(syncFailed, "%v", &autostashConflictError{repo: s.repo, stashSHA: after})
			r.stashKept = true
			return r, false
		}
	}
	return syncResult{}, true
}

// inProgress reports whether op stopped half-way in repo.
func inProgress(repo, op string) bool {
	if op == "merge" {
		return hasRef(repo, "MERGE_HEAD")
	}
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		if p, err := gitPath(repo, d); err == nil {
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
	}
	return false
}

// conflictMarkerSize is wide enough that no text line is taken for a marker.
const conflictMarkerSize = 31

// resolveAdditions resolves a stopped rebase whose every conflicted hunk is
// both sides only adding lines at the same place: it keeps both, the remote's
// lines first, and stages the files. Any other conflict (a changed or deleted
// line, a binary file, a file added, deleted or renamed on one side, a mode
// change) returns false and changes nothing.
func resolveAdditions(repo string) (files []string, ok bool) {
	stages, order, err := unmergedStages(repo)
	if err != nil || len(order) == 0 {
		return nil, false
	}
	tmp, err := os.MkdirTemp("", "optivem-merge-")
	if err != nil {
		return nil, false
	}
	defer os.RemoveAll(tmp)
	merged := make(map[string][]byte, len(order))
	for _, f := range order {
		m, ok := mergeAdditions(repo, tmp, stages[f])
		if !ok {
			return nil, false
		}
		merged[f] = m
	}
	for _, f := range order {
		if err := os.WriteFile(filepath.Join(repo, f), merged[f], 0o644); err != nil {
			return nil, false
		}
		if err := runGit(repo, "add", "--", ":(literal)"+f); err != nil {
			return nil, false
		}
	}
	return order, true
}

// unmergedStage is one index entry of a conflicted file. During a rebase stage
// 1 is the base, 2 the remote's side and 3 the local commit's.
type unmergedStage struct{ mode, blob, stage string }

func unmergedStages(repo string) (map[string][]unmergedStage, []string, error) {
	out, err := captureGit(repo, "ls-files", "-u", "-z")
	if err != nil {
		return nil, nil, err
	}
	stages := map[string][]unmergedStage{}
	var order []string
	for entry := range strings.SplitSeq(out, "\x00") {
		meta, file, ok := strings.Cut(entry, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			continue
		}
		if stages[file] == nil {
			order = append(order, file)
		}
		stages[file] = append(stages[file], unmergedStage{mode: f[0], blob: f[1], stage: f[2]})
	}
	return stages, order, nil
}

func unmergedFiles(repo string) []string {
	_, order, _ := unmergedStages(repo)
	return order
}

var changedBaseRe = regexp.MustCompile(fmt.Sprintf(`(?m)^\|{%d}[^\n]*\n(={%d})?`, conflictMarkerSize, conflictMarkerSize))

// mergeAdditions merges one file's three stages, or returns false when a
// conflicted hunk is more than two additions.
func mergeAdditions(repo, tmp string, st []unmergedStage) ([]byte, bool) {
	if len(st) != 3 || st[0].stage != "1" || st[1].stage != "2" || st[2].stage != "3" ||
		st[0].mode != st[1].mode || st[1].mode != st[2].mode || !strings.HasPrefix(st[0].mode, "100") {
		return nil, false
	}
	paths := make([]string, 3)
	for i, s := range st {
		blob, err := captureGit(repo, "cat-file", "blob", s.blob)
		if err != nil || strings.Contains(blob, "\x00") {
			return nil, false
		}
		paths[i] = filepath.Join(tmp, "stage"+s.stage)
		if err := os.WriteFile(paths[i], []byte(blob), 0o600); err != nil {
			return nil, false
		}
	}
	diff3, conflicts, ok := mergeFile(repo, paths, "--diff3", fmt.Sprintf("--marker-size=%d", conflictMarkerSize))
	if !ok || conflicts == 0 {
		return nil, false
	}
	// The part after the ||| marker is the base's: a line there means a side
	// changed or removed it.
	for _, m := range changedBaseRe.FindAllSubmatch(bytes.ReplaceAll(diff3, []byte("\r\n"), []byte("\n")), -1) {
		if len(m[1]) == 0 {
			return nil, false
		}
	}
	union, _, ok := mergeFile(repo, paths, "--union")
	return union, ok
}

// mergeFile runs git merge-file on the base, remote and local files. A
// positive exit status below 128 is the number of conflicts.
func mergeFile(repo string, paths []string, flags ...string) (out []byte, conflicts int, ok bool) {
	args := append([]string{"-C", repo, "merge-file", "-p"}, flags...)
	out, err := exec.Command("git", append(args, paths[1], paths[0], paths[2])...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code := ee.ExitCode()
		return out, code, code > 0 && code < 128
	}
	return out, 0, err == nil
}

// staleAutostash reports a rebase state left holding only an autostash whose
// changes are already in HEAD (two pulls that collided). It is never cleaned
// up here: the error says how.
func staleAutostash(repo string) error {
	dir, err := gitPath(repo, "rebase-merge")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read the rebase state of %s: %w", repo, err)
	}
	if len(entries) != 1 || entries[0].Name() != "autostash" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "autostash"))
	if err != nil {
		return fmt.Errorf("read the autostash of %s: %w", repo, err)
	}
	stash := strings.TrimSpace(string(data))
	names, err := captureGit(repo, "diff", gitFlagNameOnly, "-z", stash+"^1", stash)
	if err != nil {
		return fmt.Errorf("list the files of the autostash %s in %s: %w", stash, repo, err)
	}
	if files := splitNul(names); len(files) > 0 {
		args := []string{"--literal-pathspecs", "diff", gitFlagQuiet, stash, "HEAD", "--"}
		if _, err := captureGit(repo, append(args, files...)...); err != nil {
			return nil
		}
	}
	return fmt.Errorf("stale rebase state: %s holds only an autostash whose changes are already in HEAD. Fix: git -C %q rebase --quit && git -C %q stash drop", dir, repo, repo)
}

func splitNul(s string) []string {
	return slices.DeleteFunc(strings.Split(s, "\x00"), func(p string) bool { return p == "" })
}

// gitPath is the absolute path of name inside repo's git dir.
func gitPath(repo, name string) (string, error) {
	out, err := captureGit(repo, gitSubRevParse, "--path-format=absolute", "--git-path", name)
	if err != nil {
		return "", fmt.Errorf("git rev-parse --git-path %s in %s: %w", name, repo, err)
	}
	return strings.TrimSpace(out), nil
}

// originDefaultBranch is origin's default branch: what origin/HEAD names, else
// main or master, whichever exists.
func originDefaultBranch(repo string) string {
	if out, err := captureGit(repo, "symbolic-ref", "-q", "--short", refsOriginPrefix+"HEAD"); err == nil {
		return strings.TrimPrefix(strings.TrimSpace(out), originRemote+"/")
	}
	for _, b := range []string{"main", "master"} {
		if hasRef(repo, refsOriginPrefix+b) {
			return b
		}
	}
	return "main"
}

func hasRemote(repo, name string) bool {
	_, err := captureGit(repo, "remote", "get-url", name)
	return err == nil
}

func revParse(repo, ref string) string {
	out, err := captureGit(repo, gitSubRevParse, "-q", "--verify", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func hasRef(repo, ref string) bool { return revParse(repo, ref) != "" }

func isAncestor(repo, ancestor, ref string) bool {
	_, err := captureGit(repo, "merge-base", "--is-ancestor", ancestor, ref)
	return err == nil
}

func commitsAhead(repo, base string) (string, error) {
	out, err := captureGit(repo, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return "", fmt.Errorf("count the commits ahead of %s in %s: %w", base, repo, err)
	}
	return strings.TrimSpace(out), nil
}

// otherAuthors lists the author e-mails in revs that are not the user's own.
func otherAuthors(repo, revs string) ([]string, error) {
	ident, err := captureGit(repo, "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return nil, fmt.Errorf("read the git identity of %s: %w", repo, err)
	}
	mine := ""
	if _, rest, ok := strings.Cut(ident, "<"); ok {
		mine, _, _ = strings.Cut(rest, ">")
	}
	out, err := captureGit(repo, "log", "--format=%ae", revs)
	if err != nil {
		return nil, fmt.Errorf("git log %s in %s: %w", revs, repo, err)
	}
	var others []string
	for _, e := range strings.Fields(out) {
		if e != mine && !slices.Contains(others, e) {
			others = append(others, e)
		}
	}
	slices.Sort(others)
	return others, nil
}
