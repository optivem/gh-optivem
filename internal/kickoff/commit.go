package kickoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Committer commits what the user approved, so each kickoff step can be kept
// or redone on its own. It never pushes.
type Committer interface {
	// Dirty lists the uncommitted files (slash form, from the git root) under
	// the given repo-relative paths.
	Dirty(paths []string) ([]string, error)
	// Commit commits exactly those files, whatever else is changed or staged,
	// and returns the short commit id.
	Commit(files []string, message string) (string, error)
	// Tracked reports whether git knows the file.
	Tracked(file string) (bool, error)
	// Ignored returns those of the repo-relative files, existing or not, that
	// git ignores and doesn't track, so a commit leaves them out.
	Ignored(files []string) ([]string, error)
}

// GitCommitter is the Committer over the project's git clone.
type GitCommitter struct{ Root string }

func (g GitCommitter) git(stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", g.Root}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()+stdout.String()))
	}
	return stdout.String(), nil
}

func (g GitCommitter) Dirty(paths []string) ([]string, error) {
	args := []string{"status", "--porcelain", "-z", "-uall", "--no-renames", "--"}
	for _, p := range paths {
		args = append(args, ":(literal)"+p)
	}
	out, err := g.git("", args...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range strings.Split(out, "\x00") {
		if len(e) > 3 {
			files = append(files, e[3:])
		}
	}
	return files, nil
}

func (g GitCommitter) Tracked(file string) (bool, error) {
	out, err := g.git("", "ls-files", "-z", "--", ":(top,literal)"+file)
	return out != "", err
}

func (g GitCommitter) Ignored(files []string) ([]string, error) {
	out, err := g.git(strings.Join(files, "\x00"), "check-ignore", "-z", "--stdin")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // none of them
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}

func (g GitCommitter) Commit(files []string, message string) (string, error) {
	// The list goes through stdin: a long one does not fit a Windows command line.
	// Only existing files are added: git refuses to add a deletion that is
	// already staged, and the commit picks up every listed deletion by itself.
	var spec, existing strings.Builder
	for _, f := range files {
		entry := ":(top,literal)" + f + "\x00"
		spec.WriteString(entry)
		_, err := os.Lstat(filepath.Join(g.Root, filepath.FromSlash(f)))
		if err == nil {
			existing.WriteString(entry)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("check %s: %w", f, err)
		}
	}
	fromStdin := []string{"--pathspec-from-file=-", "--pathspec-file-nul"}
	if existing.Len() > 0 {
		if _, err := g.git(existing.String(), append([]string{"add"}, fromStdin...)...); err != nil {
			return "", err
		}
	}
	if _, err := g.git(spec.String(), append([]string{"commit", "-m", message}, fromStdin...)...); err != nil {
		return "", err
	}
	id, err := g.git("", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(id), err
}

// commitsOnApproval reports whether approving a step also commits it.
func (o Options) commitsOnApproval() bool { return o.Commits != nil && !o.NoCommit }

// phaseFiles lists the uncommitted files an approval of ph covers. Earlier
// approved phases are included, so a commit that failed or was left out
// (--no-commit) is caught up by the next one. The description is in a later
// phase only with a recorded approval that still holds: an edit made meanwhile
// has not been approved, and approveDescription asks about it.
func phaseFiles(o Options, ph Phase) ([]string, error) {
	if ph == PhaseDescription {
		if o.NoCommit { // its approval is recorded instead of committed
			return o.Commits.Dirty([]string{ProductFile, ProgressFile})
		}
		return o.Commits.Dirty([]string{ProductFile})
	}
	paths := []string{ProgressFile, MockupsDir}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return nil, err
	}
	if ok, err := prog.descriptionApproved(o.Layout); err != nil {
		return nil, err
	} else if ok {
		paths = append(paths, ProductFile)
	}
	// The approval of the mockups removes the comments on them.
	moved := []string{LegacyPrototypeDir, MockupComments}
	if ph != PhaseMockup {
		paths = append(paths, o.Layout.DiagramFile())
		moved = append(moved, LegacyDiagramFile)
	}
	// A file moved from its old place is committed together with its removal there.
	for _, p := range moved {
		if _, err := os.Lstat(o.Layout.Abs(p)); errors.Is(err, os.ErrNotExist) {
			paths = append(paths, p)
		} else if err != nil {
			return nil, fmt.Errorf("check %s: %w", p, err)
		}
	}
	if ph != PhaseUseCases {
		return o.Commits.Dirty(paths)
	}
	files, err := o.Commits.Dirty(append(paths, o.Layout.UseCasesRel()))
	if err != nil {
		return nil, err
	}
	// The use cases phase also renumbered the greeting sample's test tags.
	tests, err := renumberedTests(o)
	return append(files, tests...), err
}

// renumberedTests lists the uncommitted tests that carry a tag of the
// renumbered greeting sample. Other changed tests are the user's own work.
func renumberedTests(o Options) ([]string, error) {
	var files []string
	tests, err := o.Commits.Dirty([]string{SystemTestDir})
	if err != nil {
		return nil, err
	}
	for _, f := range tests {
		if !sampleTestExts[filepath.Ext(f)] {
			continue
		}
		data, err := os.ReadFile(o.Layout.Abs(f))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f, err)
		}
		if renumberedTestTagRe.Match(data) {
			files = append(files, f)
		}
	}
	return files, nil
}

