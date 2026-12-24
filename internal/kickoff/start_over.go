package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// checkMockupFlags refuses flag combinations that contradict each other,
// before anything is read or changed.
func checkMockupFlags(o Options) error {
	switch {
	case o.FromScratch && o.Redo != PhaseMockup:
		return errors.New("--from-scratch starts the mockups again: use it as `gh optivem kickoff --redo mockup --from-scratch`")
	case o.Yes && !o.FromScratch:
		return errors.New("--yes only confirms the deletion of --from-scratch: use it with --redo mockup --from-scratch")
	case !o.MockupsAsIs:
		return nil
	case o.Mockups == "":
		return errors.New("--mockups-as-is needs --mockups <folder or .zip file>")
	case o.Feedback != "":
		return errors.New("--mockups-as-is runs no agent, so --feedback can't be used with it")
	case o.Redo != "" && !o.FromScratch:
		return errors.New("--mockups-as-is replaces the mockups: with --redo mockup, add --from-scratch")
	}
	return nil
}

// ownMockups is the user's answer about their own mockups: a checked copy of
// them ("" when they have none), and whether they are used as they are.
type ownMockups struct {
	staged string
	asIs   bool
}

// discard removes the copy when it was not moved into place.
func (m ownMockups) discard() error {
	if m.staged == "" {
		return nil
	}
	return os.RemoveAll(m.staged)
}

// askOwnMockups asks whether the user already has mockups, where they are and
// how to use them. A path that can't be used is reported and asked for again.
// It returns stop=true when the user gives no path. Without somebody to ask,
// the answer is that there are none.
func askOwnMockups(o Options) (m ownMockups, stop bool, err error) {
	if !o.canAsk() || o.Confirm == nil {
		return m, false, nil
	}
	fmt.Fprintln(o.Stdout)
	have, err := o.Confirm("Do you already have mockups of your own (images or HTML)?")
	if err != nil || !have {
		return m, false, err
	}
	for m.staged == "" {
		line, err := askMockupsPath(o)
		if err != nil {
			return m, false, err
		}
		if line == "" {
			return m, true, nil
		}
		if m.staged, err = stageMockups(o.Layout, typedPath(line)); err != nil {
			fmt.Fprintf(o.Stdout, "These mockups can't be used: %v\n", err)
		}
	}
	if o.Feedback != "" { // the feedback is for the agent, so it has to run
		return m, false, nil
	}
	m.asIs, err = o.Confirm("Use them exactly as they are? (n: an agent builds on them and adds what is missing)")
	if err != nil {
		return ownMockups{}, false, errors.Join(err, m.discard())
	}
	return m, false, nil
}

// typedPath turns a typed or dragged-in path into one the system can open: no
// shell removed the quotes or expanded the ~.
func typedPath(s string) string {
	if len(s) > 1 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		s = s[1 : len(s)-1]
	}
	if rest, ok := strings.CutPrefix(filepath.ToSlash(s), "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, filepath.FromSlash(rest))
		}
	}
	return s
}

// offerOwnMockups asks about the user's own mockups when the mockup step has
// none yet, and puts them in place.
func offerOwnMockups(o Options, prog *Progress) (stop bool, err error) {
	files, err := walkFiles(o.Layout.Abs(MockupsDir))
	if err != nil || len(files) > 0 {
		return false, err
	}
	m, stop, err := askOwnMockups(o)
	if err != nil {
		return false, err
	}
	if stop {
		fmt.Fprintln(o.Stdout, "Stopped. Re-run `gh optivem kickoff` to continue.")
		return true, checkpointYield(o, PhaseMockup)
	}
	if m.staged == "" {
		return false, nil
	}
	if err := installMockups(o.Layout, m.staged); err != nil {
		return false, errors.Join(err, m.discard())
	}
	fmt.Fprintf(o.Stdout, "Copied your mockups to %s/.\n", MockupsDir)
	return false, recordPlaced(o.Layout, prog, m.asIs)
}

// recordPlaced records that the user's mockups were put where there were none,
// ready for approval when they are used as they are.
func recordPlaced(l Layout, prog *Progress, asIs bool) error {
	if err := dropMockupSession(l); err != nil { // it knows other mockups
		return err
	}
	if err := dropMockupComments(l); err != nil { // they are about other mockups
		return err
	}
	next, err := prog.withNewMockups(l, asIs)
	if err != nil {
		return err
	}
	*prog = next
	return prog.Save(l)
}

// useAsIs records that the mockups are ready for approval without an agent.
func useAsIs(l Layout, prog *Progress, asIs bool) error {
	if !asIs || prog.MockupGenerated {
		return nil
	}
	prog.MockupGenerated = true
	return prog.Save(l)
}

// startOver replaces the mockups: it shows every file it will delete, asks,
// and asks about the user's own mockups. Nothing is changed before all of
// that is answered and the user's own mockups are checked.
func startOver(o Options, prog *Progress) (stop bool, err error) {
	if err := RefuseLinkedMockups(o.Layout); err != nil {
		return false, err
	}
	m := ownMockups{asIs: o.MockupsAsIs}
	if o.Mockups != "" {
		if m.staged, err = stageMockups(o.Layout, o.Mockups); err != nil {
			return false, fmt.Errorf("--mockups %w; nothing was deleted", err)
		}
	}
	defer func() { err = errors.Join(err, m.discard()) }()

	ok, err := confirmDeletion(o)
	if err != nil {
		return false, err
	}
	if ok && m.staged == "" {
		m, stop, err = askOwnMockups(o)
		if err != nil {
			return false, err
		}
	}
	if !ok || stop {
		fmt.Fprintln(o.Stdout, "Stopped. Nothing was deleted or changed.")
		return true, checkpointYield(o, PhaseMockup)
	}
	if err := replaceMockups(o, prog, m); err != nil {
		return false, err
	}
	fmt.Fprintln(o.Stdout, "Started the mockups again; later approvals need to be given again. Stories already created in the tracker are not changed.")
	return false, nil
}

