// cross_repo_commands.go wires the cross-repo verbs that live at the root
// of `gh optivem` — commit, sync, actions status, rate-limit, and the
// hidden TBD-discipline reports (lint-history, stale-branches).
//
// The verbs share the same scope resolution (workspace.Resolve in
// internal/devworkflow/workspace): by default only the CWD's git repo is
// iterated; with --workspace every folder of the reachable *.code-workspace
// file is. The resolved scope is announced on every invocation via the
// "Mode: …" banner so the operator always sees what's about to happen.
//
// The --workspace flag is registered at root (main.go); its value lands in
// workspaceFlagValue below and is passed to workspace.Resolve as the
// highest-priority cascade input.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
	"github.com/optivem/gh-optivem/internal/kernel/cmdctx"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
)

// workspaceFlagValue holds the --workspace persistent flag value. Bound
// at root in main.go (newRootCmd); read by every cross-repo verb and
// passed to workspace.Resolve as the highest-priority cascade input.
var workspaceFlagValue string

// Shared git argument tokens, deduplicated across the cross-repo verbs.
const (
	gitFlagQuiet     = "--quiet"
	gitFlagCached    = "--cached"
	gitFlagNameOnly  = "--name-only"
	refsHeadsPrefix  = "refs/heads/"
	pathsFlag        = "`--paths`"
	gitFlagAbbrevRef = "--abbrev-ref"
	gitSubRevParse   = "rev-parse"
)

const workspaceSeparator = "============================================"

// scopeBannerLine returns the one-line "Mode: …" announcement printed at
// the top of every cross-repo verb's banner block. The line names what
// scope resolved so the operator can confirm at a glance whether the
// invocation will touch the whole workspace, the project's own repos,
// or just the cwd repo.
//
// Wording is fixed by the plan's decisions log (2026-05-15): workspace
// mode names the count + source file; project mode names the count and
// names gh-optivem.yaml as the source; single-repo mode names just the
// repo basename, no "no workspace file found" trailer.
func scopeBannerLine(scope workspace.Scope) string {
	switch scope.Mode {
	case workspace.ModeWorkspace:
		return fmt.Sprintf("Mode: workspace (%d repos from %s)", len(scope.Folders), filepath.Base(scope.SourceFile))
	case workspace.ModeProject:
		return fmt.Sprintf("Mode: project (%d repos from %s)", len(scope.Folders), filepath.Base(scope.SourceFile))
	case workspace.ModeSingleRepo:
		return fmt.Sprintf("Mode: single repo (%s)", filepath.Base(scope.Root))
	case workspace.ModePaths:
		return fmt.Sprintf("Mode: clones by path (%d, no workspace)", len(scope.Folders))
	}
	return "Mode: unknown"
}

// ── commit ──────────────────────────────────────────────────────────────

// commitOptions captures the per-invocation flags for `commit`.
//
// Approval is the resolved global auto-approve policy (--auto + --confirm).
// The per-command Yes flag still wins ahead of it inside confirmCommit so
// scripts that pass `commit --yes "msg"` keep their existing semantics
// regardless of the global policy. When Yes is false the prompt routes
// through approval.Confirm with CategoryHuman as a placeholder — proper tier
// assignment for the non-implement workspace-commit flow is deferred to a
// follow-up plan (see 20260528-0930-approval-tier-ladder.md §D5).
type commitOptions struct {
	Repos            []string // --repo values (repeatable)
	Paths            []string // --paths values; each may hold several whitespace-separated paths (see splitPaths)
	PathsFrom        string   // --paths-from: a file (or - for stdin) with one path per line
	listedPaths      []string // the paths read from PathsFrom
	Yes              bool
	All              bool
	IncludeUntracked bool
	NoPush           bool // --no-push: commit locally only, no pull or push
	FilesOnly        bool // --files-only: refuse a --paths entry that is a directory
	AllowDetached    bool // --allow-detached: commit on a detached HEAD, locally only
	Trailers         []string
	Approval         approval.Resolved
}

func newCommitCmd() *cobra.Command {
	opts := commitOptions{}
	cmd := &cobra.Command{
		Use:   `commit [--repo <name|path>]... [--paths "<paths>" | --paths-from <file|->] [--yes] [--all] [--include-untracked] [--no-push] [--files-only] [--allow-detached] ["<message>"]`,
		Short: "Commit, pull, and push every dirty repo in scope",
		Long: `Iterate every repo in scope (the current repo by default; every workspace
folder with --workspace — see "Mode: …" banner). For each dirty repo,
stage changes, prompt for confirmation (y/N), and commit with the supplied
message. Then pull and push exactly as ` + "`gh optivem sync`" + ` does: the clone's
branchingStrategy setting decides how, a conflict where both sides only added
lines keeps both, any other conflict is aborted and the commit stays local. When
a pull or push fails, the remote ref is checked: a commit already on it counts
as pushed. A clone with no origin or a rehearsal/* branch is committed locally
only. On a detached HEAD, and during a stopped rebase, nothing is committed
(exit 7): the commit would be on no branch. ` + "`--allow-detached`" + ` commits on a detached
HEAD anyway, locally only, for a caller that pushes HEAD itself (the ATDD process
in its per-story worktrees); a stopped rebase is still refused. With scaled-trunk-based or feature-branching, a commit on
the default branch is refused, naming the work branch to create.

Staging, commit, pull and push run under the clone's lock, shared with
` + "`gh optivem sync`" + `. A leftover .git/index.lock fails the repo with the fix in the
message; it is never removed.

` + "`--repo`" + ` takes the name of a workspace repo, or the path of any git clone (its top
folder; ./name for one in this folder): a clone that no workspace file names
works too, from any folder. A value that is neither fails before any repo is touched.

A commit message is required when any iterated repo has dirty changes.
` + "`--trailer`" + ` lines join the message's trailer block (no blank line inside
it). The tool adds no Co-Authored-By trailer of its own: attribution is the
caller's job (put it in the message or pass it with ` + "`--trailer`" + `).

` + pathsFlag + ` stages adds, edits and deletions under the named paths
(` + "`git add -A -- <paths>`" + `); a path whose rename or delete is already
staged (` + "`git mv`" + `, ` + "`git rm`" + `) is accepted and committed as staged.
A path under which nothing changed is named and nothing is committed (exit 7),
on a clean tree too.

With ` + pathsFlag + `, changes outside the paths (e.g. another session's work in
the same clone) stay uncommitted and do not block the push: the upstream is
fetched and, when it has nothing new, the commit is pushed with no pull;
otherwise the rebase or merge runs with ` + "`--autostash`" + `. Changes already staged
outside the paths stay out of the commit; an autostash brings them back unstaged. If
re-applying the autostash conflicts, git keeps the stash; the stash ref is
reported and the repo counts as committed but NOT pushed.

` + "`--paths-from <file>`" + ` (or ` + "`-`" + ` for stdin) reads one path per line, so a name with a
space works and no list is too long for the command line. A mode change staged
with ` + "`git update-index --chmod`" + ` is committed when only the listed paths are staged.

` + "`--no-push`" + ` commits locally only: no pull and no push, so the commit can be
reviewed before it is pushed (a clean repo is not synced either).
` + "`--files-only`" + ` refuses a ` + pathsFlag + ` entry that is a directory (it would sweep in
another session's edits); list the files instead.

A Claude-made commit with a generic message ("Sync changes", "Update", "WIP")
that touches product code is refused. The clone's productCodePaths setting names
that code (default: src/**, system/**, system-test/**).

` + "`--yes`" + ` skips the per-repo confirmation; required when stdin is not a TTY.

Under ` + "`--yes`" + ` the stray-file foot-gun is opt-in on two orthogonal axes,
so nothing is ever staged silently under automation:
  • a blanket ` + "`git add -A`" + ` requires ` + "`--all`" + ` — otherwise pass ` + pathsFlag + ` to
    stage only the files you touched (the surgical, drift-proof form);
  • staging untracked files additionally requires ` + "`--include-untracked`" + `.
Interactively neither flag is needed: you confirm against the printed file list.

Exit codes: 0 ok, 1 a repo failed, 6 a conflict (aborted, the commit stays
local), 7 refused. With several repos: 6 if any conflicted, else 7, else 1.`,
		Example: `  gh optivem commit "Update settings"
  gh optivem commit --repo myrepo "Fix bug"
  gh optivem commit --repo myrepo --paths "system/monolith/java" "fix(monolith-java)"
  gh optivem commit --repo ../some/clone "Fix bug"
  gh optivem commit --yes --all "Sync .claude settings"`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			msg := ""
			if len(args) > 0 {
				msg = args[0]
			}
			exitOnError(opts.loadPathsFrom(os.Stdin))
			exitOnError(commitPathsRepoError(opts))
			exitOnError(validateTrailers(opts.Trailers))
			opts.Approval = cmdctx.Approval(cmd)
			exitOnError(runCommit(msg, opts))
		},
	}
	cmd.Flags().StringArrayVar(&opts.Repos, "repo", nil, "Only operate on the named repo; repeatable (--repo a --repo b operates on exactly those repos, in workspace order); each is a workspace repo name, or the path of any git clone, in the workspace or not (./name for one in this folder); an unknown value is an error and fails before any repo is touched (implies --workspace)")
	cmd.Flags().StringArrayVar(&opts.Paths, "paths", nil, `Stage only these paths (requires exactly one --repo). Separate paths with spaces or commas, or repeat the flag: --paths "a b", --paths a,b and --paths a --paths b are equivalent. Only \, (backslash comma, a comma inside a file name) is special; a name containing a space needs --paths-from`)
	cmd.Flags().StringVar(&opts.PathsFrom, "paths-from", "", "Read the paths to stage from this file, or - for stdin: one path per line, taken as it is (spaces and commas included); adds to --paths and, like it, requires exactly one --repo")
	cmd.Flags().BoolVar(&opts.Yes, "yes", false, "Skip per-repo confirmation (required without a TTY). Per-command primitive — kept separate from the global --auto policy: the prompt is registered at the `human` tier, which no reachable --confirm floor auto-yeses, so `commit --yes \"msg\"` is the only way for a script to skip it.")
	cmd.Flags().BoolVar(&opts.All, "all", false,
		"With --yes, stage all tracked changes (git add -A scope). Required when neither --paths nor a single --repo is given — a blanket stage is opt-in for scripted callers, the same foot-gun guard as --include-untracked. No effect interactively or with --paths.")
	cmd.Flags().BoolVar(&opts.IncludeUntracked, "include-untracked", false,
		"With --yes, also stage untracked (??) files. No effect interactively.")
	cmd.Flags().BoolVar(&opts.NoPush, "no-push", false,
		"Commit locally only: no pull and no push (a clean repo is not synced either). For a review before pushing.")
	cmd.Flags().BoolVar(&opts.FilesOnly, "files-only", false,
		"Refuse a --paths entry that is a directory (it would sweep in another session's edits); list the files instead. No effect without --paths.")
	cmd.Flags().BoolVar(&opts.AllowDetached, "allow-detached", false,
		"Commit on a detached HEAD, locally only (the commit is on no branch, so the caller must push or branch it). A stopped rebase is still refused.")
	cmd.Flags().StringArrayVar(&opts.Trailers, "trailer", nil,
		`Git trailer ("Key: value") appended to the commit message's trailer block; repeatable. Attribution (e.g. Co-Authored-By) is the caller's: pass it here or put it in the message. The orchestrator uses it to mark which ATDD unit a commit completes.`)
	return cmd
}

// commitPathsRepoError is the --paths scope check: path semantics are
// repo-scoped, so --paths needs exactly one --repo.
func commitPathsRepoError(opts commitOptions) error {
	if !opts.hasPaths() {
		return nil
	}
	switch {
	case len(opts.Repos) == 0:
		return errors.New("--paths requires --repo (path semantics are repo-scoped)")
	case len(opts.Repos) > 1:
		return errors.New("--paths requires exactly one --repo, but several --repo were given (path semantics are repo-scoped)")
	}
	return nil
}