// ignoredFiles returns the files of the steps up to ph that git ignores: a
// commit would leave them out without a word, and a fresh clone would miss
// them. System files are left out on purpose.
func ignoredFiles(o Options, ph Phase) ([]string, error) {
	failed := func(err error) ([]string, error) {
		return nil, fmt.Errorf("check whether git ignores a %s file: %w", ph, err)
	}
	files := []string{ProductFile, ProgressFile}
	folders := []string{MockupsDir}
	if ph != PhaseMockup {
		files = append(files, o.Layout.DiagramFile())
	}
	if ph == PhaseUseCases {
		folders = append(folders, o.Layout.UseCasesRel())
	}
	for _, dir := range folders {
		found, err := walkFiles(o.Layout.Abs(dir))
		if err != nil {
			return failed(err)
		}
		for _, f := range found {
			rel, err := filepath.Rel(o.Layout.Root, f)
			if err != nil {
				return failed(err)
			}
			if rel = filepath.ToSlash(rel); !isSystemFile(strings.TrimPrefix(rel, dir+"/")) {
				files = append(files, rel)
			}
		}
	}
	ignored, err := o.Commits.Ignored(files)
	if err != nil {
		return failed(err)
	}
	return ignored, nil
}

// sayIgnored names the ignored files and how to stop that; "" for none.
func sayIgnored(ignored []string) string {
	if len(ignored) == 0 {
		return ""
	}
	names := strings.Join(ignored[:min(len(ignored), manyFiles)], ", ")
	if more := len(ignored) - manyFiles; more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("git ignores %s, so the commit would miss it. Change the rule that ignores it (`git check-ignore -v %s` shows it)", names, ignored[0])
}

// refuseIgnored returns an error that names the files of ignoredFiles.
func refuseIgnored(o Options, ph Phase) error {
	ignored, err := ignoredFiles(o, ph)
	if err != nil || len(ignored) == 0 {
		return err
	}
	return errors.New(sayIgnored(ignored) + ", then answer again")
}

// filesToApprove lists the files that approving ph will commit, sorted. The
// approval itself changes the progress file, so that one is always in, and the
// approval of the mockups removes the comments on them.
func filesToApprove(o Options, ph Phase) ([]string, error) {
	files, err := phaseFiles(o, ph)
	if err != nil {
		return nil, fmt.Errorf("list the %s files to commit: %w", ph, err)
	}
	if ph != PhaseDescription && !slices.Contains(files, ProgressFile) {
		files = append(files, ProgressFile)
	}
	if ph == PhaseMockup && !slices.Contains(files, MockupComments) {
		if committed, err := o.Commits.Tracked(MockupComments); err != nil {
			return nil, fmt.Errorf("list the %s files to commit: %w", ph, err)
		} else if committed {
			files = append(files, MockupComments)
		}
	}
	slices.Sort(files)
	return files, nil
}

