// Package fileset writes a set of files all-or-nothing, so a command that
// changes several files never leaves a repo half changed.
package fileset

import (
	"errors"
	"fmt"
	"os"
)

// File is one file to write. Before is its present content, put back when a
// later file of the set can't be written; nil for a new file.
type File struct {
	Path          string
	Before, After []byte
}

// Rename is os.Rename; tests replace it to fail partway.
var Rename = os.Rename

// Write writes all the files or none: every new content is first
// written next to its target, then the files are swapped in, and a failed swap
// puts the already swapped ones back.
func Write(files []File) (err error) {
	temps := make([]string, 0, len(files))
	defer func() {
		for _, tmp := range temps {
			if rmErr := os.Remove(tmp); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				err = errors.Join(err, rmErr)
			}
		}
	}()
	for _, f := range files {
		mode := os.FileMode(0o644)
		if f.Before != nil {
			info, err := os.Stat(f.Path)
			if err != nil {
				return fmt.Errorf("nothing was changed: %w", err)
			}
			mode = info.Mode().Perm()
		}
		tmp := f.Path + ".gh-optivem-tmp"
		temps = append(temps, tmp)
		if err := os.WriteFile(tmp, f.After, mode); err != nil {
			return fmt.Errorf("nothing was changed: can't write %s: %w", f.Path, err)
		}
	}
	for i, f := range files {
		if err := Rename(temps[i], f.Path); err != nil {
			err = fmt.Errorf("can't write %s: %w", f.Path, err)
			if undoErr := restoreFiles(files[:i]); undoErr != nil {
				return fmt.Errorf("%w; putting the files already written back failed too, check them with git:\n%w", err, undoErr)
			}
			return fmt.Errorf("nothing was changed: %w", err)
		}
	}
	return nil
}

func restoreFiles(files []File) error {
	var errs []error
	for _, f := range files {
		if f.Before == nil {
			errs = append(errs, os.Remove(f.Path))
			continue
		}
		errs = append(errs, os.WriteFile(f.Path, f.Before, 0o644))
	}
	return errors.Join(errs...)
}