func printCommitBanner(scope workspace.Scope, msg string, opts commitOptions) {
	fmt.Println(workspaceSeparator)
	fmt.Printf("  %s\n", scopeBannerLine(scope))
	if len(opts.Repos) > 0 {
		label := "Repo"
		if len(opts.Repos) > 1 {
			label = "Repos"
		}
		fmt.Printf("  Commit %s: %s\n", label, strings.Join(opts.Repos, ", "))
		if opts.hasPaths() {
			fmt.Printf("  Paths: %s\n", opts.pathsLabel())
		}
	} else if len(scope.Folders) == 1 {
		fmt.Printf("  Commit Repo: %s\n", repoBaseName(scope.Folders[0]))
	} else {
		fmt.Println("  Commit All Repos")
	}
	if msg == "" {
		fmt.Println("  Message: <none — will fail if dirty>")
	} else {
		fmt.Printf("  Message: %s\n", msg)
	}
	fmt.Println(workspaceSeparator)
}

// commitAndSyncRepo handles one repo under its clone lock: commit first, then
// pull and push (integrateRepo), recording the terminal outcome in c. A repo
// that is refused, blocked or not integrated is recorded and the run goes on;
// any other commit error is returned.
//
// Committing before pulling keeps a conflict over a real commit, never over a
// stash. A declined commit skips the sync entirely: nothing happens.
func commitAndSyncRepo(repo, msg string, opts commitOptions, c *commitCounts) error {
	release, err := lockClone(repo)
	if err != nil {
		return err
	}
	defer release()
	workingClean, err := workingTreeClean(repo)
	if err != nil {
		return fmt.Errorf("git status in %s: %w", repo, err)
	}
	detached, err := headDetached(repo)
	if err != nil {
		return err
	}
	rebasing := detached && inProgress(repo, "rebase")
	// A clean repo with no --paths has nothing to commit, detached or not; only
	// a stopped rebase is refused there too.
	wanted := !workingClean || opts.hasPaths() || rebasing
	if !wanted && opts.NoPush {
		c.idle++
		return nil
	}

	fmt.Println()
	fmt.Printf("--- %s ---\n", relOrSelf(repo))
	fmt.Printf("  %s\n", syncModeBanner(repo))

	var blocked syncResult
	switch {
	case rebasing || wanted && detached && !opts.AllowDetached:
		blocked = detachedRefusal(repo, rebasing)
	case !workingClean:
		blocked = commitBlocked(repo, msg)
	}
	if !blocked.ok() {
		c.notCommitted++
		c.tally.add(blocked.state)
		fmt.Printf("  ⚠ Not committed — %s\n", blocked.msg)
		return nil
	}
	if opts.hasPaths() {
		if err := refuseUnchangedPaths(repo, opts.paths()); err != nil {
			return err
		}
	}
	didCommit, err := commitOneRepo(repo, msg, opts)
	if didCommit && err != nil {
		reportCommittedWithError(err, opts, c)
		return nil
	}
	if err != nil {
		return err
	}
	if opts.NoPush || (!didCommit && !workingClean) {
		recordCommitOutcome(c, opts, didCommit, syncResult{state: syncLocal})
		return nil
	}
	// The tree may still hold another session's work (a --paths commit), which
	// rides through the integration in an autostash.
	r := integrateRepo(repo, true)
	if !r.ok() {
		reportSyncFailure(repo, didCommit, r, c)
		return nil
	}
	recordCommitOutcome(c, opts, didCommit, r)
	return nil
}

// commitBlocked reports why nothing may be committed in repo: its
// branchingStrategy keeps commits off the default branch, or git's index is
// locked. An ok result means go on.
func commitBlocked(repo, msg string) syncResult {
	strategy, err := branchingStrategy(repo)
	if err != nil {
		return syncResult{state: syncFailed, msg: err.Error()}
	}
	branch := currentBranch(repo)
	if strategy != pluginsettings.TrunkBased && branch == originDefaultBranch(repo) {
		return syncResult{state: syncRefused, msg: fmt.Sprintf("refused: branchingStrategy is %s, so nothing is committed on %s; switch to a work branch first: git -C %q switch -c %s", strategy, branch, repo, workBranchName(msg))}
	}
	lock, err := gitPath(repo, "index.lock")
	if err != nil {
		return syncResult{state: syncFailed, msg: err.Error()}
	}
	// Never removed here: a live git process may hold it.
	if _, err := os.Lstat(lock); err == nil {
		return syncResult{state: syncFailed, msg: fmt.Sprintf("%s exists. If no git process is running in this clone, remove it (rm %q) and run again; otherwise wait for that process", lock, lock)}
	}
	return syncResult{}
}

// detachedRefusal is why nothing is committed on a detached HEAD: the commit
// would be on no branch, so the next checkout could lose it.
func detachedRefusal(repo string, rebasing bool) syncResult {
	if rebasing {
		return syncResult{state: syncRefused, msg: fmt.Sprintf("refused: a rebase is stopped in %s, so nothing is committed; finish it (git -C %q rebase --continue) or drop it (git -C %q rebase --abort), then run again", repo, repo, repo)}
	}
	return syncResult{state: syncRefused, msg: fmt.Sprintf("refused: HEAD is detached, so a commit would be on no branch and nothing is committed; switch to a branch first: git -C %q switch <branch> (or switch -c <new-branch> to start one here), then run again", repo)}
}

// headDetached reports whether HEAD of repo names no branch. An unborn branch is
// a branch; a git error is returned, never read as "on a branch".
func headDetached(repo string) (bool, error) {
	_, err := captureGit(repo, "symbolic-ref", "-q", "HEAD")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return true, nil
	}
	return false, fmt.Errorf("git symbolic-ref -q HEAD in %s: %w", repo, err)
}

// refuseUnchangedPaths is an error naming every --paths entry under which git
// sees no change: a typo, the wrong clone or work already committed must not
// read as success.
func refuseUnchangedPaths(repo string, paths []string) error {
	all, err := captureGit(repo, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return fmt.Errorf("git status in %s: %w", repo, err)
	}
	changed := map[string]bool{}
	for _, e := range splitNul(all) {
		if len(e) > 3 {
			changed[e[3:]] = true
		}
	}
	var unchanged []string
	for _, p := range paths {
		// A directory, a glob or another spelling of a file is git's to match.
		if changed[p] {
			continue
		}
		// Asked for explicitly: status.showUntrackedFiles=no hides new files.
		out, err := captureGit(repo, "status", "--porcelain", "--untracked-files=all", "--", p)
		if err != nil {
			return fmt.Errorf("git status %s in %s: %w", p, repo, err)
		}
		if strings.TrimSpace(out) == "" {
			unchanged = append(unchanged, fmt.Sprintf("%q", p))
		}
	}
	if len(unchanged) > 0 {
		return &codedError{code: exitRefused, err: fmt.Errorf("nothing was committed in %s: --paths %s match no changed file (mistyped, the wrong clone, ignored, or already committed)", repo, strings.Join(unchanged, ", "))}
	}
	return nil
}

var (
	issueRefRe  = regexp.MustCompile(`#(\d+)\b`)
	slugBreakRe = regexp.MustCompile(`[^a-z0-9]+`)
)

// workBranchName suggests the work branch for a commit message:
// issue-<N>-<slug>, with the ticket it names and its first words.
func workBranchName(msg string) string {
	subject := commitSubject(msg)
	m := issueRefRe.FindStringSubmatch(subject)
	text, _, _ := strings.Cut(subject, " (")
	words := strings.FieldsFunc(slugBreakRe.ReplaceAllString(strings.ToLower(text), "-"), func(r rune) bool { return r == '-' })
	if m == nil || len(words) == 0 {
		return "issue-<N>-<slug>"
	}
	return "issue-" + m[1] + "-" + strings.Join(words[:min(len(words), 5)], "-")
}

// recordCommitOutcome counts and prints the terminal outcome of one repo whose
// integration (if any) did not fail.
func recordCommitOutcome(c *commitCounts, opts commitOptions, didCommit bool, r syncResult) {
	pushed := r.state == syncDone
	switch {
	case didCommit && pushed:
		c.committed++
		c.pushed++
		fmt.Printf("  ✓ %s\n", r.line())
	case didCommit && opts.NoPush:
		c.committed++
		c.localOnly++
		fmt.Println("  ✓ Committed (not pushed — --no-push)")
	case didCommit:
		c.committed++
		c.localOnly++
		fmt.Printf("  ✓ Committed, not pushed — %s\n", r.line())
	case pushed:
		c.cleanSynced++
		fmt.Printf("  ✓ %s (clean)\n", r.line())
	case r.msg != "":
		c.idle++
		fmt.Printf("  ✓ Clean, %s\n", r.line())
	default:
		// Dirty + declined. "✗ Skipped" already printed by commitOneRepo.
		c.declined++
	}
}

// pushHoldFile is the file the optivem plugin's `sync.sh --hold "<who>"`
// writes in a clone's common git dir while an implement run holds it: its
// first line names the holder. While it exists nothing may pull or push the
// clone, so the run's unreviewed local commits are neither pushed nor rebased.
const pushHoldFile = "optivem-push-hold"

// pushHold reports whether repo's common git dir holds pushHoldFile, with the
// holder (the file's first line) and the file's path. Only an absent file
// means "not held": a common git dir that cannot be found or a hold file that
// cannot be read is an error, so the caller neither pulls nor pushes.
func pushHold(repo string) (holder, path string, held bool, err error) {
	out, err := exec.Command("git", "-C", repo, gitSubRevParse, "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", "", false, fmt.Errorf("find the git dir of %s to check its push hold: %w", repo, err)
	}
	path = filepath.Join(strings.TrimSpace(string(out)), pushHoldFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", path, false, nil
	}
	if err != nil {
		return "", path, false, fmt.Errorf("read the push hold %s: %w", path, err)
	}
	holder, _, _ = strings.Cut(string(data), "\n")
	holder = strings.TrimSpace(holder)
	if holder == "" {
		holder = "another run"
	}
	return holder, path, true, nil
}

// pushHoldLine is the shared wording for a clone whose pushes are held.
func pushHoldLine(holder, path string) string {
	return fmt.Sprintf("not pulled or pushed: pull held by %s (%s; that run integrates with sync.sh --release)", holder, path)
}

// reportCommittedWithError records and prints a repo whose commit landed before
// something failed. It is not pushed, and the exit code is 1.
func reportCommittedWithError(err error, opts commitOptions, c *commitCounts) {
	c.committed++
	c.tally.add(syncFailed)
	fmt.Printf("  ⚠ Committed, but %v\n", err)
	if opts.NoPush {
		c.localOnly++
		fmt.Println("     The commit exists: don't commit again.")
		return
	}
	c.committedNotPushed++
	fmt.Println("     The commit exists, not pushed: don't commit again. Once that is fixed, finish with `gh optivem sync`.")
}

// reportSyncFailure records and prints a repo whose integration failed.
func reportSyncFailure(repo string, didCommit bool, r syncResult, c *commitCounts) {
	// Check the remote ref rather than assuming a failed step means nothing
	// shipped: the commit may already be on the remote (e.g. pushed by an
	// earlier run) even though this pull or push failed.
	on, known := headOnRemote(repo)
	if didCommit && known && on {
		if r.stashKept {
			c.tally.add(r.state)
		}
		c.committed++
		c.pushed++
		fmt.Printf("  ⚠ %s\n", r.line())
		fmt.Println("  ✓ The commit is already on the remote branch — nothing left to push")
		return
	}
	c.tally.add(r.state)
	if didCommit {
		c.committed++
		c.committedNotPushed++
		fmt.Printf("  ⚠ Committed but NOT pushed — %s\n", r.line())
		fmt.Println("     The commit is kept locally. Once that is fixed, finish with `gh optivem sync`.")
		return
	}
	c.syncFailed++
	fmt.Printf("  ⚠ Not synced (nothing committed locally) — %s\n", r.line())
	if hint := remoteHasHeadHint(known, on); hint != "" {
		fmt.Println(hint)
	}
}

