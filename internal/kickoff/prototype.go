package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// PrototypeDir is the repo-relative folder of the prototype: the user's own
// (copied in by --mockups) and the prototype the prototype phase generates and refines.
// Whether the phase is done comes from the stored approval, not from files
// here. It is committed with the repo, so a later `kickoff` run (feedback,
// --redo) still finds them without the flag; "mockups given" is derived from
// the folder, like every other fact about progress.
const PrototypeDir = projectconfig.PrototypePath

// prototypeNone is the prompt value when there is no prototype and the user supplied no mockups.
const prototypeNone = "(none)"

// mockupExts are the file types that count as a mockup the agents can read.
var mockupExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true,
	".html": true, ".htm": true,
}

// CaptureMockups checks the user's mockups (a folder or a .zip file) and copies
// them to docs/prototype. They must hold at least one image or HTML file. The
// copy goes to a temporary sibling folder and is renamed into place, so
// docs/prototype is never partial. When docs/prototype already holds exactly the
// same files, it counts as already captured (a re-run of the same command);
// different content is refused: edit docs/prototype directly or start over.
func CaptureMockups(l Layout, src string) error {
	_, err := captureMockups(l, src)
	return err
}

// captureMockups is CaptureMockups; placed is false when they were there
// already.
func captureMockups(l Layout, src string) (placed bool, err error) {
	if src == "" {
		return false, nil
	}
	staged, err := stageMockups(l, src, src)
	if err != nil {
		return false, fmt.Errorf("--mockups %w", err)
	}
	dst := l.Abs(PrototypeDir)
	if have, err := walkFiles(dst); err != nil {
		return false, errors.Join(fmt.Errorf("check %s: %w", PrototypeDir, err), os.RemoveAll(staged))
	} else if len(have) > 0 {
		same, err := sameFiles(staged, dst)
		if err != nil {
			err = fmt.Errorf("compare %s with --mockups %s: %w", PrototypeDir, src, err)
		} else if !same {
			err = fmt.Errorf("%s already exists with different content than --mockups %s: edit it directly, or replace it with `gh optivem kickoff --redo prototype --from-scratch --mockups ...`", PrototypeDir, src)
		}
		return false, errors.Join(err, os.RemoveAll(staged))
	}
	if err := installMockups(l, staged); err != nil {
		return false, errors.Join(err, os.RemoveAll(staged))
	}
	return true, nil
}

// HasPrototype reports whether docs/prototype holds a file, so that other mockups
// are only taken by starting over.
func HasPrototype(l Layout) (bool, error) {
	files, err := walkFiles(l.Abs(PrototypeDir))
	return len(files) > 0, err
}

// installMockups renames a staged copy to docs/prototype, which must not hold
// any file.
func installMockups(l Layout, staged string) error {
	dst := l.Abs(PrototypeDir)
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the empty %s: %w", PrototypeDir, err)
	}
	if err := os.Rename(staged, dst); err != nil {
		return fmt.Errorf("move prototype into %s: %w", PrototypeDir, err)
	}
	return nil
}

// sameFiles reports whether the mockups in a are the ones in b (same relative
// paths, same bytes), system files aside. A list of use cases that only b has
// was made from them.
func sameFiles(a, b string) (bool, error) {
	contents := func(dir string) (map[string]string, error) {
		files, err := folderFiles(dir)
		if err != nil {
			return nil, err
		}
		out := map[string]string{}
		for _, f := range files {
			data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.rel)))
			if err != nil {
				return nil, err
			}
			out[f.rel] = string(data)
		}
		return out, nil
	}
	x, err := contents(a)
	if err != nil {
		return false, err
	}
	y, err := contents(b)
	if list := path.Base(RoutesFile); x[list] == "" {
		delete(y, list)
	}
	return maps.Equal(x, y), err
}

// prototypeVar is the "prototype-dir" prompt value: the folder when it holds a
// file, else "(none)".
func prototypeVar(l Layout) string {
	if files, err := walkFiles(l.Abs(PrototypeDir)); err == nil && len(files) == 0 {
		return prototypeNone
	}
	return PrototypeDir
}
