package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// checkMockupFlags refuses flag combinations that contradict each other,
// before anything is read or changed.
func checkMockupFlags(o Options) error {
	switch {
	case o.FromScratch && o.Redo != PhasePrototype:
		return errors.New("--from-scratch starts the prototype again: use it as `gh optivem kickoff --redo prototype --from-scratch`")
	case o.Yes && !o.FromScratch:
		return errors.New("--yes only confirms the deletion of --from-scratch: use it with --redo prototype --from-scratch")
	case !o.MockupsAsIs:
		return nil
	case o.Mockups == "":
		return errors.New("--mockups-as-is needs --mockups <folder or .zip file>")
	case o.Feedback != "":
		return errors.New("--mockups-as-is keeps your mockups as they are, so --feedback can't be used with it")
	case o.Redo != "" && !o.FromScratch:
		return errors.New("--mockups-as-is replaces the prototype: with --redo prototype, add --from-scratch")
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
	if errors.Is(err, ErrBack) {
		return m, true, nil
	}
	if err != nil || !have {
		return m, false, err
	}
	for m.staged == "" {
		src, err := askMockupsPath(o)
		if err != nil {
			return m, false, err
		}
		if src.Path == "" {
			return m, true, nil
		}
		m.staged, err = stageMockups(o.Layout, src.Path, src.name())
		if src.Done != nil {
			src.Done()
		}
		if err != nil {
			fmt.Fprintf(o.Stdout, "These mockups can't be used: %v\n", err)
		}
	}
	if o.Feedback != "" { // the feedback is for the agent, so it has to run
		return m, false, nil
	}
	m.asIs, err = o.Confirm("Use them exactly as they are? (n: an agent builds on them and adds what is missing)")
	if errors.Is(err, ErrBack) {
		return ownMockups{}, true, m.discard()
	}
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

// offerOwnMockups asks about the user's own mockups before the prototype is made,
// and puts them in place. It asks nothing when there are some. After a stop here
// nothing is made yet, so the next run asks whether to make a prototype again.
func offerOwnMockups(o Options, prog *Progress) (stop bool, err error) {
	files, err := walkFiles(o.Layout.Abs(PrototypeDir))
	if err != nil || len(files) > 0 {
		return false, err
	}
	m, stop, err := askOwnMockups(o)
	if err != nil {
		return false, err
	}
	if stop {
		prog.FullPrototype = nil
		fmt.Fprintln(o.Stdout, "Stopped. Re-run `gh optivem kickoff` to continue.")
		return true, prog.Save(o.Layout)
	}
	if m.staged == "" {
		return false, nil
	}
	if err := installMockups(o.Layout, m.staged); err != nil {
		return false, errors.Join(err, m.discard())
	}
	fmt.Fprintf(o.Stdout, "Copied your mockups to %s/.\n", PrototypeDir)
	return false, recordPlaced(o.Layout, prog, m.asIs)
}

// recordPlaced records that the user's mockups were put where there were none,
// ready for approval when they are used as they are.
func recordPlaced(l Layout, prog *Progress, asIs bool) error {
	if err := forgetRecognition(l); err != nil {
		return err
	}
	if err := dropPrototypeSession(l); err != nil { // it knows another prototype
		return err
	}
	if err := dropChat(l); err != nil { // they are about another prototype
		return err
	}
	next, err := prog.withNewPrototype(l, asIs)
	if err != nil {
		return err
	}
	*prog = next
	return prog.Save(l)
}

// useAsIs records that the prototype is ready for approval without an agent
// that changes it. Asking for it again also looks for the use cases again when
// the last search found none.
func useAsIs(l Layout, prog *Progress, asIs bool) error {
	if !asIs {
		return nil
	}
	if err := forgetRecognition(l); err != nil || prog.usedAsIs() {
		return err
	}
	full := true
	prog.FullPrototype, prog.PrototypeGenerated, prog.PrototypeByAgent = &full, true, false
	return prog.Save(l)
}

// startOver replaces the prototype: it shows every file it will delete, asks,
// and asks about the user's own mockups. Nothing is changed before all of
// that is answered and the user's own mockups are checked.
func startOver(o Options, prog *Progress) (stop bool, err error) {
	done, err := tryStartOver(o, prog)
	if err != nil || done {
		return false, err
	}
	fmt.Fprintln(o.Stdout, "Stopped. Nothing was deleted or changed.")
	return true, nil
}

// startOverHere is startOver at a checkpoint: done is false when the user went
// back. The flags were for the start of the run, so everything is asked.
func startOverHere(o Options, prog *Progress) (done bool, err error) {
	o.Mockups, o.MockupsAsIs, o.Yes, o.Feedback = "", false, false, ""
	done, err = tryStartOver(o, prog)
	switch {
	case err != nil:
		return false, err
	case !done:
		fmt.Fprintln(o.Stdout, "Nothing was deleted or changed.")
	case o.StartedOver != nil:
		o.StartedOver()
	}
	return done, nil
}

// tryStartOver does the work of startOver; done is false when the user decided
// against it.
func tryStartOver(o Options, prog *Progress) (done bool, err error) {
	o.at(PhasePrototype) // whichever step it was started from
	if err := RefuseLinkedPrototype(o.Layout); err != nil {
		return false, err
	}
	m := ownMockups{asIs: o.MockupsAsIs}
	defer func() { err = errors.Join(err, m.discard()) }()
	stage := func() (string, error) {
		staged, err := stageMockups(o.Layout, o.Mockups, o.Mockups)
		if err != nil {
			return "", fmt.Errorf("--mockups %w; nothing was deleted", err)
		}
		return staged, nil
	}
	// Bad mockups are refused before the question. The copy is not kept while
	// it is asked: Ctrl+C ends the process, and would leave the folder behind.
	if o.Mockups != "" {
		if m.staged, err = stage(); err != nil {
			return false, err
		}
		if err := m.discard(); err != nil {
			return false, err
		}
		m.staged = ""
	}

	for asked := false; ; asked = true { // the user's own mockups are asked about once
		seen, ok, err := confirmDeletion(o)
		if errors.Is(err, ErrBack) {
			ok, err = false, nil
		}
		if err != nil {
			return false, err
		}
		stop := false
		switch {
		case asked:
		case ok && o.Mockups != "":
			if m.staged, err = stage(); err != nil {
				return false, err
			}
		case ok:
			m, stop, err = askOwnMockups(o)
			if err != nil {
				return false, err
			}
		}
		if !ok || stop {
			return false, nil
		}
		err = replacePrototype(o, prog, m, false, seen)
		if err == nil {
			break
		}
		if !errors.Is(err, errDeletionChanged) {
			return false, err
		}
		sayDeletionChanged(o)
		o.Yes = false // it was for the first list
	}
	if err := forgetRecognition(o.Layout); err != nil {
		return false, fmt.Errorf("the prototype was started again, but %s can't be removed: %w", notRecognized, err)
	}
	fmt.Fprintln(o.Stdout, "Started the prototype again; it needs your approval again. Stories already created in the tracker are not changed.")
	return true, nil
}

// RefuseLinkedPrototype makes sure deleting or serving docs/prototype can't reach
// files somewhere else.
func RefuseLinkedPrototype(l Layout) error {
	for _, rel := range []string{filepath.ToSlash(filepath.Dir(PrototypeDir)), PrototypeDir} {
		info, err := os.Lstat(l.Abs(rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check %s: %w", rel, err)
		}
		if !info.IsDir() || info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return fmt.Errorf("%s is a link or not a folder: kickoff only deletes or shows files inside the repo's own %s", rel, PrototypeDir)
		}
	}
	return nil
}

// confirmDeletion lists every file in docs/prototype, those of also that exist and
// the file with the chat about them, and asks before they are deleted. Without a
// terminal only --yes answers it. seen is what the user was shown, nil when
// nobody is there to ask.
func confirmDeletion(o Options, also ...string) (seen *deletion, ok bool, err error) {
	d, err := readDeletion(o.Layout, also)
	if err != nil {
		return nil, false, err
	}
	asks := o.canAsk() && o.Confirm != nil
	if asks { // files can change while the user answers
		seen = d
	}
	files, others, chat := d.files, d.others, d.chat
	if len(files)+len(others) == 0 && !chat {
		return seen, true, nil
	}
	lost := 0
	list := func(rel string, notes ...string) {
		switch {
		case !d.committed[rel]:
			lost++
			notes = append(notes, "never committed to git, can't be restored")
		case d.changed[rel]:
			lost++
			notes = append(notes, "has changes not committed to git, they can't be restored")
		}
		note := ""
		if len(notes) > 0 {
			note = " (" + strings.Join(notes, "; ") + ")"
		}
		fmt.Fprintf(o.Stdout, "  %s%s\n", rel, note)
	}
	total := len(files) + len(others)
	if len(files) > 0 {
		fmt.Fprintf(o.Stdout, "Starting again deletes every file in %s/:\n", PrototypeDir)
	}
	for _, f := range files {
		list(f)
	}
	if len(others) > 0 {
		fmt.Fprintln(o.Stdout, "Starting again also deletes:")
	}
	for _, f := range others {
		list(f)
	}
	if chat {
		total++
		var notes []string
		if n, err := unsentMessages(o.Layout); err != nil {
			notes = append(notes, fmt.Sprintf("can't be read: %v", err))
		} else if n == 1 {
			notes = append(notes, "the agent did not work on 1 message")
		} else if n > 1 {
			notes = append(notes, fmt.Sprintf("the agent did not work on %d messages", n))
		}
		fmt.Fprintln(o.Stdout, "Starting again deletes your messages to the agent and its replies:")
		list(ChatFile, notes...)
	}
	switch {
	case o.Yes:
		return seen, true, nil
	case !asks:
		return nil, false, errors.New("nothing was deleted: without a terminal, add --yes to confirm that these files are deleted")
	}
	question := fmt.Sprintf("Delete these files (%d)?", total)
	if lost > 0 {
		question = fmt.Sprintf("Delete these files (%d, of which %d can't be fully restored from git)?", total, lost)
	}
	ok, err = o.Confirm(question)
	return seen, ok, err
}

// committedPrototype returns which files of docs/prototype, and whether the
// chat about them and the files of also, are in the last commit, and the ones that differ from it.
func committedPrototype(root string, also ...string) (committed, changed map[string]bool, err error) {
	g := GitCommitter{Root: root}
	list := func(args ...string) (map[string]bool, error) {
		out, err := g.git("", append(append(args, "--", PrototypeDir, ChatFile), also...)...)
		if err != nil {
			return nil, fmt.Errorf("check which prototype is committed: %w", err)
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

// replacePrototype moves the old prototype aside, puts the user's own in their
// place, records that it needs approval again, and only then deletes
// the old ones. With everything, the system context and the diagram go too and the description is
// open again. A failure on the way puts everything back. When there is something
// else to delete than the user has seen, it is errDeletionChanged.
func replacePrototype(o Options, prog *Progress, m ownMockups, everything bool, seen *deletion) (err error) {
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

	aside, err := prototypeTempDir(l, "old")
	if err != nil {
		return err
	}
	undo = append(undo, func() error { return os.Remove(aside) })
	if err := seen.unchanged(l); err != nil { // as late as possible
		return err
	}
	if err := move(l.Abs(PrototypeDir), filepath.Join(aside, "prototype")); err != nil {
		return err
	}
	if m.staged != "" {
		if err := move(m.staged, l.Abs(PrototypeDir)); err != nil {
			return err
		}
	}
	if everything {
		for i, rel := range []string{l.ContextFile(), l.DiagramFile()} {
			if err := move(l.Abs(rel), filepath.Join(aside, fmt.Sprintf("diagram-%d.md", i))); err != nil {
				return err
			}
		}
	}
	// The next agent run begins a new session: the old one knows the old prototype.
	if err := move(l.Abs(PrototypeSession), filepath.Join(aside, "session.json")); err != nil {
		return err
	}
	// The messages and replies are about the old prototype.
	for i, rel := range []string{ChatFile, AgentReplies} {
		if err := move(l.Abs(rel), filepath.Join(aside, fmt.Sprintf("chat-%d.json", i))); err != nil {
			return err
		}
	}

	next, err := prog.withNewPrototype(l, m.staged != "" && m.asIs)
	if err != nil {
		return err
	}
	if everything {
		next.Description, next.DescriptionReopened, next.FullPrototype = nil, true, nil
		next.Invalidate(PhaseContext)
	}
	if err := next.Save(l); err != nil {
		return err
	}
	*prog = next
	undo = nil
	if err := os.RemoveAll(aside); err != nil {
		return fmt.Errorf("the prototype was started again, but the deleted files are still in %s; delete that folder yourself: %w", aside, err)
	}
	return nil
}