// remoteHasHeadHint is the shared wording for a failed sync whose HEAD is
// already on the remote branch; "" when it is not, or cannot be told.
func remoteHasHeadHint(known, on bool) string {
	if known && on {
		return "     Local commits are already on the remote branch — nothing is waiting to be pushed."
	}
	return ""
}

// repoWorkspaceFlag is the effective --workspace value for commit and sync:
// --repo names a repo of the workspace, so it implies the widened lookup.
func repoWorkspaceFlag(repos []string) string {
	if workspaceFlagValue == "" && len(repos) > 0 {
		return workspace.FlagAll
	}
	return workspaceFlagValue
}

func runCommit(msg string, opts commitOptions) error {
	scope, folders, err := commitScope(opts.Repos)
	if err != nil {
		return err
	}

	printCommitBanner(scope, msg, opts)
	return commitFolders(folders, msg, opts)
}

// commitScope resolves the scope and the folders to commit. A --repo path needs
// no workspace, so when none resolves the clones are taken by path alone:
// always when there is no workspace file, and for any other workspace error
// (reported) only when every value is a path, as a bare name could be meant for
// the workspace that failed. An explicit --workspace must resolve.
func commitScope(repos []string) (workspace.Scope, []string, error) {
	scope, err := workspace.Resolve(repoWorkspaceFlag(repos))
	if err == nil {
		folders, err := selectRepos(scope.Folders, repos, cloneByPath)
		return scope, folders, err
	}
	noFile := errors.Is(err, workspace.ErrNoWorkspaceFile)
	if len(repos) == 0 || workspaceFlagValue != "" || (!noFile && slices.ContainsFunc(repos, isBareName)) {
		return scope, nil, err
	}
	folders, selErr := selectRepos(nil, repos, cloneByPath)
	if selErr != nil {
		return scope, nil, fmt.Errorf("%w (%v)", selErr, err)
	}
	if !noFile {
		fmt.Printf("  ⚠ Workspace not used, --repo taken by path — %v\n", err)
	}
	return workspace.Scope{Mode: workspace.ModePaths, Folders: folders}, folders, nil
}

// isBareName reports whether a --repo value could be a repo name: it has no
// path separator and is not . or ..
func isBareName(repo string) bool {
	return !strings.ContainsAny(repo, `/\`) && repo != "." && repo != ".."
}

// cloneByPath is cloneAt for a --repo value. A bare name is never taken as a
// folder here: it was meant for a workspace repo, and a same-named clone under
// the current directory may be another one.
func cloneByPath(repo string) (string, error) {
	if isBareName(repo) {
		return "", fmt.Errorf("a bare name is only looked up in the workspace; for a clone in this folder write ./%s", repo)
	}
	return cloneAt(repo)
}

// cloneAt returns the absolute path of dir when it is the top folder of a git
// clone or linked worktree; the error says what it is instead.
func cloneAt(dir string) (string, error) {
	st, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", errors.New("no such directory")
	case err != nil:
		return "", err
	case !st.IsDir():
		return "", errors.New("not a directory")
	}
	out, err := captureGit(dir, gitSubRevParse, "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("not a usable git clone: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("git could not read it: %w", err)
	}
	inside, prefix, _ := strings.Cut(out, "\n")
	if strings.TrimSpace(inside) != "true" {
		return "", errors.New("not the working tree of a git clone")
	}
	if strings.TrimSpace(prefix) != "" {
		return "", errors.New("a folder inside a git clone, not its top folder")
	}
	return canonicalDir(dir)
}

// commitFolders commits each repo and exits per the tally of all of them: a
// repo that fails neither stops the others nor hides an earlier conflict.
func commitFolders(folders []string, msg string, opts commitOptions) error {
	var c commitCounts
	var failed []error
	for _, repo := range folders {
		err := commitAndSyncRepo(repo, msg, opts, &c)
		if err == nil {
			continue
		}
		failed = append(failed, err)
		c.notCommitted++
		state := syncFailed
		switch exitCodeOf(err) {
		case exitConflict:
			state = syncConflict
		case exitRefused:
			state = syncRefused
		}
		c.tally.add(state)
		if len(folders) > 1 {
			fmt.Printf("  ⚠ %s: not committed — %v\n", relOrSelf(repo), err)
		}
	}

	fmt.Println()
	fmt.Println(workspaceSeparator)
	fmt.Println(commitSummaryLine(c))
	fmt.Println(workspaceSeparator)
	// Fail loud on any stranded/failed repo so scripted callers see a
	// non-zero exit — the per-repo warnings above name each one.
	err := c.tally.err()
	if len(failed) > 0 {
		return &codedError{code: exitCodeOf(err), err: errors.Join(failed...)}
	}
	return err
}

// selectCommitRepos narrows folders to the repos named by --repo (none keeps
// all). Each value is a workspace repo name, or the path (absolute or
// relative) of a workspace clone. The result keeps workspace order and has no
// duplicates. A value matching neither is an error naming the value and the
// workspace repos, raised before anything is returned so no repo is touched,
// and a typo never ends as a silent "0 committed".
func selectCommitRepos(folders, repos []string) ([]string, error) {
	return selectRepos(folders, repos, nil)
}

// selectRepos is selectCommitRepos with a lookup for the values that match no
// workspace repo (nil: they are an error). What it finds comes after the
// workspace repos, in --repo order.
func selectRepos(folders, repos []string, outside func(string) (string, error)) ([]string, error) {
	if len(repos) == 0 {
		return folders, nil
	}
	picked := make(map[string]bool)
	var others []string
	for _, repo := range repos {
		if pickCommitRepo(folders, repo, picked) {
			continue
		}
		if outside == nil {
			return nil, fmt.Errorf("--repo %q matches no repo of the workspace (neither a repo name nor the path of a workspace clone); the workspace repos are: %s", repo, strings.Join(workspaceRepoNames(folders), ", "))
		}
		dir, err := outside(repo)
		if err != nil {
			known := "there are no workspace repos to match a name"
			if len(folders) > 0 {
				known = "the workspace repos are: " + strings.Join(workspaceRepoNames(folders), ", ")
			}
			return nil, fmt.Errorf("--repo %q is neither a workspace repo nor the path of a git clone (as a path: %w); %s", repo, err, known)
		}
		if !slices.ContainsFunc(others, func(o string) bool { return sameDir(o, dir) }) {
			others = append(others, dir)
		}
	}
	var got []string
	for _, f := range folders {
		if picked[f] {
			got = append(got, f)
		}
	}
	return append(got, others...), nil
}

// pickCommitRepo marks in picked the workspace folders one --repo value names:
// every folder with that repo name or, failing that, the workspace clone at
// that path. It reports whether any folder matched.
func pickCommitRepo(folders []string, repo string, picked map[string]bool) bool {
	found := false
	for _, f := range folders {
		if repoBaseName(f) == repo {
			picked[f] = true
			found = true
		}
	}
	if found {
		return true
	}
	f, ok := workspaceCloneAt(folders, repo)
	if ok {
		picked[f] = true
	}
	return ok
}

// workspaceCloneAt returns the workspace folder that is the directory dir.
func workspaceCloneAt(folders []string, dir string) (string, bool) {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", false
	}
	want, err := canonicalDir(dir)
	if err != nil {
		return "", false
	}
	for _, f := range folders {
		if have, err := canonicalDir(f); err == nil && strings.EqualFold(have, want) {
			return f, true
		}
	}
	return "", false
}

// workspaceRepoNames returns the repo name of each workspace folder.
func workspaceRepoNames(folders []string) []string {
	names := make([]string, 0, len(folders))
	for _, f := range folders {
		names = append(names, repoBaseName(f))
	}
	return names
}

func canonicalDir(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	return filepath.Clean(abs), nil
}

// commitCounts tracks the per-repo terminal outcomes of one `gh optivem
// commit` invocation. Every iterated repo lands in exactly one terminal
// outcome — committed+pushed, committed+local-only, committed-but-not-pushed
// (stranded), declined, clean+synced, sync-failed, or idle — so the summary
// line totals match the scope size (committedNotPushed rolls up under
// committed alongside pushed + localOnly).
type commitCounts struct {
	committed          int // commits that landed (= pushed + localOnly + committedNotPushed)
	pushed             int // committed AND pushed to upstream
	localOnly          int // committed AND no upstream (not pushed)
	committedNotPushed int // committed locally but pull/rebase or push failed — STRANDED
	declined           int // dirty tree, operator answered 'n' at the prompt
	cleanSynced        int // clean tree WITH upstream — pull+push ran, no commit attempted
	idle               int // clean tree, no upstream — nothing to do
	syncFailed         int // clean tree WITH upstream — pull/push failed, nothing committed
	notCommitted       int // dirty tree, commit refused or blocked — nothing happened
	tally              syncTally
}

// commitSummaryLine renders the one-line breakdown printed at the end of
// `gh optivem commit`. Kept as a pure function so unit tests can pin the
// exact wording without spinning up a workspace scope.
func commitSummaryLine(c commitCounts) string {
	line := fmt.Sprintf("  Done. %d committed (%d pushed, %d local only), %d declined, %d clean (%d pulled+pushed, %d idle).",
		c.committed, c.pushed, c.localOnly, c.declined, c.cleanSynced+c.idle, c.cleanSynced, c.idle)
	// Only append the warning when something went wrong, so the ordinary
	// happy-path summary (and its pinned tests) stay unchanged.
	// Name only the failures that happened, so a pull failure on a clean
	// repo does not read as "0 committed but NOT pushed".
	var problems []string
	if c.committedNotPushed > 0 {
		problems = append(problems, fmt.Sprintf("%d committed but NOT pushed", c.committedNotPushed))
	}
	if c.syncFailed > 0 {
		problems = append(problems, fmt.Sprintf("%d sync failure(s)", c.syncFailed))
	}
	if c.notCommitted > 0 {
		problems = append(problems, fmt.Sprintf("%d NOT committed", c.notCommitted))
	}
	if len(problems) > 0 {
		line += "\n  ⚠ " + strings.Join(problems, ", ") + " — see the per-repo warnings above."
	}
	return line
}

// workingTreeClean reports whether `git status --short` is empty in repo —
// i.e. no modified, staged, or untracked entries.
func workingTreeClean(repo string) (bool, error) {
	status, err := captureGit(repo, "status", "--short")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(status) == "", nil
}

// commitOneRepo handles the stage/confirm/commit logic for one repo. Returns
// (true, nil) when a commit landed, (false, nil) when the repo was clean or
// the user declined, and (true, err) when something failed after it landed.
func commitOneRepo(repo, msg string, opts commitOptions) (bool, error) {
	if opts.hasPaths() {
		return commitPathsInRepo(repo, msg, opts)
	}
	return commitAllInRepo(repo, msg, opts)
}

// unstageOwn takes back what this command staged under paths: the difference
// between the index copies before and after its git add. What another process
// staged in the meantime stays staged, also in one of those files. It follows
// git's lock protocol (create index.lock exclusively, write, rename over the
// index) and fails loudly if git holds the lock.
func unstageOwn(repo, index, before, after string, paths []string) (err error) {
	lock := index + ".lock"
	f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("cannot lock %s (another git process running, or a stale lock?): %w", lock, err)
	}
	renamed := false
	defer func() {
		f.Close() // a second close on the way to the rename, harmless
		if !renamed {
			err = errors.Join(err, os.Remove(lock))
		}
	}()
	data, exists, err := indexWithoutOwn(repo, index, before, after, paths)
	if err != nil {
		return err
	}
	if !exists {
		if err := os.Remove(index); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(lock, index); err != nil {
		return err
	}
	renamed = true
	return nil
}

// indexWithoutOwn returns the content unstageOwn gives the index; exists is
// false when there was no index before and there is nothing to keep in one.
func indexWithoutOwn(repo, index, before, after string, paths []string) (data []byte, exists bool, err error) {
	pre, err := readIndex(repo, before)
	if err != nil {
		return nil, false, err
	}
	post, err := readIndex(repo, after)
	if err != nil {
		return nil, false, err
	}
	now, err := readIndex(repo, index)
	if err != nil {
		return nil, false, err
	}
	// The index this command would leave if nobody else had touched it.
	own := maps.Clone(pre)
	var back []string
	for _, i := range []string{before, after} {
		names, err := indexNames(repo, i, paths)
		if err != nil {
			return nil, false, err
		}
		for _, n := range names {
			if pre[n] == post[n] {
				continue
			}
			if e, ok := post[n]; ok {
				own[n] = e
			} else {
				delete(own, n)
			}
			if now[n] == post[n] && !slices.Contains(back, n) {
				back = append(back, n)
			}
		}
	}
	if maps.Equal(now, own) {
		// Nobody did: the copy from before also has what entries can't carry.
		data, err = os.ReadFile(before)
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return data, true, err
	}
	merged, err := copyIndex(index)
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(merged)
	if err := setEntries(repo, merged, back, pre, post); err != nil {
		return nil, false, err
	}
	data, err = os.ReadFile(merged)
	return data, true, err
}

// indexEntry is what an index holds for one path: its "<mode> <object>
// <stage>" lines (several when unmerged) and its flags.
type indexEntry struct {
	stages string
	tag    string // of git ls-files -v: skip-worktree, assume-unchanged
	intent bool   // git add -N
}

// readIndex returns the entries of the index file index by path.
func readIndex(repo, index string) (map[string]indexEntry, error) {
	out, err := captureGitIndex(repo, index, "ls-files", "--stage", "-v", "-z", "--full-name", "--", ":/")
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w", repo, err)
	}
	entries := map[string]indexEntry{}
	for _, line := range splitNul(out) {
		meta, file, ok := strings.Cut(line, "\t")
		tag, stage, ok2 := strings.Cut(meta, " ")
		if !ok || !ok2 {
			return nil, fmt.Errorf("git ls-files in %s: cannot read %q", repo, line)
		}
		e := entries[file]
		e.tag = tag
		e.stages += stage + "\n"
		entries[file] = e
	}
	// Against the working tree, only a file marked with git add -N is "added".
	out, err = captureGitIndex(repo, index, "diff-files", "--diff-filter=A", gitFlagNameOnly, "-z")
	if err != nil {
		return nil, fmt.Errorf("git diff-files in %s: %w", repo, err)
	}
	for _, file := range splitNul(out) {
		e := entries[file]
		e.intent = true
		entries[file] = e
	}
	return entries, nil
}

// indexNames lists the files under paths in the index file index.
func indexNames(repo, index string, paths []string) ([]string, error) {
	var names []string
	for chunk := range slices.Chunk(paths, pathChunk) {
		out, err := captureGitIndex(repo, index, append([]string{"ls-files", "-z", "--full-name", "--"}, chunk...)...)
		if err != nil {
			return nil, fmt.Errorf("git ls-files in %s: %w", repo, err)
		}
		names = append(names, splitNul(out)...)
	}
	return names, nil
}

// setEntries gives files in the index file index their entry of pre again, in
// place of that of post.
func setEntries(repo, index string, files []string, pre, post map[string]indexEntry) error {
	var info strings.Builder
	var intent []string
	for _, file := range files {
		// Clear every stage first; the object name only has to have the right length.
		some := pre[file].stages
		if some == "" {
			some = post[file].stages
		}
		fmt.Fprintf(&info, "0 %s\t%s\x00", strings.Repeat("0", len(strings.Fields(some)[1])), file)
		if pre[file].intent {
			intent = append(intent, file)
			continue
		}
		for stage := range strings.Lines(pre[file].stages) {
			fmt.Fprintf(&info, "%s\t%s\x00", strings.TrimSuffix(stage, "\n"), file)
		}
	}
	if err := gitIndexStdin(repo, index, info.String(), "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	if len(intent) == 0 {
		return nil
	}
	return gitIndexStdin(repo, index, strings.Join(intent, "\x00"), "--literal-pathspecs", "add", "-N", "--pathspec-from-file=-", "--pathspec-file-nul")
}

// gitIndexStdin runs a git command on the index file index with stdin.
func gitIndexStdin(repo, index, stdin string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	cmd.Stdin = strings.NewReader(stdin)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), repo, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// commitPathsInRepo is the --paths branch of commitOneRepo: stage only the
// given paths, confirm, and commit.
func commitPathsInRepo(repo, msg string, opts commitOptions) (committed bool, err error) {
	pathArgs := opts.paths()
	if opts.FilesOnly {
		if err := refuseDirPaths(repo, pathArgs); err != nil {
			return false, &codedError{code: exitRefused, err: err}
		}
	}
	// -A (pathspec-scoped) also stages deletions under the paths. A path
	// whose rename or delete is already staged (git mv / git rm) matches
	// nothing in the index or working tree, and git add rejects such a
	// pathspec even with -A ("did not match any files"), so it is left out
	// of the add: its change is staged already. A path that matches nothing
	// at all (a typo) still reaches git add and fails loudly.
	addArgs, err := pathsToAdd(repo, pathArgs)
	if err != nil {
		return false, err
	}
	// Copy the index before staging, so a commit that doesn't land can leave
	// the user's own git mv / git rm staged. A copy of the index file (not a
	// tree) also covers an unmerged index and intent-to-add / skip-worktree bits.
	indexPath, err := gitPath(repo, "index")
	if err != nil {
		return false, err
	}
	before, err := copyIndex(indexPath)
	if err != nil {
		return false, fmt.Errorf("copying the index of %s: %w", repo, err)
	}
	defer os.Remove(before)
	if len(addArgs) > 0 {
		// A failed git add leaves the index as it was.
		if err := runGitPaths(repo, addArgs, "add", "-A"); err != nil {
			return false, fmt.Errorf("git add in %s: %w", repo, err)
		}
	}
	// Another process may stage a file in this clone at any time, so what is
	// checked here is a private copy of the index, and it is what gets
	// committed (optivem/gh-optivem#600).
	private, err := copyIndex(indexPath)
	if err != nil {
		return false, fmt.Errorf("copying the index of %s, where the paths stay staged: %w", repo, err)
	}
	defer os.Remove(private)
	// Every exit after this point without a commit (a decline, an early return,
	// an error) takes this command's own staging back, and only that
	// (optivem/gh-optivem#604). Once the commit landed the staging is what it
	// holds, so it stays, also after an error (optivem/gh-optivem#683).
	defer func() {
		if committed || len(addArgs) == 0 {
			return
		}
		if rerr := unstageOwn(repo, indexPath, before, private, pathArgs); rerr != nil {
			err = errors.Join(err, fmt.Errorf("restoring the index in %s: %w", repo, rerr))
		}
	}()
	mine, foreign, modeChange, err := splitStaged(repo, private, pathArgs)
	if err != nil {
		return false, err
	}
	if len(mine) == 0 {
		return false, reportNothingStaged(repo, pathArgs, opts)
	}
	if msg == "" {
		return false, errMissingMsg()
	}
	if err := refuseGenericMessage(repo, msg, opts.Trailers, mine); err != nil {
		return false, &codedError{code: exitRefused, err: err}
	}
	// A commit limited to paths takes each file's mode from the working tree,
	// so with core.filemode=false it would drop a mode staged in the index.
	if len(foreign) > 0 && modeChange != "" {
		return false, fmt.Errorf("the mode change of %s in %s can only be committed when nothing else is staged, but %s is; unstage it (git restore --staged <file>) and run again", modeChange, repo, foreign[0])
	}
	for _, f := range mine {
		fmt.Printf("  %s\n", f)
	}
	ok, err := confirmCommit(repo, opts)
	if err != nil {
		return false, err
	}
	if !ok {
		// The deferred unstageOwn takes the staging back.
		fmt.Println("  ✗ Skipped (unstaged)")
		return false, nil
	}
	if len(foreign) > 0 {
		// Something outside the paths is staged: leave it staged.
		err = runGitPaths(repo, pathArgs, "commit", "-m", commitMessage(msg, opts.Trailers), "--only")
		if err != nil {
			err = fmt.Errorf("git commit in %s: %w", repo, err)
		}
		committed = err == nil
	} else {
		// Not --only: git refuses it during a merge, and it would drop a mode
		// staged with core.filemode=false.
		// A copy, because a hook that runs git add changes the index git commits
		// from, and unstageOwn needs to know what this command staged.
		toCommit, cerr := copyIndex(private)
		if cerr != nil {
			return false, fmt.Errorf("copying the index to commit in %s: %w", repo, cerr)
		}
		defer os.Remove(toCommit)
		committed, err = commitIndex(repo, toCommit, commitMessage(msg, opts.Trailers))
	}
	if err != nil {
		return committed, err
	}
	fmt.Println("  ✓ Committed")
	return true, nil
}

// copyIndex copies the index at path to a new file beside it and returns that
// file's absolute path. No index yet leaves no file, which git reads as empty.
func copyIndex(path string) (string, error) {
	data, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return "", readErr
	}
	f, err := os.CreateTemp(filepath.Dir(path), "index.paths-*")
	if err != nil {
		return "", err
	}
	_, werr := f.Write(data)
	err = errors.Join(werr, f.Close())
	if readErr != nil {
		err = errors.Join(err, os.Remove(f.Name()))
	}
	if err != nil {
		return "", err
	}
	return filepath.Abs(f.Name())
}