// unfinishedFiles lists the files "Commit and stop" commits at ph, sorted: the
// uncommitted ones of phaseFiles, and at the mockups the comments on them.
func unfinishedFiles(o Options, ph Phase) ([]string, error) {
	files, err := phaseFiles(o, ph)
	if err != nil {
		return nil, fmt.Errorf("list the unfinished %s files: %w", ph, err)
	}
	if ph == PhaseMockup && !slices.Contains(files, MockupComments) {
		comments, err := o.Commits.Dirty([]string{MockupComments})
		if err != nil {
			return nil, fmt.Errorf("list the unfinished %s files: %w", ph, err)
		}
		files = append(files, comments...)
	}
	slices.Sort(files)
	return files, nil
}

// commitUnfinished commits what "Commit and stop" was asked for, without an
// approval. problem says why it did not: the user stays at the checkpoint.
// shown is the list they saw. The comments are left out of the comparison,
// because they are written while it is shown.
func commitUnfinished(o Options, ph Phase, shown []string) (problem string) {
	failed := func(err error) string {
		problem := fmt.Sprintf("Nothing was committed, so kickoff did not stop: %v", err)
		fmt.Fprintln(o.Stdout, problem)
		return problem
	}
	if err := refuseIgnored(o, ph); err != nil {
		return failed(err)
	}
	files, err := unfinishedFiles(o, ph)
	if err != nil {
		return failed(err)
	}
	withoutComments := func(files []string) []string {
		return slices.DeleteFunc(slices.Clone(files), func(f string) bool { return f == MockupComments })
	}
	if !slices.Equal(withoutComments(files), withoutComments(shown)) {
		return failed(errors.New("the files changed while you were reviewing. Check them, then answer again"))
	}
	if ph == PhaseMockup && !slices.Contains(files, MockupComments) {
		exists, err := fileExists(o.Layout.Abs(MockupComments))
		if err != nil {
			return failed(err)
		}
		if tracked, err := o.Commits.Tracked(MockupComments); err != nil {
			return failed(err)
		} else if exists && !tracked {
			return failed(fmt.Errorf("git ignores %s, which holds your comments. Remove the rule that ignores it (`git check-ignore -v %s` shows it), then answer again", MockupComments, MockupComments))
		}
	}
	if len(files) == 0 {
		fmt.Fprintf(o.Stdout, "Nothing to commit: the last commit already holds the %s as it is now. If you did not push it yet, run `git push` to continue on another computer.\n", ph)
		return ""
	}
	message := fmt.Sprintf("Kickoff: %s in progress", ph)
	fmt.Fprintf(o.Stdout, "Committing the unfinished %s, not approved: %s\n", ph, strings.Join(fileLines(o.Layout, files), ", "))
	id, err := o.Commits.Commit(files, message)
	if err != nil {
		return failed(err)
	}
	fmt.Fprintf(o.Stdout, "Committed %s %q. It is not pushed: run `git push` to continue on another computer.\n", id, message)
	return ""
}

// showFilesToApprove prints what approving ph will commit, before the user
// answers, and returns that list. It is nil when an approval commits nothing.
func showFilesToApprove(o Options, ph Phase) ([]string, error) {
	if !o.commitsOnApproval() {
		return nil, nil
	}
	files, err := filesToApprove(o, ph)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(o.Stdout, "\nApproving commits these files (they are not pushed):\n%s", fileList(o.Layout, files))
	return files, nil
}

