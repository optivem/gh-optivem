package kickoff

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// phaseFiles lists the uncommitted files an approval of ph covers. Earlier
// approved phases are included, so a commit that failed is caught up by the
// next one. The description is only in its own: an edit made meanwhile has not
// been approved, and approveDescription asks about it.
func phaseFiles(o Options, ph Phase) ([]string, error) {
	if ph == PhaseDescription {
		return o.Commits.Dirty([]string{ProductFile})
	}
	paths := []string{ProgressFile, MockupsDir}
	moved := []string{LegacyPrototypeDir}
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
	// Other changed tests are the user's own work and stay out.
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

// commitPhase says what it is about to commit, then commits the approved
// output of ph. It does nothing without a Committer or without changes.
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
	message := fmt.Sprintf("Kickoff: approve %s", ph)
	fmt.Fprintf(o.Stdout, "Committing the approved %s: %s\n", ph, summarizeFiles(files))
	id, err := o.Commits.Commit(files, message)
	if err != nil {
		return fmt.Errorf("commit the approved %s (fix the cause, then commit these files yourself: %s): %w", ph, summarizeFiles(files), err)
	}
	fmt.Fprintf(o.Stdout, "Committed %s %q. It is not pushed: run `git push` when you want to share it.\n", id, message)
	return nil
}

// summarizeFiles names each file, or each folder with its file count.
func summarizeFiles(files []string) string {
	count := map[string]int{}
	var order []string
	for _, f := range files {
		key := f
		if strings.HasPrefix(f, MockupsDir+"/") {
			key = MockupsDir + "/"
		}
		if count[key] == 0 {
			order = append(order, key)
		}
		count[key]++
	}
	for i, k := range order {
		if strings.HasSuffix(k, "/") {
			order[i] = fmt.Sprintf("%s (%d files)", k, count[k])
		}
	}
	return strings.Join(order, ", ")
}

// approveDescription is the description's checkpoint: while docs/product.md
// has uncommitted changes, the user approves it before anything is built on
// it. It returns stop=true when they want to edit it first. Without a terminal
// only a description given to this run (given) or --approve approves it;
// otherwise the run stops for the user to review it.
func approveDescription(o Options, given bool, approveBudget *bool) (bool, error) {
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
	if !o.Interactive {
		if !given {
			if !*approveBudget {
				fmt.Fprintf(o.Stdout, "%s has changes you have not approved. Review it, then run `gh optivem kickoff --approve` to approve and commit it.\n", ProductFile)
				return true, checkpointYield(o, PhaseDescription)
			}
			*approveBudget = false
		}
		return false, commitPhase(o, PhaseDescription)
	}
	data, err := os.ReadFile(o.Layout.Abs(ProductFile))
	if err != nil {
		return false, fmt.Errorf("read %s: %w", ProductFile, err)
	}
	fmt.Fprintf(o.Stdout, "\nYour description (%s):\n\n%s\n\n", ProductFile, strings.TrimSpace(string(data)))
	for {
		fmt.Fprintf(o.Stdout, "Approve description? [y] approve and commit it, or press Enter to stop and edit %s: ", ProductFile)
		answer, err := readAnswer(o)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "y", "yes":
			return false, commitPhase(o, PhaseDescription)
		case "":
			fmt.Fprintf(o.Stdout, "Stopped. Edit %s, then re-run `gh optivem kickoff` to continue.\n", ProductFile)
			return true, checkpointYield(o, PhaseDescription)
		}
		fmt.Fprintln(o.Stdout, "Please answer y, or press Enter to stop.")
	}
}