// commitIndex commits the content of the private index file. A file that a
// commit hook changed on the way is then reset in the repo's own index, which
// would otherwise still stage its content from before the hook. committed is
// true once git commit succeeded, also when that reset then fails.
func commitIndex(repo, index, msg string) (committed bool, err error) {
	tree, err := captureGitIndex(repo, index, "write-tree")
	if err != nil {
		return false, fmt.Errorf("git write-tree in %s: %w", repo, err)
	}
	cmd := exec.Command("git", "-C", repo, "commit", "-m", msg)
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return false, err
	}
	out, err := captureGit(repo, "diff-tree", "-r", "--no-renames", gitFlagNameOnly, "-z", strings.TrimSpace(tree), "HEAD")
	if err != nil {
		return true, fmt.Errorf("git diff-tree in %s failed, so a file that a commit hook changed may still be staged as it was before the hook: %w; see git -C %q diff --cached, and unstage such a file with git -C %q reset -q -- <file>", repo, err, repo, repo)
	}
	files := splitNul(out)
	if len(files) == 0 {
		return true, nil
	}
	err = waitForIndexLock(repo)
	if err == nil {
		err = runGitPaths(repo, files, "--literal-pathspecs", "reset", "-q")
	}
	if err != nil {
		quoted := make([]string, len(files))
		for i, f := range files {
			quoted[i] = strconv.Quote(f)
		}
		return true, fmt.Errorf("the files a commit hook changed are still staged as they were before the hook: %w; unstage them with git -C %q reset -q -- %s", err, repo, strings.Join(quoted, " "))
	}
	return true, nil
}

// indexLockWait is how long waitForIndexLock waits.
const indexLockWait = 5 * time.Second

// waitForIndexLock waits until no other git process holds the index of repo,
// which is usually a matter of milliseconds.
func waitForIndexLock(repo string) error {
	lock, err := gitPath(repo, "index.lock")
	if err != nil {
		return err
	}
	for deadline := time.Now().Add(indexLockWait); ; time.Sleep(50 * time.Millisecond) {
		_, err := os.Lstat(lock)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s still exists after %s (another git process running, or a stale lock?)", lock, indexLockWait)
		}
	}
}

// splitStaged splits the staged files of repo into those under paths (mine)
// and the rest (foreign), reading the index file index. modeChange names a
// file of mine whose executable bit is staged but not visible in the working
// tree (core.filemode=false), or "".
func splitStaged(repo, index string, paths []string) (mine, foreign []string, modeChange string, err error) {
	args := []string{"diff", gitFlagCached, "--no-renames", "--raw", "-z"}
	all, err := captureGitIndex(repo, index, args...)
	if err != nil {
		return nil, nil, "", fmt.Errorf("git diff --cached in %s: %w", repo, err)
	}
	listed := map[string]bool{}
	for chunk := range slices.Chunk(paths, pathChunk) {
		out, err := captureGitIndex(repo, index, append(append(args, "--"), chunk...)...)
		if err != nil {
			return nil, nil, "", fmt.Errorf("git diff --cached in %s: %w", repo, err)
		}
		for _, e := range rawEntries(out) {
			listed[e.file] = true
		}
	}
	filemode, _ := captureGit(repo, "config", "--type=bool", "--get", "core.filemode")
	for _, e := range rawEntries(all) {
		if !listed[e.file] {
			foreign = append(foreign, e.file)
			continue
		}
		mine = append(mine, e.file)
		changed := e.newMode == "100755" && e.oldMode != "100755" || e.newMode == "100644" && e.oldMode == "100755"
		if modeChange == "" && changed && strings.TrimSpace(filemode) == "false" {
			modeChange = e.file
		}
	}
	return mine, foreign, modeChange, nil
}