// stillListed reports whether approving ph commits exactly the files the user
// saw, and says so when not: they need to see the new list first.
func stillListed(o Options, ph Phase, shown []string) (bool, error) {
	if !o.commitsOnApproval() {
		return true, nil
	}
	files, err := filesToApprove(o, ph)
	if err != nil {
		return false, err
	}
	if slices.Equal(files, shown) {
		return true, nil
	}
	fmt.Fprintln(o.Stdout, "Nothing is approved yet: the files changed while you were reviewing.")
	return false, nil
}

// commitPhase says what it is about to commit, then commits the approved
// output of ph. With --no-commit it names the files left to commit. It does
// nothing without a Committer or without changes.
func commitPhase(o Options, ph Phase) error {
	if o.Commits == nil {
		return nil
	}
	files, err := phaseFiles(o, ph)
	if err != nil {
		return fmt.Errorf("list the %s files to commit: %w", ph, err)
	}
	if len(files) == 0 {
		return nil
	}
	if o.NoCommit {
		fmt.Fprintf(o.Stdout, "Not committed (--no-commit). Files left to commit:\n%s", fileList(o.Layout, files))
		return nil
	}
	return commitApproved(o, string(ph), files)
}

// commitApproved says what it is about to commit, then commits the files of
// what the user approved.
func commitApproved(o Options, what string, files []string) error {
	message := fmt.Sprintf("Kickoff: approve %s", what)
	fmt.Fprintf(o.Stdout, "Committing the approved %s: %s\n", what, strings.Join(fileLines(o.Layout, files), ", "))
	id, err := o.Commits.Commit(files, message)
	if err != nil {
		return fmt.Errorf("commit the approved %s (fix the cause, then commit these files yourself: %s): %w", what, strings.Join(fileLines(o.Layout, files), ", "), err)
	}
	fmt.Fprintf(o.Stdout, "Committed %s %q. It is not pushed: run `git push` when you want to share it.\n", id, message)
	return nil
}

// checkUncommitted names approved files that no commit holds, once no approval
// is left that would list and commit them. With --autopilot they stop the run:
// implement commits and pushes everything it finds changed.
func checkUncommitted(o Options) error {
	if !o.commitsOnApproval() {
		return nil
	}
	files, err := uncommitted(o)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	if o.Autopilot {
		return fmt.Errorf("--autopilot did not start: these approved files are not committed yet, and building the stories would commit and push them:\n%sCommit them yourself (`git add` them, then `git commit`), then run `gh optivem kickoff --autopilot` again", fileList(o.Layout, files))
	}
	fmt.Fprintf(o.Stdout, "Approved, but not committed yet. Commit these files yourself:\n%s", fileList(o.Layout, files))
	return nil
}

// uncommitted lists the approved files that no commit holds.
func uncommitted(o Options) ([]string, error) {
	files, err := phaseFiles(o, PhaseUseCases)
	if err != nil {
		return nil, fmt.Errorf("list the approved files that are not committed: %w", err)
	}
	if !slices.Contains(files, ProgressFile) {
		// The approvals are committed, and the sample's renumbering with them:
		// changes to its files since then are the user's own work.
		files = slices.DeleteFunc(files, func(f string) bool {
			return strings.HasPrefix(f, SystemTestDir+"/") || strings.HasPrefix(f, path.Join(o.Layout.UseCasesRel(), renumberedSampleFolder)+"/")
		})
	}
	return files, nil
}

// LeftToCommit names the approved files the user still has to commit, a folder
// with many of them once. problem says which ones git ignores, so that a commit
// would miss them; "" for none.
func LeftToCommit(o Options) (files []string, problem string, err error) {
	if o.Commits == nil {
		return nil, "", nil
	}
	if files, err = uncommitted(o); err != nil {
		return nil, "", err
	}
	ignored, err := ignoredFiles(o, PhaseUseCases)
	return fileLines(o.Layout, files), sayIgnored(ignored), err
}