// RefuseLinkedMockups makes sure deleting or serving docs/mockups can't reach
// files somewhere else.
func RefuseLinkedMockups(l Layout) error {
	for _, rel := range []string{filepath.ToSlash(filepath.Dir(MockupsDir)), MockupsDir} {
		info, err := os.Lstat(l.Abs(rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check %s: %w", rel, err)
		}
		if !info.IsDir() || info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return fmt.Errorf("%s is a link or not a folder: kickoff only deletes or shows files inside the repo's own %s", rel, MockupsDir)
		}
	}
	return nil
}

// confirmDeletion lists every file in docs/mockups and asks before they are
// deleted. Without a terminal only --yes answers it.
func confirmDeletion(o Options) (bool, error) {
	files, err := walkFiles(o.Layout.Abs(MockupsDir))
	if err != nil || len(files) == 0 {
		return err == nil, err
	}
	committed, changed, err := committedMockups(o.Layout.Root)
	if err != nil {
		return false, err
	}
	fmt.Fprintf(o.Stdout, "Starting again deletes every file in %s/:\n", MockupsDir)
	lost := 0
	for _, f := range files {
		rel, err := filepath.Rel(o.Layout.Root, f)
		if err != nil {
			return false, err
		}
		rel = filepath.ToSlash(rel)
		note := ""
		switch {
		case !committed[rel]:
			note = " (never committed to git, can't be restored)"
		case changed[rel]:
			note = " (has changes not committed to git, they can't be restored)"
		}
		if note != "" {
			lost++
		}
		fmt.Fprintf(o.Stdout, "  %s%s\n", rel, note)
	}
	switch {
	case o.Yes:
		return true, nil
	case !o.canAsk() || o.Confirm == nil:
		return false, errors.New("nothing was deleted: without a terminal, add --yes to confirm that these files are deleted")
	}
	question := fmt.Sprintf("Delete these files (%d)?", len(files))
	if lost > 0 {
		question = fmt.Sprintf("Delete these files (%d, of which %d can't be fully restored from git)?", len(files), lost)
	}
	return o.Confirm(question)
}

// committedMockups returns the files of docs/mockups in the last commit, and
// the ones that differ from it.
func committedMockups(root string) (committed, changed map[string]bool, err error) {
	g := GitCommitter{Root: root}
	list := func(args ...string) (map[string]bool, error) {
		out, err := g.git("", append(args, "--", MockupsDir)...)
		if err != nil {
			return nil, fmt.Errorf("check which mockups are committed: %w", err)
		}
		set := map[string]bool{}
		for _, f := range strings.Split(out, "\x00") {
			set[f] = true
		}
		return set, nil
	}
	if _, err := g.git("", "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 { // a repo without a commit
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if committed, err = list("ls-tree", "-r", "-z", "--name-only", "HEAD"); err != nil {
		return nil, nil, err
	}
	changed, err = list("diff", "--name-only", "-z", "--relative", "HEAD")
	return committed, changed, err
}

// draftsAside is the repo-relative folder old story drafts are moved to.
func draftsAside(now time.Time) string {
	return StoriesDraft + "-old-" + now.UTC().Format("20060102-150405.000")
}

// replaceMockups moves the old mockups aside, puts the user's own in their
// place, records that every later step has to run again, and only then deletes
// the old ones. A failure on the way puts everything back.
func replaceMockups(o Options, prog *Progress, m ownMockups) (err error) {
	l := o.Layout
	var undo []func() error
	defer func() {
		for i := len(undo) - 1; err != nil && i >= 0; i-- {
			if uerr := undo[i](); uerr != nil {
				err = errors.Join(err, fmt.Errorf("put it back: %w", uerr))
			}
		}
	}()
	move := func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("move %s (is a file in it open?): %w", from, err)
		}
		undo = append(undo, func() error { return os.Rename(to, from) })
		return nil
	}

	aside, err := mockupsTempDir(l, "old")
	if err != nil {
		return err
	}
	undo = append(undo, func() error { return os.Remove(aside) })
	if err := move(l.Abs(MockupsDir), filepath.Join(aside, "mockups")); err != nil {
		return err
	}
	if m.staged != "" {
		if err := move(m.staged, l.Abs(MockupsDir)); err != nil {
			return err
		}
	}
	// The next agent run begins a new session: the old one knows the old mockups.
	if err := move(l.Abs(MockupsSession), filepath.Join(aside, "session.json")); err != nil {
		return err
	}
	// The comments and replies are about the old mockups.
	for i, rel := range []string{MockupComments, MockupReplies} {
		if err := move(l.Abs(rel), filepath.Join(aside, fmt.Sprintf("comments-%d.json", i))); err != nil {
			return err
		}
	}
	// Story drafts made from the old use cases would be picked up as they are.
	if err := move(l.Abs(StoriesDraft), l.Abs(draftsAside(o.Now()))); err != nil {
		return err
	}

	next, err := prog.withNewMockups(l, m.staged != "" && m.asIs)
	if err != nil {
		return err
	}
	if err := next.Save(l); err != nil {
		return err
	}
	*prog = next
	undo = nil
	if err := os.RemoveAll(aside); err != nil {
		return fmt.Errorf("the mockups were started again, but the old ones are still in %s; delete that folder yourself: %w", aside, err)
	}
	return nil
}
