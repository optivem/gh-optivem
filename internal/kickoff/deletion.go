package kickoff

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
)

// deletion is what a yes deletes, as it was when the user saw the list.
type deletion struct {
	also   []string          // files besides the prototype and the chat
	files  []string          // the prototype
	others []string          // those of also that exist
	chat   bool              // there is a chat file
	state  map[string]string // per file its content and what git has of it

	committed, changed map[string]bool // by git, as committedPrototype returns them
}

// errDeletionChanged is why a deletion the user agreed to did not happen.
var errDeletionChanged = errors.New("the files changed after they were listed")

// readDeletion reads what there is to delete now.
func readDeletion(l Layout, also []string) (*deletion, error) {
	d := &deletion{also: also, state: map[string]string{}}
	found, err := walkFiles(l.Abs(PrototypeDir))
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		rel, err := filepath.Rel(l.Root, f)
		if err != nil {
			return nil, err
		}
		d.files = append(d.files, filepath.ToSlash(rel))
	}
	for _, f := range also {
		there, err := fileExists(l.Abs(f))
		if err != nil {
			return nil, err
		}
		if there {
			d.others = append(d.others, f)
		}
	}
	if d.chat, err = fileExists(l.Abs(ChatFile)); err != nil {
		return nil, err
	}
	all := append(append([]string{}, d.files...), d.others...)
	if d.chat {
		all = append(all, ChatFile)
	}
	if len(all) == 0 {
		return d, nil
	}
	for _, rel := range all {
		if d.state[rel], err = contentState(l.Abs(rel)); err != nil {
			return nil, fmt.Errorf("read %s before it is deleted: %w", rel, err)
		}
	}
	// Asked after the content was read, so an edit in between shows in the next
	// comparison.
	if d.committed, d.changed, err = committedPrototype(l.Root, d.others...); err != nil {
		return nil, err
	}
	for _, rel := range all {
		d.state[rel] += fmt.Sprintf(" committed %v changed %v", d.committed[rel], d.changed[rel])
	}
	return d, nil
}

func contentState(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "gone", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 { // only the link is deleted
		to, err := os.Readlink(path)
		return "link to " + to, err
	}
	data, err := os.ReadFile(path)
	return fmt.Sprintf("%x", sha256.Sum256(data)), err
}

// unchanged returns errDeletionChanged when there is something else to delete
// now than the user saw. A nil list was not asked about.
func (d *deletion) unchanged(l Layout) error {
	if d == nil {
		return nil
	}
	if err := RefuseLinkedPrototype(l); err != nil {
		return err
	}
	now, err := readDeletion(l, d.also)
	if err == nil && !maps.Equal(d.state, now.state) {
		err = errDeletionChanged
	}
	return err
}

// sayDeletionChanged comes before the question is asked again.
func sayDeletionChanged(o Options) {
	fmt.Fprintln(o.Stdout, "Nothing was deleted, because the files changed after they were listed. Check the new list, then answer again.")
}
