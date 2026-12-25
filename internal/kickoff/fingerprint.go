package kickoff

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Fingerprint returns the approval fingerprint of the content ph produces:
// the system context file, the prototype directory or the use case diagram file. It is a SHA-256 over the sorted repo-relative paths and file
// contents, with line endings normalised so a checkout with autocrlf does not
// invalidate an approval.
func Fingerprint(l Layout, ph Phase) (string, error) {
	var files []string
	switch ph {
	case PhasePrototype:
		walked, err := walkFiles(l.Abs(PrototypeDir))
		if err != nil {
			return "", err
		}
		files = walked
	case PhaseContext, PhaseDiagram:
		file := l.Abs(ReviewFiles(l, ph)[0])
		if _, err := os.Stat(file); err == nil {
			files = []string{file}
		}
	default:
		return "", fmt.Errorf("phase %s has no approval fingerprint", ph)
	}
	if len(files) == 0 {
		return "", fmt.Errorf("nothing to fingerprint for phase %s", ph)
	}
	fp, err := hashFiles(l, files)
	if err != nil {
		return "", fmt.Errorf("fingerprint %s: %w", ph, err)
	}
	return fp, nil
}

// legacyUseCasesFingerprint is the fingerprint an earlier kickoff recorded for
// its one approval over all use cases: every .md file in their folder but the
// diagram and the system context.
func legacyUseCasesFingerprint(l Layout) (string, error) {
	files, err := filepath.Glob(filepath.Join(l.Abs(l.UseCasesRel()), "*.md"))
	if err != nil {
		return "", err
	}
	return hashFiles(l, slices.DeleteFunc(files, func(f string) bool {
		return filepath.Clean(f) == filepath.Clean(l.Abs(l.DiagramFile())) || filepath.Clean(f) == filepath.Clean(l.Abs(l.ContextFile()))
	}))
}

// hashFiles hashes the repo-relative names and the contents (line endings
// normalised) of the given absolute paths.
func hashFiles(l Layout, files []string) (string, error) {
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(l.Root, f)
		if err != nil {
			return "", err
		}
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		h.Write([]byte(strings.ReplaceAll(string(data), "\r\n", "\n")))
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func walkFiles(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == dir {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}
