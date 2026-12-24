package kickoff

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// MockupsDir is the repo-relative folder of the mockups: the user's own
// (copied in by --mockups) and the ones the mockup phase generates and refines.
// Whether the phase is done comes from the stored approval, not from files
// here. It is committed with the repo, so a later `kickoff` run (feedback,
// --redo) still finds them without the flag; "mockups given" is derived from
// the folder, like every other fact about progress.
const MockupsDir = projectconfig.MockupsPath

// mockupsNone is the prompt value when the user supplied no mockups.
const mockupsNone = "(none)"

// mockupExts are the file types that count as a mockup the agents can read.
var mockupExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true,
	".html": true, ".htm": true,
}

// CaptureMockups validates the user's mockups folder and copies it to
// docs/mockups. The folder must hold at least one image or HTML file. The copy
// goes to a temporary sibling folder and is renamed into place, so docs/mockups
// is never partial. When docs/mockups already holds exactly the same files, it
// counts as already captured (a re-run of the same command); different content
// is refused: edit docs/mockups directly instead.
func CaptureMockups(l Layout, src string) error {
	if src == "" {
		return nil
	}
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("--mockups %s: %w", src, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("--mockups %s: not a directory (pass a folder of images or HTML files)", src)
	}
	var files []string
	found := false
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		files = append(files, p)
		if mockupExts[strings.ToLower(filepath.Ext(p))] {
			found = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read --mockups %s: %w", src, err)
	}
	if !found {
		return fmt.Errorf("--mockups %s holds no image (png, jpg, gif, webp, svg) or HTML file", src)
	}
	dst := l.Abs(MockupsDir)
	if _, err := os.Stat(dst); err == nil {
		same, err := sameFiles(src, files, dst)
		if err != nil {
			return fmt.Errorf("compare %s with --mockups %s: %w", MockupsDir, src, err)
		}
		if same {
			return nil
		}
		return fmt.Errorf("%s already exists with different content than --mockups %s: edit it directly, or remove it to capture again", MockupsDir, src)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check %s: %w", MockupsDir, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".mockups-tmp-")
	if err != nil {
		return err
	}
	for _, p := range files {
		rel, err := filepath.Rel(src, p)
		if err != nil {
			os.RemoveAll(tmp)
			return err
		}
		if err := copyFile(p, filepath.Join(tmp, rel)); err != nil {
			os.RemoveAll(tmp)
			return fmt.Errorf("copy mockup %s: %w", rel, err)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("move mockups into %s: %w", MockupsDir, err)
	}
	return nil
}

// sameFiles reports whether dst holds exactly the regular files of src
// (same relative paths, same bytes).
func sameFiles(src string, srcFiles []string, dst string) (bool, error) {
	have := map[string]bool{}
	err := filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Type().IsRegular() {
			rel, err := filepath.Rel(dst, p)
			if err != nil {
				return err
			}
			have[rel] = true
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if len(have) != len(srcFiles) {
		return false, nil
	}
	for _, p := range srcFiles {
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return false, err
		}
		if !have[rel] {
			return false, nil
		}
		a, err := os.ReadFile(p)
		if err != nil {
			return false, err
		}
		b, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil {
			return false, err
		}
		if !bytes.Equal(a, b) {
			return false, nil
		}
	}
	return true, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// mockupsVar is the "mockups" prompt value: the folder when it exists, else
// "(none)".
func mockupsVar(l Layout) string {
	if info, err := os.Stat(l.Abs(MockupsDir)); err == nil && info.IsDir() {
		return MockupsDir
	}
	return mockupsNone
}