type rawEntry struct{ oldMode, newMode, file string }

// rawEntries parses `git diff --raw -z --no-renames`.
func rawEntries(out string) []rawEntry {
	var entries []rawEntry
	parts := strings.Split(out, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		f := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		if len(f) >= 2 {
			entries = append(entries, rawEntry{oldMode: f[0], newMode: f[1], file: parts[i+1]})
		}
	}
	return entries
}

// pathChunk is how many paths go on one command line where git reads none from
// a file.
const pathChunk = 50

// runGitPaths runs a git command that takes a pathspec, passing paths on stdin
// so the list never outgrows the command line.
func runGitPaths(repo string, paths []string, args ...string) error {
	full := append(append([]string{"-C", repo}, args...), "--pathspec-from-file=-", "--pathspec-file-nul")
	cmd := exec.Command("git", full...)
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// refuseDirPaths is the --files-only check: an error for the first path that
// is a directory in repo.
func refuseDirPaths(repo string, pathArgs []string) error {
	for _, p := range pathArgs {
		if st, serr := os.Stat(filepath.Join(repo, p)); serr == nil && st.IsDir() {
			return fmt.Errorf("--files-only: %q in %s is a directory and would sweep in other sessions' edits; list the files you changed", p, repo)
		}
	}
	return nil
}

// reportNothingStaged handles a --paths commit that staged nothing. Fine when
// the paths are unchanged, but a path that still shows changes (e.g. a
// submodule with a dirty worktree, which git add cannot stage) must not read
// as success.
func reportNothingStaged(repo string, pathArgs []string, opts commitOptions) error {
	var dirty string
	for chunk := range slices.Chunk(pathArgs, pathChunk) {
		out, err := captureGit(repo, append([]string{"status", "--porcelain", "--"}, chunk...)...)
		if err != nil {
			return fmt.Errorf("git status in %s: %w", repo, err)
		}
		dirty += out
	}
	if strings.TrimSpace(dirty) != "" {
		return fmt.Errorf("nothing was committed in %s: --paths %s have changes that git add could not stage:\n%s", repo, opts.pathsLabel(), strings.TrimRight(dirty, "\r\n"))
	}
	return fmt.Errorf("nothing was committed in %s: --paths %s have no changes to commit (unchanged, or already committed)", repo, opts.pathsLabel())
}

// untrackedRefusalError builds the --yes refusal error naming the untracked
// entries.
func untrackedRefusalError(untracked []string) error {
	var b strings.Builder
	b.WriteString("--yes refuses to stage untracked files. Either clean them up,\n")
	b.WriteString("       commit them via --paths, or pass --include-untracked to opt in.\n")
	b.WriteString("       Untracked entries:\n")
	for _, line := range untracked {
		b.WriteString("         ")
		b.WriteString(line)
		b.WriteString("\n")
	}
	return errors.New(b.String())
}

// commitAllInRepo is the no---paths branch of commitOneRepo: stage everything
// (git add -A), confirm, and commit.
func commitAllInRepo(repo, msg string, opts commitOptions) (bool, error) {
	status, err := captureGit(repo, "status", "--short")
	if err != nil {
		return false, fmt.Errorf("git status in %s: %w", repo, err)
	}
	if strings.TrimSpace(status) == "" {
		return false, nil
	}
	if msg == "" {
		return false, errMissingMsg()
	}
	if err := refuseGenericMessage(repo, msg, opts.Trailers, statusFiles(status)); err != nil {
		return false, &codedError{code: exitRefused, err: err}
	}
	fmt.Print(status)
	if !strings.HasSuffix(status, "\n") {
		fmt.Println()
	}
	// A blanket `git add -A` under --yes is the stray-file foot-gun: with
	// parallel agents writing the tree, it sweeps unrelated WIP into the
	// commit. Require an explicit --all opt-in, symmetric to the
	// --include-untracked guard below. Naming exactly one --repo is already a
	// deliberate scope, so it needs no --all. Surgical callers use --paths (handled
	// in the branch above, which never reaches here). Interactive callers
	// confirm against the printed status list, so the prompt is the gate.
	if opts.Yes && !opts.All && len(opts.Repos) != 1 {
		return false, errSweepNeedsAll()
	}
	if opts.Yes && !opts.IncludeUntracked {
		if untracked := untrackedLines(status); len(untracked) > 0 {
			return false, untrackedRefusalError(untracked)
		}
	}
	ok, err := confirmCommit(repo, opts)
	if err != nil {
		return false, err
	}
	if !ok {
		fmt.Println("  ✗ Skipped")
		return false, nil
	}
	if err := runGit(repo, "add", "-A"); err != nil {
		return false, fmt.Errorf("git add -A in %s: %w", repo, err)
	}
	if err := runGitCommit(repo, msg, opts.Trailers); err != nil {
		return false, err
	}
	fmt.Println("  ✓ Committed")
	return true, nil
}

// confirmCommit returns true when the operator wants the commit to land.
// With --yes, returns true unconditionally — the per-command primitive
// preserves the documented `commit --yes "msg"` script contract regardless
// of the global --auto policy. Without --yes, the prompt routes through
// approval.Confirm(CategoryHuman) as a placeholder; under the new tier
// ladder the non-implement workspace-commit flow always prompts. Without
// a TTY and without either flag, returns an error telling the caller to
// re-run with --yes.
// confirmCommit is a variable so tests can stand in for the interactive prompt.
var confirmCommit = confirmCommitInteractive

func confirmCommitInteractive(repo string, opts commitOptions) (bool, error) {
	if opts.Yes {
		return true, nil
	}
	if !stdinIsTTY() {
		return false, errors.New("stdin is not a TTY and --yes was not set; refusing to commit unattended.\n       Re-run with --yes if this is a scripted invocation.")
	}
	// CategoryHuman by design: --auto tiers only the ATDD ladder; unattended runs are handled by --yes above.
	return approval.Confirm(opts.Approval, approval.CategoryHuman, os.Stdin, os.Stdout, fmt.Sprintf("Commit these changes to %s?", relOrSelf(repo)))
}

func errMissingMsg() error {
	return errors.New("commit message is required (no default).\n       Pass it as the last positional argument, e.g.:\n         gh optivem commit \"<message>\"\n         gh optivem commit --repo myrepo \"<message>\"")
}

// errSweepNeedsAll is returned when a --yes caller would otherwise trigger a
// blanket `git add -A`. It refuses, naming both escapes: surgical (--paths)
// and deliberate sweep (--all). This mirrors the --include-untracked guard so
// no tracked or untracked change is ever staged silently under automation.
func errSweepNeedsAll() error {
	return errors.New("--yes refuses a blanket stage without --all.\n       Stage only the files you touched (surgical, no foot-gun):\n         gh optivem commit --repo myrepo --paths \"<space-separated paths>\" \"<message>\"\n       or deliberately stage every tracked change in scope:\n         gh optivem commit --yes --all \"<message>\"")
}

func runGitCommit(repo, msg string, trailers []string) error {
	return runGit(repo, "commit", "-m", commitMessage(msg, trailers))
}

// commitMessage renders the full commit message: the supplied message, then
// the caller's --trailer lines. The tool adds no Co-Authored-By of its own: it
// cannot know who wrote the change, so attribution is the caller's. The
// trailers land in ONE trailer block: when the message already ends in a
// trailer paragraph they join it with no blank line in between, otherwise a
// single blank line starts the block.
func commitMessage(msg string, trailers []string) string {
	block := trailers
	body := strings.TrimRight(msg, " \t\r\n")
	if len(block) == 0 {
		return body
	}
	sep := "\n\n"
	if endsInTrailerBlock(body) {
		sep = "\n"
	}
	return body + sep + strings.Join(block, "\n")
}

// endsInTrailerBlock reports whether body's last paragraph is a trailer block
// (every line "Key: value", or a whitespace-indented continuation). The first
// paragraph is the subject and never counts, the same as git's own rule.
func endsInTrailerBlock(body string) bool {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	i := strings.LastIndex(body, "\n\n")
	if i < 0 {
		return false
	}
	last := strings.Trim(body[i+2:], "\n")
	if last == "" {
		return false
	}
	for _, line := range strings.Split(last, "\n") {
		if line != "" && (line[0] == ' ' || line[0] == '\t') {
			continue
		}
		if !trailerLineRE.MatchString(line) {
			return false
		}
	}
	return true
}

var (
	trailerRE     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*: \S.*$`)
	trailerLineRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*:\s*\S`)
)

// validateTrailers rejects a malformed --trailer value up front rather than
// letting it corrupt the commit message.
func validateTrailers(trailers []string) error {
	for _, t := range trailers {
		if strings.ContainsAny(t, "\r\n") || !trailerRE.MatchString(t) {
			return fmt.Errorf("invalid --trailer %q: want a single line of the form \"Key: value\"", t)
		}
	}
	return nil
}

// ── sync ────────────────────────────────────────────────────────────────

func newSyncCmd() *cobra.Command {
	var repos []string
	cmd := &cobra.Command{
		Use:   "sync [--repo <name|path>]...",
		Short: "Pull and push every repo in scope (no commit)",
		Long: `Pull and push every repo in scope (the current repo by default; every
workspace folder with --workspace). The clone's branchingStrategy setting
(.claude/optivem.json, then ~/.claude/optivem.json) decides how:

  trunk-based (default)  pull --rebase, then push. A branch without an upstream
                         is pushed with its upstream set (rehearsal/* branches
                         never are).
  scaled-trunk-based     on a work branch: rebase on the default branch and
                         push; when that rewrote pushed commits, with
                         --force-with-lease and only when they are all yours.
  feature-branching      on a work branch: merge the remote branch and the
                         default branch in, and push.

With the last two, the default branch itself is only pulled: local commits on
it are refused, they go in through a PR. The default branch is never
force-pushed.

A repo with uncommitted changes to tracked files is skipped, and so is a clone
whose pushes another run holds. In a pull --rebase, a conflict where both sides
only added lines at the same place keeps both, the remote's lines first, and
names the file; any other conflict is aborted, leaves the repo as it was and
names the files.

Each clone is locked while it is pulled and pushed. A lock whose process is
gone, or still held after OPTIVEM_LOCK_STALE seconds (default 120), is taken
over.

Exit codes: 0 ok (skipped repos included), 1 a repo failed, 6 a conflict,
7 refused. With several repos: 6 if any conflicted, else 7, else 1.`,
		Example: `  gh optivem sync
  gh optivem sync --repo shop --repo gh-optivem
  gh optivem --workspace sync`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runSync(repos))
		},
	}
	cmd.Flags().StringArrayVar(&repos, "repo", nil, "Only sync the named repo; repeatable; a workspace repo name or the path of a workspace clone; an unknown value fails before any repo is touched (implies --workspace)")
	return cmd
}

// syncRepo integrates one repo under its clone lock and prints the outcome.
func syncRepo(repo string) syncResult {
	release, err := lockClone(repo)
	if err != nil {
		r := syncResult{state: syncFailed, msg: err.Error()}
		fmt.Printf("  ⚠ Not synced — %s\n", r.line())
		return r
	}
	defer release()
	r := integrateRepo(repo, false)
	switch {
	case r.state == syncDone:
		fmt.Printf("  ✓ %s\n", r.line())
	case r.ok():
		fmt.Printf("  ⏭ %s\n", r.line())
	default:
		fmt.Printf("  ⚠ Not synced — %s\n", r.line())
		on, known := headOnRemote(repo)
		if hint := remoteHasHeadHint(known, on); hint != "" {
			fmt.Println(hint)
		}
	}
	return r
}

