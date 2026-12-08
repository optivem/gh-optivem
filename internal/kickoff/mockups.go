package kickoff

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MockupsDir is the repo-relative folder the user's own mockups are copied
// into. It is committed with the repo, so a later `kickoff` run (feedback,
// --redo) still finds them without the flag; "mockups given" is derived from
// the folder, like every other fact about progress.
const MockupsDir = "docs/mockups"

// mockupsNone is the prompt value when the user supplied no mockups.
const mockupsNone = "(none)"

// mockupExts are the file types that count as a mockup the agents can read.
var mockupExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true,
	".html": true, ".htm": true,
}

// CaptureMockups validates the user's mockups folder and copies it to
// docs/mockups. The folder must hold at least one image or HTML file. It
// refuses to overwrite an existing docs/mockups: edit that folder directly.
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
	dst := l.Abs(MockupsDir)
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists: edit it directly instead of passing --mockups again", MockupsDir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check %s: %w", MockupsDir, err)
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
	for _, p := range files {
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if err := copyFile(p, filepath.Join(dst, rel)); err != nil {
			return fmt.Errorf("copy mockup %s: %w", rel, err)
		}
	}
	return nil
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
