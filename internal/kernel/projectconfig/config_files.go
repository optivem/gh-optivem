package projectconfig

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// VariantGlob matches the variant configs of a repo (gh-optivem-<variant>.yaml).
// It matches ProgressPath too, so list the configs with VariantConfigFiles or
// ConfigFiles, never with this glob alone.
const VariantGlob = "gh-optivem-*.yaml"

// ProgressPath is kickoff's progress file at the repo root. It is named like a
// variant config but is none.
const ProgressPath = "gh-optivem-progress.yaml"

// VariantConfigFiles returns the variant configs in dir, sorted: every file
// matching VariantGlob except ProgressPath.
func VariantConfigFiles(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, VariantGlob))
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f string) bool { return filepath.Base(f) == ProgressPath })
	slices.Sort(files)
	return files, nil
}

// ConfigFiles returns every config in dir: gh-optivem.yaml first when it is
// there, then the variant configs.
func ConfigFiles(dir string) ([]string, error) {
	files, err := VariantConfigFiles(dir)
	if err != nil {
		return nil, err
	}
	def := filepath.Join(dir, Path)
	if _, err := os.Stat(def); err == nil {
		files = slices.Insert(files, 0, def)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return files, nil
}