func runSync(repos []string) error {
	scope, err := workspace.Resolve(repoWorkspaceFlag(repos))
	if err != nil {
		return err
	}
	folders, err := selectCommitRepos(scope.Folders, repos)
	if err != nil {
		return err
	}

	fmt.Println(workspaceSeparator)
	fmt.Printf("  %s\n", scopeBannerLine(scope))
	if len(repos) > 0 {
		fmt.Printf("  Sync: %s\n", strings.Join(repos, ", "))
	} else {
		fmt.Println("  Sync All Repos")
	}
	fmt.Println(workspaceSeparator)
	return syncFolders(folders)
}

// syncFolders syncs each folder and prints the summary; the error carries the
// exit code.
func syncFolders(folders []string) error {
	synced, skipped := 0, 0
	var tally syncTally
	for _, repo := range folders {
		fmt.Println()
		fmt.Printf("--- %s ---\n", relOrSelf(repo))
		fmt.Printf("  %s\n", syncModeBanner(repo))
		r := syncRepo(repo)
		switch {
		case r.state == syncDone:
			synced++
		case r.ok():
			skipped++
		}
		tally.add(r.state)
	}

	fmt.Println()
	fmt.Println(workspaceSeparator)
	fmt.Printf("  Done. %d synced, %d skipped, %d conflict(s), %d refused, %d failed.\n", synced, skipped, tally.conflicts, tally.refused, tally.failed)
	fmt.Println(workspaceSeparator)
	return tally.err()
}

// ── actions (noun-verb) ─────────────────────────────────────────────────

// newActionsCmd builds the `actions` noun parent. Query verbs that read
// CI state and present a summary live under it (matches `gh run list` /
// `gh workflow list` conventions). The noun is extensible — `actions
// list`, `actions rerun` could grow here later.
func newActionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "actions",
		Short: "Inspect GitHub Actions across repos in scope",
	}
	cmd.AddCommand(newActionsStatusCmd())
	return cmd
}

func newActionsStatusCmd() *cobra.Command {
	var repoFlag string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report which GitHub Actions pipelines are red in every repo in scope",
		Long: `Report the last completed run of each active workflow of every repo in scope.
Pull request runs are left out: a workflow is judged by its last run on the
default branch, or on any ref when it runs on tag pushes. Reusable workflows
(a file name starting with "_", or only called by others) are left out.

A failure, timed_out, startup_failure or action_required run is red. Each red
pipeline shows the open issues that track it (they cite its run id, or are a
"Pipeline red: ..." issue named after it), "untracked", or "tracking unknown"
when that could not be searched. A run waiting for an environment approval is
shown with its environment and how long it has waited.

A clone's owner/repo is read from its origin remote, so a fork reports itself;
every GitHub call is REST. --repo <owner/repo> also works outside a workspace.

A repo that cannot be read is an error line and makes the command exit 1. Red
pipelines are a finding, not an error: they don't change the exit code.

--json prints {"repos": [{repo, errors, workflows}]} instead; each workflow has
file, name, enabled, state (pass, fail, waiting or none), conclusion, url, at,
waiting ({environment, hours, url} or null), and for a red one tracking (a list
of issues, empty when untracked) and trackingError (set when it is unknown).`,
		Example: `  gh optivem actions status
  gh optivem actions status --repo shop
  gh optivem actions status --repo optivem/shop --json`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runActionsStatus(repoFlag, jsonOut))
		},
	}
	cmd.Flags().StringVar(&repoFlag, "repo", "", "Only report the named repo (<name> or <owner/repo>); it is looked up among the workspace repos (implies --workspace), and an <owner/repo> outside them is queried on GitHub directly")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the result as one JSON object on stdout instead of the report")
	return cmd
}

// selectActionsRepos narrows folders to the repo named by --repo ("" keeps
// all). A bare <name> matches the folder base name; <owner/repo> also needs
// the owner to match the folder's remote (nwoOf), and an unreadable
// remote is an error when an owner is given. An unknown repo is an error.
func selectActionsRepos(folders []string, repo string, nwoOf func(folder string) (string, error)) ([]string, error) {
	if repo == "" {
		return folders, nil
	}
	owner, name := "", repo
	if i := strings.Index(repo, "/"); i >= 0 {
		owner, name = repo[:i], repo[i+1:]
	}
	var out []string
	for _, f := range folders {
		if repoBaseName(f) != name {
			continue
		}
		if owner != "" {
			nwo, err := nwoOf(f)
			if err != nil {
				return nil, fmt.Errorf("--repo %q names owner %q but the remote of %s cannot be read: %w", repo, owner, f, err)
			}
			if !strings.EqualFold(nwo, owner+"/"+name) {
				continue
			}
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w %q: not found among the %d repo(s) of the workspace", errUnknownActionsRepo, repo, len(folders))
	}
	return out, nil
}

// errUnknownActionsRepo marks a --repo that names no workspace folder. An
// <owner/repo> value is then queried on GitHub directly (-R) instead.
var errUnknownActionsRepo = errors.New("unknown repo")

// actionsTarget is one repo `actions status` reports on: a workspace folder
// (Dir set) or a repo outside the workspace (Dir ""). NWO is "" when the
// folder's owner/repo cannot be told, and Err says why.
type actionsTarget struct {
	Dir   string
	NWO   string
	Label string
	Err   error
}

// resolveActionsTargets turns the workspace folders and --repo into targets.
// A --repo <owner/repo> missing from the workspace becomes a remote-only
// target, so any repo the user can read can be checked.
func resolveActionsTargets(folders []string, repoFilter string, nwoOf func(string) (string, error)) ([]actionsTarget, error) {
	selected, err := selectActionsRepos(folders, repoFilter, nwoOf)
	if err != nil {
		if owner, name, ok := strings.Cut(repoFilter, "/"); errors.Is(err, errUnknownActionsRepo) && ok && owner != "" && name != "" && !strings.Contains(name, "/") {
			return []actionsTarget{{NWO: repoFilter, Label: repoFilter}}, nil
		}
		return nil, err
	}
	targets := make([]actionsTarget, 0, len(selected))
	for _, f := range selected {
		nwo, err := nwoOf(f)
		targets = append(targets, actionsTarget{Dir: f, NWO: nwo, Label: relOrSelf(f), Err: err})
	}
	return targets, nil
}

// repoSlug is the owner/repo of the clone at dir on GitHub, read from its origin
// remote: no API call (cloud sessions block GraphQL), and a fork is itself, not
// its upstream.
func repoSlug(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", originRemote).Output()
	if err != nil {
		return "", fmt.Errorf("%s has no origin remote (git remote get-url origin: %w); add one, or pass --repo <owner/repo>", dir, err)
	}
	url := strings.TrimSpace(string(out))
	nwo, err := nwoFromRemoteURL(url)
	if err != nil {
		// Never print a token that is part of the URL.
		return "", fmt.Errorf("the host of the origin remote of %s was not recognised as github.com: %s; pass --repo <owner/repo>", dir, urlUserRe.ReplaceAllString(url, "://"))
	}
	return nwo, nil
}

var urlUserRe = regexp.MustCompile(`://[^/]*@`)

func runActionsStatus(repoFilter string, jsonOut bool) error {
	wsFlag := workspaceFlagValue
	if wsFlag == "" && repoFilter != "" {
		wsFlag = workspace.FlagAll
	}
	scope, err := workspace.Resolve(wsFlag)
	// --repo <owner/repo> needs no workspace: with none to look it up in, it is
	// read from GitHub. A --workspace given by hand must still resolve.
	banner := ""
	switch {
	case err == nil:
		banner = scopeBannerLine(scope)
	case workspaceFlagValue == "" && strings.Contains(repoFilter, "/") && errors.Is(err, workspace.ErrNoWorkspaceFile):
		banner = "Mode: remote repo (no workspace)"
	default:
		return err
	}
	targets, err := resolveActionsTargets(scope.Folders, repoFilter, repoSlug)
	if err != nil {
		return fmt.Errorf("%w (workspace: %s)", err, banner)
	}
	if !jsonOut {
		fmt.Println(workspaceSeparator)
		fmt.Printf("  %s\n", banner)
		fmt.Println("  GitHub Actions Status Check")
		fmt.Println(workspaceSeparator)
		shell.CheckRateLimit()
	}
	repos := readActionsStatus(pipelines.GH(nil), targets, time.Now())
	if jsonOut {
		return writeActionsJSON(os.Stdout, repos)
	}
	return printActionsStatus(os.Stdout, repos)
}

// ── rate-limit ──────────────────────────────────────────────────────────

// newRateLimitCmd builds the bare `rate-limit` verb. Single GitHub API
// call — no scope cascade is needed (the rate limit is per-token, not
// per-repo), so this command does not call workspace.Resolve and does
// not print the scope banner.
func newRateLimitCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "rate-limit",
		Short:   "Show current GitHub API rate limits and reset times",
		Example: `  gh optivem rate-limit`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runRateLimit())
		},
	}
}

func runRateLimit() error {
	fmt.Println("==========================================")
	fmt.Println("  GitHub API Rate Limits")
	fmt.Println("==========================================")
	fmt.Println()
	const jq = `.resources | to_entries[] | "\(.key):\n  Used:      \(.value.used) / \(.value.limit)\n  Remaining: \(.value.remaining)\n  Resets at: \(.value.reset | todate)\n"`
	out, err := shell.RunCapture(`gh api rate_limit --jq `+shellQuote(jq), "")
	if err != nil {
		return fmt.Errorf("gh api rate_limit: %w", err)
	}
	fmt.Println(out)
	return nil
}

// ── lint-history (TBD-discipline drift detector) ────────────────────────

// NOTE: lint-history and stale-branches were added to enforce TBD
// discipline (docs/tbd.md) — they catch when someone has fallen off the
// rails. lint-history flags merge commits on main, which violate the
// "linear trunk" rule (#4). stale-branches flags local branches older
// than --age, which violate the "hours, not days" rule (#3 / line 61).
// Both are periodic-audit tools, not daily-workflow tools. They live at
// root, listed in --help, next to the other universal git verbs (sync,
// commit, branch); decided 2026-11-09.

// lintHistoryOptions captures the per-invocation flags for `lint-history`.
type lintHistoryOptions struct {
	Limit int
}

func newLintHistoryCmd() *cobra.Command {
	opts := lintHistoryOptions{}
	cmd := &cobra.Command{
		Use:   "lint-history [--limit N]",
		Short: "Flag merge commits on main in every repo in scope (docs/tbd.md drift detector)",
		Long: `For each repo in scope, scan the last N first-parent commits of main for
merge commits and flag any hits. docs/tbd.md mandates a linear trunk — any
merge commit on main is drift. Exits non-zero when drift is found.

Inspected ref is origin/main when present, falling back to local main. Repos
with neither are skipped. Run ` + "`gh optivem sync`" + ` first if you want the
freshest remote state — lint-history does not fetch.`,
		Example: `  gh optivem lint-history
  gh optivem lint-history --limit 500`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runLintHistory(opts))
		},
	}
	cmd.Flags().IntVar(&opts.Limit, "limit", 100, "Number of first-parent commits on main to scan per repo")
	return cmd
}

