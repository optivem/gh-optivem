package spec

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// ExpandResultGlobs resolves glob patterns (with ** for any number of
// directories) relative to base, drops files matching an exclude pattern and
// returns a sorted, de-duplicated list.
func ExpandResultGlobs(base string, patterns, excludes []string) ([]string, error) {
	for _, p := range append(append([]string{}, patterns...), excludes...) {
		if _, err := path.Match(strings.ReplaceAll(p, "**", "*"), ""); err != nil {
			return nil, fmt.Errorf("spec.yaml: invalid glob %q: %w", p, err)
		}
	}
	var files []string
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if matchesAny(patterns, rel) && !matchesAny(excludes, rel) {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan %s for results: %w", base, err)
	}
	sort.Strings(files)
	return files, nil
}

func matchesAny(patterns []string, rel string) bool {
	segs := strings.Split(rel, "/")
	for _, p := range patterns {
		if globMatch(strings.Split(strings.TrimPrefix(filepath.ToSlash(p), "./"), "/"), segs) {
			return true
		}
	}
	return false
}

// globMatch matches slash-separated path segments; a "**" segment matches zero
// or more directories.
func globMatch(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if globMatch(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], segs[0])
	if err != nil || !ok {
		return false
	}
	return globMatch(pat[1:], segs[1:])
}