// manyFiles is how many files of one folder are named before the folder gets
// a single line with its file count.
const manyFiles = 3

// fileLines names each file, and a folder with many files once, with its count.
func fileLines(l Layout, files []string) []string {
	folder := func(f string) string {
		for _, dir := range []string{MockupsDir, l.UseCasesRel(), SystemTestDir} {
			if strings.HasPrefix(f, dir+"/") {
				return dir + "/"
			}
		}
		return ""
	}
	count := map[string]int{}
	for _, f := range files {
		count[folder(f)]++
	}
	var lines []string
	for _, f := range files {
		if dir := folder(f); dir != "" && count[dir] > manyFiles {
			f = fmt.Sprintf("%s (%d files)", dir, count[dir])
		}
		if !slices.Contains(lines, f) {
			lines = append(lines, f)
		}
	}
	return lines
}

// fileList is fileLines as an indented list, one per line.
func fileList(l Layout, files []string) string {
	return "  " + strings.Join(fileLines(l, files), "\n  ") + "\n"
}

// approveDescription is the description's checkpoint: while docs/product.md
// has uncommitted changes, the user approves it before anything is built on
// it. It returns stop=true when they want to edit it first. Without a terminal
// only a description given to this run (given) or --approve approves it;
// otherwise the run stops for the user to review it.
func approveDescription(ctx context.Context, o Options, prog *Progress, given bool, approveBudget *bool) (bool, error) {
	if o.Commits == nil {
		return false, nil
	}
	files, err := o.Commits.Dirty([]string{ProductFile})
	if err != nil {
		return false, fmt.Errorf("check %s for uncommitted changes: %w", ProductFile, err)
	}
	if len(files) == 0 {
		return false, nil
	}
	// Approved in a run with --no-commit: the next step's commit includes it.
	if ok, err := prog.descriptionApproved(o.Layout); err != nil || ok {
		return false, err
	}
	if !o.canAsk() {
		if !given {
			if !*approveBudget {
				fmt.Fprintf(o.Stdout, "%s has changes you have not approved. Review it, then run `gh optivem kickoff --approve` to approve%s it.\n", ProductFile, map[bool]string{true: " and commit"}[o.commitsOnApproval()])
				return true, checkpointYield(o, PhaseDescription)
			}
			*approveBudget = false
		}
		return false, descriptionApprovedNow(o, prog)
	}
	for {
		data, err := os.ReadFile(o.Layout.Abs(ProductFile))
		if err != nil {
			return false, fmt.Errorf("read %s: %w", ProductFile, err)
		}
		fmt.Fprintf(o.Stdout, "\nYour description (%s):\n\n%s\n", ProductFile, strings.TrimSpace(string(data)))
		shown, err := showFilesToApprove(o, PhaseDescription)
		if err != nil {
			return false, err
		}
		fmt.Fprintln(o.Stdout)
		reply, err := askReview(ctx, o, Review{Phase: PhaseDescription, Files: shown})
		if err != nil {
			return false, err
		}
		if reply.Answer != AnswerApprove {
			fmt.Fprintf(o.Stdout, "Stopped. Edit %s, then re-run `gh optivem kickoff` to continue.\n", ProductFile)
			return true, checkpointYield(o, PhaseDescription)
		}
		if ok, err := stillListed(o, PhaseDescription, shown); err != nil {
			return false, err
		} else if ok {
			return false, descriptionApprovedNow(o, prog)
		}
	}
}

// descriptionApprovedNow commits the approved description. With --no-commit it
// records the approval instead, so an unchanged description is not asked about
// again.
func descriptionApprovedNow(o Options, prog *Progress) error {
	if o.NoCommit {
		if o.User == "" {
			return errNoApprover
		}
		if err := prog.ApproveDescription(o.Layout, o.User, o.Now()); err != nil {
			return err
		}
		if err := prog.Save(o.Layout); err != nil {
			return err
		}
	}
	return commitPhase(o, PhaseDescription)
}