func runLintHistory(opts lintHistoryOptions) error {
	if opts.Limit <= 0 {
		return fmt.Errorf("--limit must be a positive integer, got %d", opts.Limit)
	}
	scope, err := workspace.Resolve(workspaceFlagValue)
	if err != nil {
		return err
	}

	fmt.Println(workspaceSeparator)
	fmt.Printf("  %s\n", scopeBannerLine(scope))
	fmt.Printf("  Lint history — last %d commits on main per repo\n", opts.Limit)
	fmt.Println(workspaceSeparator)

	cleanRepos, dirtyRepos, skippedRepos := 0, 0, 0
	for _, repo := range scope.Folders {
		fmt.Println()
		fmt.Printf("--- %s ---\n", relOrSelf(repo))
		ref := mainLintRef(repo)
		if ref == "" {
			fmt.Println("  ⏭  no main / origin/main — skipped")
			skippedRepos++
			continue
		}
		merges, err := lintHistoryOneRepo(repo, ref, opts.Limit)
		if err != nil {
			return fmt.Errorf("git log in %s: %w", repo, err)
		}
		if len(merges) == 0 {
			fmt.Printf("  ✓ linear (%s)\n", ref)
			cleanRepos++
			continue
		}
		fmt.Printf("  ✗ %d merge commit(s) on %s:\n", len(merges), ref)
		for _, line := range merges {
			fmt.Printf("    %s\n", line)
		}
		dirtyRepos++
	}

	fmt.Println()
	fmt.Println(workspaceSeparator)
	fmt.Printf("  Done. %d linear, %d with merge commits, %d skipped.\n", cleanRepos, dirtyRepos, skippedRepos)
	fmt.Println(workspaceSeparator)
	if dirtyRepos > 0 {
		return fmt.Errorf("lint-history: %d repo(s) have merge commits on main (docs/tbd.md requires linear trunk)", dirtyRepos)
	}
	return nil
}

// lintHistoryOneRepo returns the merge commits in the last `limit` first-parent
// commits of `ref` in repo. Each line is "<short-sha> <subject>". Returns
// (nil, nil) for a clean linear window.
func lintHistoryOneRepo(repo, ref string, limit int) ([]string, error) {
	out, err := captureGit(repo, "log", "--merges", "--first-parent", ref,
		fmt.Sprintf("-%d", limit), "--pretty=format:%h %s")
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(out, "\n")
	if trimmed == "" {
		return nil, nil
	}
	return strings.Split(trimmed, "\n"), nil
}

// mainLintRef returns "origin/main" when that ref exists, falling back to
// "main" when only the local branch is present, or "" when neither is. The
// remote-tracking ref is preferred so lint-history reports against the
// authoritative trunk, not a stale local branch.
func mainLintRef(repo string) string {
	if _, err := captureGit(repo, gitSubRevParse, "--verify", gitFlagQuiet, "origin/main"); err == nil {
		return "origin/main"
	}
	if _, err := captureGit(repo, gitSubRevParse, "--verify", gitFlagQuiet, "main"); err == nil {
		return "main"
	}
	return ""
}

// ── stale-branches (TBD-discipline drift detector) ──────────────────────
//
// See the NOTE above lint-history. stale-branches enforces the same
// docs/tbd.md discipline from a different angle: branches that have
// drifted past the Scaled-TBD "hours, not days" threshold.

// staleBranchesOptions captures the per-invocation flags for `stale-branches`.
type staleBranchesOptions struct {
	Age time.Duration
}

// staleBranch is one local branch that's older than the threshold, with the
// committer-date of its tip.
type staleBranch struct {
	Name string
	Tip  time.Time
}

func newStaleBranchesCmd() *cobra.Command {
	opts := staleBranchesOptions{Age: 24 * time.Hour}
	cmd := &cobra.Command{
		Use:   "stale-branches [--age <duration>]",
		Short: "List local branches in each repo in scope whose tip is older than the threshold",
		Long: `For each repo in scope, list local branches (excluding main) whose tip
commit was authored more than --age ago. docs/tbd.md:62 sets the "hours, not
days" expectation for Scaled-TBD branch lifetime; this command helps
Scaled-TBD teams notice when a branch has drifted from that discipline.

Reports the branch name and the age of the tip commit. Exits zero whether or
not stale branches were found — the output is informational, not enforcement.`,
		Example: `  gh optivem stale-branches
  gh optivem stale-branches --age 4h
  gh optivem stale-branches --age 72h`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runStaleBranches(opts))
		},
	}
	cmd.Flags().DurationVar(&opts.Age, "age", 24*time.Hour,
		"Flag branches whose tip is older than this duration (Go syntax: 4h, 72h, 1h30m)")
	return cmd
}

func runStaleBranches(opts staleBranchesOptions) error {
	if opts.Age <= 0 {
		return fmt.Errorf("--age must be a positive duration, got %v", opts.Age)
	}
	scope, err := workspace.Resolve(workspaceFlagValue)
	if err != nil {
		return err
	}

	cutoff := time.Now().Add(-opts.Age)

	fmt.Println(workspaceSeparator)
	fmt.Printf("  %s\n", scopeBannerLine(scope))
	fmt.Printf("  Stale branches — tip older than %s per repo\n", opts.Age)
	fmt.Println(workspaceSeparator)

	cleanRepos, staleRepoCount, staleBranchTotal := 0, 0, 0
	for _, repo := range scope.Folders {
		fmt.Println()
		fmt.Printf("--- %s ---\n", relOrSelf(repo))
		stale, err := staleBranchesOneRepo(repo, cutoff)
		if err != nil {
			return fmt.Errorf("stale-branches in %s: %w", repo, err)
		}
		if len(stale) == 0 {
			fmt.Println("  ✓ no stale branches")
			cleanRepos++
			continue
		}
		staleRepoCount++
		for _, b := range stale {
			fmt.Printf("  ⚠ %s — last commit %s ago\n", b.Name, formatBranchAge(time.Since(b.Tip)))
			staleBranchTotal++
		}
	}

	fmt.Println()
	fmt.Println(workspaceSeparator)
	fmt.Printf("  Done. %d clean, %d with stale branches (%d total, threshold %s).\n",
		cleanRepos, staleRepoCount, staleBranchTotal, opts.Age)
	fmt.Println(workspaceSeparator)
	return nil
}

// staleBranchesOneRepo returns local branches (excluding main) whose tip
// committer-date is at or before cutoff. Sorted oldest-first so the worst
// offender appears first in the report.
func staleBranchesOneRepo(repo string, cutoff time.Time) ([]staleBranch, error) {
	out, err := captureGit(repo, "for-each-ref",
		"--format=%(refname:short)|%(committerdate:unix)",
		"refs/heads")
	if err != nil {
		return nil, fmt.Errorf("git for-each-ref: %w", err)
	}
	var stale []staleBranch
	for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		name, tsStr, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		if name == "main" {
			continue
		}
		ts, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
		if err != nil {
			continue
		}
		tip := time.Unix(ts, 0)
		if !tip.After(cutoff) {
			stale = append(stale, staleBranch{Name: name, Tip: tip})
		}
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].Tip.Before(stale[j].Tip) })
	return stale, nil
}

// formatBranchAge renders d as "<1h", "Nh", "Nd", or "Nd Mh" — coarse
// resolution suitable for a stale-branch report. Sub-hour ages are not useful
// here so they round down to "<1h".
func formatBranchAge(d time.Duration) string {
	if d < time.Hour {
		return "<1h"
	}
	hours := int(d.Hours())
	if hours < 24 {
		return fmt.Sprintf("%dh", hours)
	}
	days := hours / 24
	rem := hours % 24
	if rem == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, rem)
}

// ── helpers ─────────────────────────────────────────────────────────────

// runGit runs `git -C <repo> <args...>` with stdout/stderr passed through to
// the operator. Local git operations are not retried — a failure usually
// means a real condition the operator must resolve (merge conflict, no
// upstream, auth, etc.).
func runGit(repo string, args ...string) error {
	full := append([]string{"-C", repo}, args...)
	cmd := exec.Command("git", full...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// runGitTeeStderr runs `git -C <repo> <args...>`, streams stderr to the
// operator AND returns it as a string so the caller can pattern-match on
// rejection messages. Used by pushWithPullRetry to detect non-fast-forward
// rejection without losing the operator's view of what git said.
func runGitTeeStderr(repo string, args ...string) (string, error) {
	full := append([]string{"-C", repo}, args...)
	cmd := exec.Command("git", full...)
	cmd.Stdout = os.Stdout
	var captured strings.Builder
	cmd.Stderr = io.MultiWriter(os.Stderr, &captured)
	err := cmd.Run()
	return captured.String(), err
}

// pushWithPullRetry runs `git push` in repo, with up to maxPushAttempts
// attempts when the push is rejected for being non-fast-forward (e.g. the bot
// landed `Bump VERSION ...` on main between our pull and push — see
// docs/tbd.md). On rejection it runs pull and retries. Non-rejection errors
// (auth, network, etc.) are not retried — another pull won't fix them.
func pushWithPullRetry(repo string, pull func(string) error) error {
	if err := mainForcePushGuard(repo); err != nil {
		return err
	}
	const maxPushAttempts = 3
	for attempt := 1; attempt <= maxPushAttempts; attempt++ {
		stderr, err := runGitTeeStderr(repo, "push")
		if err == nil {
			return nil
		}
		if !isNonFastForwardRejection(stderr) || attempt == maxPushAttempts {
			return fmt.Errorf("git push in %s: %w", repo, err)
		}
		fmt.Printf("  ↻ racing origin/main, retrying (%d/%d)…\n", attempt, maxPushAttempts-1)
		// Tree is clean at this point unless the caller passed the
		// autostash pull (a --paths commit next to another session's
		// uncommitted work). Explicit single-target (pullRebaseUpstream*)
		// rather than a bare `git pull --rebase` so a multi-worktree
		// checkout can't resolve multiple rebase heads.
		if err := pull(repo); err != nil {
			return fmt.Errorf("git pull --rebase in %s during push retry: %w", repo, err)
		}
	}
	return nil
}

// autostashConflictError reports a `git pull --rebase --autostash` whose
// rebase succeeded but whose autostash pop conflicted: git keeps the stash
// entry and leaves the conflicted re-apply in the working tree. The commit is
// deliberately not pushed so the operator sees the conflict first.
type autostashConflictError struct {
	repo     string
	stashSHA string
}

func (e *autostashConflictError) Error() string {
	ref := "stash@{0}"
	if e.stashSHA != "" {
		ref += " (" + e.stashSHA + ")"
	}
	return fmt.Sprintf("applying the autostash resulted in conflicts in %s — the other session's changes are in the stash at %s, "+
		"and the working tree holds the conflicted re-apply. Resolve it (or restore the files and `git -C %s stash pop`), then push",
		e.repo, ref, e.repo)
}

// stashTip returns the object name refs/stash points at, or "" when the repo
// has no stash.
func stashTip(repo string) (string, error) {
	out, err := captureGit(repo, "for-each-ref", "--format=%(objectname)", "refs/stash")
	if err != nil {
		return "", fmt.Errorf("git for-each-ref refs/stash in %s: %w", repo, err)
	}
	return strings.TrimSpace(out), nil
}

// pullRebaseUpstream is the pull --rebase of the current branch, split into
// `git fetch <remote> <branch>` then `git rebase <remote>/<branch>`, with the
// remote and remote-side branch resolved from the current branch's tracking
// config. `git pull --rebase` hands the fetched commit to the rebase through
// FETCH_HEAD, a shared unlocked file: another process fetching the same repo
// in between (an IDE auto-fetch) can leave several mergeable entries in it,
// and the pull aborts with "fatal: Cannot rebase onto multiple branches"
// (optivem/gh-optivem#56). Rebasing onto the remote-tracking ref takes
// FETCH_HEAD out of the picture. A conflict still fails the rebase non-zero.
// Callers must have already confirmed hasUpstream(repo).
func pullRebaseUpstream(repo string) error {
	remote, branch, err := upstreamRemoteBranch(repo)
	if err != nil {
		return err
	}
	target, err := fetchUpstreamRef(repo, remote, branch)
	if err != nil {
		return err
	}
	if err := runGit(repo, "rebase", target); err != nil {
		return fmt.Errorf("git rebase %s in %s: %w", target, repo, err)
	}
	return nil
}

// fetchUpstreamRef fetches branch from remote straight into its
// remote-tracking ref (refs/remotes/<remote>/<branch>) and returns that ref
// as the rebase target, so no caller reads FETCH_HEAD. A branch that tracks
// a local branch (remote ".") needs no fetch: its target is the local branch.
func fetchUpstreamRef(repo, remote, branch string) (string, error) {
	if remote == "." {
		return refsHeadsPrefix + branch, nil
	}
	target := "refs/remotes/" + remote + "/" + branch
	refspec := "+refs/heads/" + branch + ":" + target
	if err := runGit(repo, "fetch", gitFlagQuiet, "--no-write-fetch-head", remote, refspec); err != nil {
		return "", fmt.Errorf("git fetch %s %s in %s: %w", remote, branch, repo, err)
	}
	return target, nil
}

// headOnRemoteTimeout bounds the ls-remote so a hung remote cannot stall a run.
var headOnRemoteTimeout = 30 * time.Second

// headOnRemote reports whether the current branch's commit is already on its
// upstream branch as the remote sees it (`git ls-remote`), so a failed pull
// or push is not reported as "NOT pushed" when the work in fact shipped.
// ok is false when that cannot be told (detached HEAD — e.g. a rebase
// stopped on a conflict —, no tracking config, unreachable remote, or a
// remote tip whose object is not local).
func headOnRemote(repo string) (on, ok bool) {
	remote, branch, err := upstreamRemoteBranch(repo)
	if err != nil || remote == "." {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), headOnRemoteTimeout)
	defer cancel()
	lsCmd := exec.CommandContext(ctx, "git", "-C", repo, "ls-remote", remote, refsHeadsPrefix+branch)
	// Transport helpers (git-remote-https, ssh) can keep the stdout pipe open
	// after git is killed; WaitDelay makes Output return anyway.
	lsCmd.WaitDelay = 2 * time.Second
	lsCmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	lsOut, err := lsCmd.Output()
	if err != nil {
		reason := err.Error()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if se := strings.TrimSpace(string(ee.Stderr)); se != "" {
				reason += ": " + se
			}
		}
		if ctx.Err() != nil {
			reason = fmt.Sprintf("timed out after %s", headOnRemoteTimeout)
		}
		fmt.Printf("  (could not check whether HEAD is on the remote: %s)\n", reason)
		return false, false
	}
	out := string(lsOut)
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return false, true // branch absent on the remote: not pushed
	}
	remoteTip := fields[0]
	head, err := captureGit(repo, gitSubRevParse, refsHeadsPrefix+branch)
	if err != nil {
		return false, false
	}
	local := strings.TrimSpace(head)
	if local == remoteTip {
		return true, true
	}
	err = exec.Command("git", "-C", repo, "merge-base", "--is-ancestor", local, remoteTip).Run()
	if err == nil {
		return true, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, true
	}
	return false, false
}

