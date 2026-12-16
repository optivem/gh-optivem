package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"
)

// ConfigFile is the one spec gate config, at the repository root.
const ConfigFile = "spec.yaml"

// MigrateResult reports what MigrateDir changed.
type MigrateResult struct {
	// Wrote is true when spec.yaml was written (created or rewritten).
	Wrote bool
	// Removed lists the per-language spec files merged and deleted.
	Removed []string
}

// specFile is spec.yaml as written by MigrateDir: the criteria settings only,
// in this key order. Pointers and omitempty keep unset keys out.
type specFile struct {
	SpecDir         *string    `yaml:"specDir,omitempty"`
	Exclude         StringList `yaml:"exclude,omitempty"`
	Threshold       *float64   `yaml:"threshold,omitempty"`
	Flags           StringList `yaml:"flags,omitempty"`
	Waivers         []Waiver   `yaml:"waivers,omitempty"`
	CriteriaAtGreen string     `yaml:"criteriaAtGreen,omitempty"`
}

// perLangSpecFiles lists the per-language spec gate configs in dir
// (spec-java.yaml, spec-dotnet.yaml, spec-typescript.yaml), sorted.
func perLangSpecFiles(dir string) []string {
	var out []string
	for lang := range resultsGlobByLang {
		p := filepath.Join(dir, "spec-"+lang+".yaml")
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func readSpecFile(file string) (specFile, string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return specFile{}, "", err
	}
	text := StripResults(string(data))
	var f specFile
	dec := yaml.NewDecoder(bytes.NewReader([]byte(text)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return specFile{}, "", fmt.Errorf("parse %s: %w", file, err)
	}
	return f, text, nil
}

// MigrateDir moves dir to one spec.yaml with no results: it merges every
// per-language spec file (spec-<lang>.yaml) into spec.yaml, drops the results
// key (the results path is derived from gh-optivem.yaml) and deletes the
// per-language files. A key spec.yaml sets wins; a key only per-language files
// set is taken from them: excludes, flags and waivers (by id) are combined,
// the strictest (highest) threshold is kept, and differing specDir or
// criteriaAtGreen values are an error, with nothing changed. With no
// per-language file, spec.yaml keeps its text (comments included) minus
// results. Running it again changes nothing.
func MigrateDir(dir string) (MigrateResult, error) {
	var res MigrateResult
	mainFile := filepath.Join(dir, ConfigFile)
	base, baseText, err := readSpecFile(mainFile)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, err
	}
	langFiles := perLangSpecFiles(dir)

	var out []byte
	if len(langFiles) == 0 {
		if !exists {
			return res, nil
		}
		raw, rerr := os.ReadFile(mainFile)
		if rerr != nil {
			return res, rerr
		}
		if string(raw) == baseText {
			return res, nil
		}
		out = []byte(baseText)
	} else {
		merged := base
		for _, lf := range langFiles {
			f, _, err := readSpecFile(lf)
			if err != nil {
				return res, err
			}
			if merged, err = mergeSpec(merged, f, base, lf); err != nil {
				return res, err
			}
		}
		if out, err = yaml.Marshal(merged); err != nil {
			return res, err
		}
		if string(out) == "{}\n" {
			out = nil
		}
	}
	if _, err := ParseConfig(out); err != nil {
		return res, fmt.Errorf("merged %s is invalid: %w", ConfigFile, err)
	}
	if err := os.WriteFile(mainFile, out, 0o644); err != nil {
		return res, fmt.Errorf("write %s: %w", mainFile, err)
	}
	res.Wrote = true
	for _, lf := range langFiles {
		if err := os.Remove(lf); err != nil {
			return res, fmt.Errorf("remove %s: %w", lf, err)
		}
		res.Removed = append(res.Removed, lf)
	}
	return res, nil
}

// mergeSpec folds the per-language file f (named file) into merged. base is
// spec.yaml itself, whose keys always win.
func mergeSpec(merged, f, base specFile, file string) (specFile, error) {
	if base.SpecDir == nil && f.SpecDir != nil {
		if merged.SpecDir != nil && *merged.SpecDir != *f.SpecDir {
			return merged, fmt.Errorf("%s: specDir %q differs from %q in another spec file; set specDir in %s first", file, *f.SpecDir, *merged.SpecDir, ConfigFile)
		}
		merged.SpecDir = f.SpecDir
	}
	if base.Threshold == nil && f.Threshold != nil && (merged.Threshold == nil || *f.Threshold > *merged.Threshold) {
		merged.Threshold = f.Threshold
	}
	if base.CriteriaAtGreen == "" && f.CriteriaAtGreen != "" {
		if merged.CriteriaAtGreen != "" && merged.CriteriaAtGreen != f.CriteriaAtGreen {
			return merged, fmt.Errorf("%s: criteriaAtGreen %q differs from %q in another spec file; set criteriaAtGreen in %s first", file, f.CriteriaAtGreen, merged.CriteriaAtGreen, ConfigFile)
		}
		merged.CriteriaAtGreen = f.CriteriaAtGreen
	}
	merged.Exclude = union(merged.Exclude, f.Exclude)
	merged.Flags = union(merged.Flags, f.Flags)
	seen := map[string]bool{}
	for _, w := range merged.Waivers {
		seen[w.ID] = true
	}
	for _, w := range f.Waivers {
		if !seen[w.ID] {
			merged.Waivers = append(merged.Waivers, w)
			seen[w.ID] = true
		}
	}
	return merged, nil
}

func union(a, b StringList) StringList {
	out := append(StringList{}, a...)
	for _, v := range b {
		found := false
		for _, x := range out {
			if x == v {
				found = true
				break
			}
		}
		if !found {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
