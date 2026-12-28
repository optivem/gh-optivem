package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/kernel/fileset"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// ConfigFile is the retired spec gate config at the repository root;
// MigrateDir moves its settings into the gh-optivem configs.
const ConfigFile = "spec.yaml"

// MigrateResult reports what MigrateDir changed.
type MigrateResult struct {
	// Updated lists the gh-optivem configs that got a spec: section.
	Updated []string
	// Removed lists the spec files moved and deleted (spec.yaml and the
	// per-language spec-<lang>.yaml files).
	Removed []string
}

// specFile is the spec: section as written by MigrateDir: the criteria settings only,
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

// MigrateDir moves the spec settings of dir into the gh-optivem configs: it
// merges spec.yaml and every per-language spec file (spec-<lang>.yaml), drops
// the retired results key, writes the result as a spec: section at the end of
// every config in dir (projectconfig.ConfigFiles) and deletes the spec files. A key spec.yaml
// sets wins; a key only per-language files set is taken from them: excludes,
// flags and waivers (by id) are combined, the strictest (highest) threshold is
// kept, and differing specDir or criteriaAtGreen values are an error, with
// nothing changed. With no per-language file, spec.yaml's text is moved as is
// (comments included) minus results; the configs keep their own text and
// comments. A config that already has a spec: section, or a dir with spec
// files and no gh-optivem*.yaml, is an error with nothing changed; so is a
// config that can't be written (the ones already written are put back). With no
// spec file left, nothing changes, so running it again is safe.
func MigrateDir(dir string) (MigrateResult, error) {
	var res MigrateResult
	mainFile := filepath.Join(dir, ConfigFile)
	base, baseText, err := readSpecFile(mainFile)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, err
	}
	langFiles := perLangSpecFiles(dir)
	if !exists && len(langFiles) == 0 {
		return res, nil
	}

	section := baseText
	if len(langFiles) > 0 {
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
		out, err := yaml.Marshal(merged)
		if err != nil {
			return res, err
		}
		section = string(out)
		if section == "{}\n" {
			section = ""
		}
	}
	if _, err := ParseConfig([]byte(section)); err != nil {
		return res, fmt.Errorf("merged spec settings are invalid: %w", err)
	}

	configs, err := projectconfig.ConfigFiles(dir)
	if err != nil {
		return res, err
	}
	if len(configs) == 0 {
		return res, fmt.Errorf("no gh-optivem*.yaml in %s to move the spec settings into; nothing changed", dir)
	}
	block := specSectionText(section)
	var updates []fileset.File
	for _, cf := range configs {
		data, err := os.ReadFile(cf)
		if err != nil {
			return res, err
		}
		if has, err := hasSpecSection(data); err != nil {
			return res, fmt.Errorf("parse %s: %w", cf, err)
		} else if has {
			return res, fmt.Errorf("%s already has a spec: section; remove it or the spec files first. Nothing changed", cf)
		}
		if block == "" {
			continue
		}
		text := string(data)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += block
		if _, err := ParseProjectConfig([]byte(text)); err != nil {
			return res, fmt.Errorf("%s with the spec: section is invalid: %w", cf, err)
		}
		updates = append(updates, fileset.File{Path: cf, Before: data, After: []byte(text)})
	}
	if err := fileset.Write(updates); err != nil {
		return res, err
	}
	for _, u := range updates {
		res.Updated = append(res.Updated, u.Path)
	}
	remove := langFiles
	if exists {
		remove = append([]string{mainFile}, langFiles...)
	}
	for _, f := range remove {
		if err := os.Remove(f); err != nil {
			return res, fmt.Errorf("remove %s: %w", f, err)
		}
		res.Removed = append(res.Removed, f)
	}
	return res, nil
}

// specSectionText indents the spec settings text under a top-level spec:
// key; "" when it holds no setting.
func specSectionText(settings string) string {
	if !hasSetting(settings) {
		return ""
	}
	var b strings.Builder
	b.WriteString("spec:\n")
	for _, line := range strings.Split(strings.TrimRight(settings, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			b.WriteString("\n")
			continue
		}
		b.WriteString("  " + line + "\n")
	}
	return b.String()
}

// hasSetting reports whether settings sets at least one key.
func hasSetting(settings string) bool {
	var m map[string]any
	if err := yaml.Unmarshal([]byte(settings), &m); err != nil {
		return false
	}
	return len(m) > 0
}

// hasSpecSection reports whether gh-optivem config content has a top-level
// spec: key.
func hasSpecSection(data []byte) (bool, error) {
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		return false, err
	}
	_, ok := m["spec"]
	return ok, nil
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