// upstreamRemoteBranch resolves the current branch's tracking remote and the
// remote-side branch name from git config (branch.<name>.remote and
// branch.<name>.merge). Callers gate on hasUpstream(repo), so an unset value
// here is a real misconfiguration rather than the ordinary no-upstream case.
func upstreamRemoteBranch(repo string) (remote, branch string, err error) {
	cur := currentBranch(repo)
	if cur == "" || cur == "HEAD" {
		return "", "", fmt.Errorf("cannot resolve upstream in %s: detached HEAD", repo)
	}
	remoteOut, rerr := captureGit(repo, "config", "--get", "branch."+cur+".remote")
	mergeOut, merr := captureGit(repo, "config", "--get", "branch."+cur+".merge")
	remote = strings.TrimSpace(remoteOut)
	merge := strings.TrimSpace(mergeOut)
	if rerr != nil || merr != nil || remote == "" || merge == "" {
		return "", "", fmt.Errorf("no tracking config for branch %q in %s (branch.%s.remote / branch.%s.merge unset)", cur, repo, cur, cur)
	}
	branch = strings.TrimPrefix(merge, refsHeadsPrefix)
	return remote, branch, nil
}

// currentBranch returns the short ref name of HEAD in repo (e.g. "main" or
// "feature/x"). Empty on detached HEAD or error.
func currentBranch(repo string) string {
	out, err := captureGit(repo, gitSubRevParse, gitFlagAbbrevRef, "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// upstreamRef returns the short upstream tracking ref for the current branch
// (e.g. "origin/main"). Empty when the branch has no upstream — cross-repo
// loops already skip such repos via hasUpstream.
func upstreamRef(repo string) string {
	out, err := captureGit(repo, gitSubRevParse, gitFlagAbbrevRef, "--symbolic-full-name", "@{u}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// tbdModeBanner returns the one-line "trunk-based" / "trunk-based with short-lived PRs" banner
// printed at the top of each repo's commit/sync iteration. Names the
// docs/tbd.md framing where the operator is actually doing work so the
// model is visible, not just documented.
func tbdModeBanner(repo string) string {
	branch := currentBranch(repo)
	if branch == "" || branch == "HEAD" {
		return "TBD mode: unknown (detached HEAD)"
	}
	if branch == "main" {
		return "trunk-based (on `main`)"
	}
	up := upstreamRef(repo)
	if up == "" {
		return fmt.Sprintf("trunk-based with short-lived PRs (on `%s`)", branch)
	}
	return fmt.Sprintf("trunk-based with short-lived PRs (on `%s`, upstream `%s`)", branch, up)
}

// mainForcePushGuard refuses to push when the current branch is `main` and
// local has diverged from the upstream in a way that would require a
// force-push (commits on both sides of HEAD...@{u}). Defense-in-depth for
// docs/tbd.md's "never force-push main" rule — the retry loop in
// pushWithPullRetry brings origin into local on a normal non-fast-forward
// rejection, so this guard only fires for the actually-dangerous case
// (e.g. an accidental `git reset` of an already-pushed main).
func mainForcePushGuard(repo string) error {
	if currentBranch(repo) != "main" {
		return nil
	}
	out, err := captureGit(repo, "rev-list", "--left-right", "--count", "HEAD...@{u}")
	if err != nil {
		// No upstream / unknown error — cross-repo loops already filter
		// no-upstream repos; surface other errors verbatim from the push.
		return nil
	}
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) != 2 {
		return nil
	}
	if fields[0] != "0" && fields[1] != "0" {
		return fmt.Errorf("refusing to push `%s`: local main has diverged from upstream (ahead %s, behind %s).\n       Pushing would require --force, which is forbidden on main (docs/tbd.md).\n       Inspect:  git -C %s log --oneline --left-right HEAD...@{u}",
			repo, fields[0], fields[1], repo)
	}
	return nil
}

// isNonFastForwardRejection reports whether stderr from `git push` shows the
// "someone else pushed first" pattern that a `pull --rebase + push` cycle
// resolves. Conservative — any other failure (auth, network, hook reject) is
// surfaced verbatim so the operator sees the real cause.
func isNonFastForwardRejection(stderr string) bool {
	return strings.Contains(stderr, "[rejected]") ||
		strings.Contains(stderr, "non-fast-forward") ||
		strings.Contains(stderr, "fetch first") ||
		strings.Contains(stderr, "Updates were rejected")
}

// captureGit returns the stdout of `git -C <repo> <args...>`. Used for
// status/diff parsing; stderr is discarded so a "no upstream" warning
// does not pollute parsing.
func captureGit(repo string, args ...string) (string, error) {
	full := append([]string{"-C", repo}, args...)
	cmd := exec.Command("git", full...)
	out, err := cmd.Output()
	return string(out), err
}

// captureGitIndex is captureGit reading the index file index.
func captureGitIndex(repo, index string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	out, err := cmd.Output()
	return string(out), err
}

// hasUpstream reports whether the repo's current branch has a remote tracking
// branch. Callers skip pull/push for repos without one.
func hasUpstream(repo string) bool {
	_, err := captureGit(repo, gitSubRevParse, gitFlagAbbrevRef, "--symbolic-full-name", "@{u}")
	return err == nil
}

// untrackedLines returns the lines from `git status --short` that begin with
// `??` (untracked).
func untrackedLines(status string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(status))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "??") {
			out = append(out, line)
		}
	}
	return out
}

// splitPaths flattens the --paths values into one path list. The flag is a
// StringArray (no CSV parsing, so a double quote in a file name survives);
// each value is split on whitespace as the bash word-split would, and on
// commas, so `--paths "a b"`, `--paths a,b` and `--paths a --paths b` all
// yield [a b]. A comma written `\,` is part of the file name, not a
// separator. Empty entries are dropped.
func splitPaths(values ...string) []string {
	var out []string
	for _, v := range values {
		for _, word := range strings.Fields(v) {
			var cur strings.Builder
			flush := func() {
				if cur.Len() > 0 {
					out = append(out, cur.String())
					cur.Reset()
				}
			}
			for i := 0; i < len(word); i++ {
				switch {
				case word[i] == '\\' && i+1 < len(word) && word[i+1] == ',':
					cur.WriteByte(',')
					i++
				case word[i] == ',':
					flush()
				default:
					cur.WriteByte(word[i])
				}
			}
			flush()
		}
	}
	return out
}

// pathsToAdd drops from paths each one that matches nothing in the index or
// working tree but has a staged deletion under it — the old side of a staged
// `git mv`, or a `git rm` — since git add would reject it and its change is
// already in the index. Every other path is kept.
func pathsToAdd(repo string, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if st, err := os.Lstat(filepath.Join(repo, p)); err == nil && !st.IsDir() {
			out = append(out, p)
			continue
		}
		present, err := captureGit(repo, "ls-files", gitFlagCached, "--others", "--", p)
		if err != nil {
			return nil, fmt.Errorf("git ls-files %s in %s: %w", p, repo, err)
		}
		if strings.TrimSpace(present) == "" {
			deleted, err := captureGit(repo, "diff", gitFlagCached, gitFlagNameOnly, "--diff-filter=D", "--", p)
			if err != nil {
				return nil, fmt.Errorf("git diff --cached %s in %s: %w", p, repo, err)
			}
			if strings.TrimSpace(deleted) != "" {
				continue
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// hasPaths reports whether --paths named at least one path.
func (o commitOptions) hasPaths() bool {
	return len(o.paths()) > 0
}

// paths is the --paths and --paths-from list.
func (o commitOptions) paths() []string {
	return append(splitPaths(o.Paths...), o.listedPaths...)
}

// loadPathsFrom reads the --paths-from file, one path per line. A list that
// names no path is an error: it must not turn into a commit of everything.
func (o *commitOptions) loadPathsFrom(stdin io.Reader) error {
	if o.PathsFrom == "" {
		return nil
	}
	var data []byte
	var err error
	if o.PathsFrom == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(o.PathsFrom)
	}
	if err != nil {
		return fmt.Errorf("read --paths-from %s: %w", o.PathsFrom, err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			o.listedPaths = append(o.listedPaths, line)
		}
	}
	if len(o.listedPaths) == 0 {
		return fmt.Errorf("--paths-from %s names no path", o.PathsFrom)
	}
	return nil
}

// pathsLabel renders the --paths list space-separated for status lines.
func (o commitOptions) pathsLabel() string {
	return strings.Join(o.paths(), " ")
}

// repoBaseName returns the last path segment of repo for --repo matching.
func repoBaseName(repo string) string {
	repo = strings.TrimRight(repo, `/\`)
	if i := strings.LastIndexAny(repo, `/\`); i >= 0 {
		return repo[i+1:]
	}
	return repo
}

// relOrSelf renders a repo path relative to the current working directory
// when feasible (cleaner output); falls back to the absolute path otherwise.
// Skips relativization when the result would escape upward more than two
// levels — the long `../../..` chain is less readable than the absolute path.
func relOrSelf(repo string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return repo
	}
	rel, err := filepath.Rel(cwd, repo)
	if err != nil {
		return repo
	}
	if strings.HasPrefix(rel, "..") {
		// Count leading `..` segments; bail out for deeply nested cases.
		parts := strings.Split(rel, string(filepath.Separator))
		ups := 0
		for _, p := range parts {
			if p == ".." {
				ups++
			} else {
				break
			}
		}
		if ups > 2 {
			return repo
		}
	}
	return rel
}

// stdinIsTTY mirrors main.go's isInteractive — duplicated here rather than
// exported to keep the private helper private. Both check the same thing
// (charDevice mode bit on stdin).
func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// shellQuote wraps s in single quotes, escaping any embedded single quotes
// using the standard POSIX `'\”` dance. Used when constructing commands
// passed to internal/shell.RunCapture (which itself splits on spaces).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
