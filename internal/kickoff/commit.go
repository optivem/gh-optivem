package kickoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
// (--no-commit) is caught up by the next one. What another phase made is in only
// with a recorded approval that still holds: an edit made meanwhile has not been
// approved, and kickoff asks about it.
func phaseFiles(o Options, ph Phase) ([]string, error) {
	if ph == PhaseDescription {
		if o.NoCommit { // its approval is recorded instead of committed
			return o.Commits.Dirty([]string{ProductFile, ProgressFile})
		}
		paths := []string{ProductFile}
		if prog, err := LoadProgress(o.Layout); err != nil {
			return nil, err
		} else if prog.Ticket != "" || prog.ExistingSystem != nil { // noted before the first approval
			paths = append(paths, ProgressFile)
		}
		return o.Commits.Dirty(paths)
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return nil, err
	}
	paths := []string{ProgressFile}
	for _, made := range approvalPhases {
		path := PrototypeDir
		if made != PhasePrototype {
			path = ReviewFiles(o.Layout, made)[0]
		}
		if ok, err := prog.stillApproved(o.Layout, made); err != nil {
			return nil, err
		} else if ok || ph == made {
			paths = append(paths, path)
		}
	}
	// "Start again" and "Redo everything" delete the prototype.
	if has, err := HasPrototype(o.Layout); err != nil {
		return nil, err
	} else if !has && ph != PhasePrototype {
		paths = append(paths, PrototypeDir)
	}
	if ok, err := prog.descriptionApproved(o.Layout); err != nil {
		return nil, err
	} else if ok {
		paths = append(paths, ProductFile)
	}
	// An approval removes the chat about its step. While the file still holds
	// messages about the other one, only "Commit and stop" commits it.
	moved := []string{ChatFile}
	if ph != PhaseDiagram {
		moved = append(moved, o.Layout.DiagramFile()) // "Redo everything" deletes it
	} else {
		moved = append(moved, LegacyDiagramFile)
	}
	// A file that was deleted, or moved from its old place, is committed together
	// with its removal there.
	for _, p := range moved {
		if _, err := os.Lstat(o.Layout.Abs(p)); errors.Is(err, os.ErrNotExist) {
			paths = append(paths, p)
		} else if err != nil {
			return nil, fmt.Errorf("check %s: %w", p, err)
		}
	}
	return o.Commits.Dirty(paths)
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
	files := []string{ProductFile, ProgressFile, o.Layout.ContextFile()}
	if ph != PhaseContext {
		files = append(files, o.Layout.DiagramFile())
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return failed(err)
	}
	var found []string
	if ok, err := prog.stillApproved(o.Layout, PhasePrototype); err != nil {
		return failed(err)
	} else if ok || ph == PhasePrototype {
		if found, err = walkFiles(o.Layout.Abs(PrototypeDir)); err != nil {
			return failed(err)
		}
	}
	for _, f := range found {
		rel, err := filepath.Rel(o.Layout.Root, f)
		if err != nil {
			return failed(err)
		}
		if rel = filepath.ToSlash(rel); !isSystemFile(strings.TrimPrefix(rel, PrototypeDir+"/")) {
			files = append(files, rel)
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
// approval removes the chat, unless the other step has messages in it.
func filesToApprove(o Options, ph Phase) ([]string, error) {
	files, err := phaseFiles(o, ph)
	if err != nil {
		return nil, fmt.Errorf("list the %s files to commit: %w", ph, err)
	}
	if ph != PhaseDescription && !slices.Contains(files, ProgressFile) {
		files = append(files, ProgressFile)
	}
	if ph != PhaseDescription {
		if files, err = withApprovedChat(o, files, ph); err != nil {
			return nil, err
		}
	}
	slices.Sort(files)
	return files, nil
}

// withApprovedChat adds ChatFile to files when a commit has it and the approval
// of ph removes it, because it holds no messages about another step.
func withApprovedChat(o Options, files []string, ph Phase) ([]string, error) {
	if slices.Contains(files, ChatFile) {
		return files, nil
	}
	_, rest, err := chatWithout(o.Layout, ph)
	if err != nil {
		return nil, err
	}
	if committed, err := o.Commits.Tracked(ChatFile); err != nil {
		return nil, fmt.Errorf("list the %s files to commit: %w", ph, err)
	} else if committed && rest == nil {
		files = append(files, ChatFile)
	}
	return files, nil
}

// unfinishedFiles lists the files "Commit and stop" commits at ph, sorted: the
// uncommitted ones of phaseFiles, and the chat about the step.
func unfinishedFiles(o Options, ph Phase) ([]string, error) {
	files, err := phaseFiles(o, ph)
	if err != nil {
		return nil, fmt.Errorf("list the unfinished %s files: %w", ph, err)
	}
	if ph != PhaseDescription && ph != PhasePrototype { // the user's own mockups, or a prototype from before the step was opened again
		if files, err = addDirty(o, files, PrototypeDir); err != nil {
			return nil, fmt.Errorf("list the unfinished %s files: %w", ph, err)
		}
	}
	if ph != PhaseDescription && !slices.Contains(files, ChatFile) {
		chat, err := o.Commits.Dirty([]string{ChatFile})
		if err != nil {
			return nil, fmt.Errorf("list the unfinished %s files: %w", ph, err)
		}
		files = append(files, chat...)
	}
	slices.Sort(files)
	return files, nil
}

// addDirty adds the uncommitted files under path that are not in files yet.
func addDirty(o Options, files []string, path string) ([]string, error) {
	more, err := o.Commits.Dirty([]string{path})
	for _, f := range more {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	return files, err
}

// commitUnfinished commits what "Commit and stop" was asked for, without an
// approval. problem says why it did not: the user stays at the checkpoint.
// shown is the list they saw. The chat is left out of the comparison, because
// it is written while it is shown.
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
	withoutChat := func(files []string) []string {
		return slices.DeleteFunc(slices.Clone(files), func(f string) bool { return f == ChatFile })
	}
	if !slices.Equal(withoutChat(files), withoutChat(shown)) {
		return failed(errors.New("the files changed while you were reviewing. Check them, then answer again"))
	}
	if ph != PhaseDescription && !slices.Contains(files, ChatFile) {
		exists, err := fileExists(o.Layout.Abs(ChatFile))
		if err != nil {
			return failed(err)
		}
		if tracked, err := o.Commits.Tracked(ChatFile); err != nil {
			return failed(err)
		} else if exists && !tracked {
			return failed(fmt.Errorf("git ignores %s, which holds your messages. Remove the rule that ignores it (`git check-ignore -v %s` shows it), then answer again", ChatFile, ChatFile))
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
	if len(files) == 0 { // the description was opened again and is as it was
		fmt.Fprintln(o.Stdout, "\nApproving commits nothing: the last commit has it as it is.")
		return nil, nil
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

// commitLeftOut commits that the user left out the full prototype. With
// --no-commit the end of the run names what is left to commit.
func commitLeftOut(o Options) error {
	if !o.commitsOnApproval() {
		return nil
	}
	files, err := o.Commits.Dirty([]string{ProgressFile})
	if err != nil || len(files) == 0 {
		return err
	}
	const message = "Kickoff: leave out the full prototype"
	id, err := o.Commits.Commit(files, message)
	if err != nil {
		return fmt.Errorf("commit that the full prototype is left out (fix the cause, then commit %s yourself): %w", ProgressFile, err)
	}
	fmt.Fprintf(o.Stdout, "Committed %s %q. It is not pushed: run `git push` when you want to share it.\n", id, message)
	return nil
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

// sayUncommitted names approved files that no commit holds, once no approval is
// left that would list and commit them.
func sayUncommitted(o Options, prog *Progress) error {
	if !o.commitsOnApproval() {
		return nil
	}
	files, err := useCaseFiles(o, prog, "")
	if err == nil && len(files) > 0 {
		fmt.Fprintf(o.Stdout, "Approved, but not committed yet. Commit these files yourself:\n%s", fileList(o.Layout, files))
	}
	return err
}

// LeftToCommit names the approved files the user still has to commit, a folder
// with many of them once. problem says which ones git ignores, so that a commit
// would miss them; "" for none.
func LeftToCommit(o Options) (files []string, problem string, err error) {
	if o.Commits == nil {
		return nil, "", nil
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return nil, "", err
	}
	if files, err = useCaseFiles(o, prog, ""); err != nil {
		return nil, "", err
	}
	ignored, err := ignoredFiles(o, PhaseDiagram)
	return fileLines(o.Layout, files), sayIgnored(ignored), err
}

// manyFiles is how many files of one folder are named before the folder gets
// a single line with its file count.
const manyFiles = 3

// fileLines names each file, and a folder with many files once, with its count.
func fileLines(l Layout, files []string) []string {
	folder := func(f string) string {
		for _, dir := range []string{PrototypeDir, l.UseCasesRel(), SystemTestDir} {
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
// has uncommitted changes or was opened again, the user approves it before
// anything is built on it. It returns stop=true when they want to edit it
// first. Without a terminal only a description given to this run (given) or
// --approve approves it; otherwise the run stops for the user to review it.
func approveDescription(ctx context.Context, o Options, prog *Progress, given bool, approveBudget *bool) (bool, error) {
	changed := "has changes you have not approved"
	if prog.DescriptionReopened {
		changed = "is open again"
	} else if o.Commits == nil {
		return false, nil
	} else {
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
	}
	o.showProgress(ctx, prog, PhaseDescription, true)
	if !o.canAsk() {
		if !given {
			if !*approveBudget {
				fmt.Fprintf(o.Stdout, "%s %s. Review it, then run `gh optivem kickoff --approve` to approve%s it.\n", ProductFile, changed, map[bool]string{true: " and commit"}[o.commitsOnApproval()])
				return true, nil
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
			return true, nil
		}
		if ok, err := stillListed(o, PhaseDescription, shown); err != nil {
			return false, err
		} else if !ok {
			continue
		}
		text, _, err := readDescription(o.Layout)
		if err != nil {
			return false, err
		}
		if err := ValidateDescription(text); err != nil { // edited meanwhile
			fmt.Fprintf(o.Stdout, "The description can't be approved: %v.\n", err)
			continue
		}
		return false, descriptionApprovedNow(o, prog)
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
	}
	if o.NoCommit || prog.DescriptionReopened {
		prog.DescriptionReopened = false
		if err := prog.Save(o.Layout); err != nil {
			return err
		}
	}
	return commitPhase(o, PhaseDescription)
}
