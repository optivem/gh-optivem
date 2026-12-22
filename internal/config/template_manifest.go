package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// templateManifestFile is the manifest at the root of the template repo
// (optivem/greeter) that lists the architectures and languages it ships.
// init validates --arch and every language against it instead of keeping
// its own lists (optivem/gh-optivem#427).
const templateManifestFile = "template.yaml"

// Architecture names init dispatches on. The supported set comes from the
// manifest; these name the shapes the scaffolder knows how to build.
const (
	ArchMonolith      = "monolith"
	ArchMultitier     = "multitier"
	ArchMicroservices = "microservices"
)

// frontendFrameworkLangs maps a frontend framework the manifest names (the
// template's frontend-<framework>/ directory token) to the language the
// scaffolded config records as frontend lang. A framework missing here makes
// the manifest fail to load: gh-optivem would not know which toolchain it needs.
var frontendFrameworkLangs = map[string]string{"react": projectconfig.LangTypescript}

// TemplateArch is one architecture entry of template.yaml: a single-tier
// architecture lists its languages; a two-tier one its backend languages and
// frontend frameworks.
type TemplateArch struct {
	Languages []string `yaml:"languages"`
	Backend   []string `yaml:"backend"`
	Frontend  []string `yaml:"frontend"`
}

// TemplateManifest is the parsed template.yaml.
type TemplateManifest struct {
	Architectures map[string]TemplateArch `yaml:"architectures"`
	TestLanguages []string                `yaml:"test-languages"`
	// Toolchains is nil when the template names no toolchain versions: init
	// works without them, `environment setup` and `verify` do not.
	Toolchains *TemplateToolchains `yaml:"toolchains"`
	// Source names the file the manifest was read from
	// (optivem/greeter@<ref>:template.yaml), for error messages.
	Source string `yaml:"-"`
}

// ParseTemplateManifest decodes and checks template.yaml. source names the
// file in every error. Unknown keys, an empty architecture list, an entry
// that is neither single-tier nor two-tier, an empty language list, a
// language with no toolchain check or a frontend framework with no known
// language, or a toolchains: block without all its versions are all errors: a
// manifest init cannot fully use fails loud. No toolchains: block is fine.
func ParseTemplateManifest(data []byte, source string) (*TemplateManifest, error) {
	var m TemplateManifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s is malformed: the file is empty", source)
		}
		return nil, fmt.Errorf("%s is malformed: %w", source, err)
	}
	m.Source = source
	if len(m.Architectures) == 0 {
		return nil, fmt.Errorf("%s is malformed: architectures: lists no architecture", source)
	}
	for _, name := range m.Archs() {
		a := m.Architectures[name]
		single := len(a.Languages) > 0
		twoTier := len(a.Backend) > 0 || len(a.Frontend) > 0
		switch {
		case single && twoTier:
			return nil, fmt.Errorf("%s is malformed: architectures.%s has both languages: and backend:/frontend:", source, name)
		case !single && !twoTier:
			return nil, fmt.Errorf("%s is malformed: architectures.%s lists no languages: (or backend: and frontend:)", source, name)
		case twoTier && (len(a.Backend) == 0 || len(a.Frontend) == 0):
			return nil, fmt.Errorf("%s is malformed: architectures.%s needs both backend: and frontend:", source, name)
		}
		if err := checkToolchainLangs(source, "architectures."+name+".languages", a.Languages); err != nil {
			return nil, err
		}
		if err := checkToolchainLangs(source, "architectures."+name+".backend", a.Backend); err != nil {
			return nil, err
		}
		for _, fw := range a.Frontend {
			if _, ok := frontendFrameworkLangs[fw]; !ok {
				return nil, fmt.Errorf("%s: architectures.%s.frontend names %q, a frontend framework this gh-optivem version cannot scaffold; update gh-optivem", source, name, fw)
			}
		}
	}
	if len(m.TestLanguages) == 0 {
		return nil, fmt.Errorf("%s is malformed: test-languages: lists no language", source)
	}
	if err := checkToolchainLangs(source, "test-languages", m.TestLanguages); err != nil {
		return nil, err
	}
	if m.Toolchains != nil {
		if err := m.Toolchains.check(source); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

func checkToolchainLangs(source, field string, langs []string) error {
	for _, l := range langs {
		if !IsValidLang(l) {
			return fmt.Errorf("%s: %s names %q, a language this gh-optivem version has no toolchain check for; update gh-optivem", source, field, l)
		}
	}
	return nil
}

// Archs returns the manifest's architecture names, sorted.
func (m *TemplateManifest) Archs() []string {
	out := make([]string, 0, len(m.Architectures))
	for a := range m.Architectures {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// IsSingleTier reports whether arch lists languages: (one system tier, like
// monolith) rather than backend: and frontend:.
func (m *TemplateManifest) IsSingleTier(arch string) bool {
	return len(m.Architectures[arch].Languages) > 0
}

// SystemLangs returns the languages of arch's system tier: languages: for a
// single-tier architecture, backend: for a two-tier one.
func (m *TemplateManifest) SystemLangs(arch string) []string {
	a := m.Architectures[arch]
	if len(a.Languages) > 0 {
		return a.Languages
	}
	return a.Backend
}

// FrontendFrameworks returns arch's frontend frameworks (the template's
// frontend-<framework>/ folder token) whose language is lang, in manifest
// order. More than one means the language alone cannot tell which one a
// project was scaffolded with.
func (m *TemplateManifest) FrontendFrameworks(arch, lang string) []string {
	var out []string
	for _, fw := range m.Architectures[arch].Frontend {
		if frontendFrameworkLangs[fw] == lang {
			out = append(out, fw)
		}
	}
	return out
}

// FrontendLangs returns the languages of arch's frontend frameworks, deduped.
func (m *TemplateManifest) FrontendLangs(arch string) []string {
	var out []string
	for _, fw := range m.Architectures[arch].Frontend {
		out = appendUnique(out, frontendFrameworkLangs[fw])
	}
	return out
}

// AllLangs returns every language the manifest names (system tiers and test
// languages), deduped and sorted: the per-language template names the
// scaffold flattens.
func (m *TemplateManifest) AllLangs() []string {
	var out []string
	for _, name := range m.Archs() {
		a := m.Architectures[name]
		for _, l := range append(append([]string{}, a.Languages...), a.Backend...) {
			out = appendUnique(out, l)
		}
	}
	for _, l := range m.TestLanguages {
		out = appendUnique(out, l)
	}
	sort.Strings(out)
	return out
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func inList(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// oneOf renders a list for an error message: 'a', 'b', or 'c'.
func oneOf(list []string) string {
	q := make([]string, len(list))
	for i, v := range list {
		q[i] = "'" + v + "'"
	}
	switch len(q) {
	case 0:
		return "(none)"
	case 1:
		return q[0]
	case 2:
		return q[0] + " or " + q[1]
	}
	return strings.Join(q[:len(q)-1], ", ") + ", or " + q[len(q)-1]
}

// checkIn returns "" when v is in allowed, else "must be one of ... (from <source>)".
func (m *TemplateManifest) checkIn(v string, allowed []string) string {
	if inList(allowed, v) {
		return ""
	}
	return "must be " + oneOf(allowed) + " (from " + m.Source + ")"
}

// ValidateArch checks --arch / interactive arch input against the
// architectures the template ships. Microservices is not offered here: it is
// declared directly in gh-optivem.yaml under system.backend-services: (its N
// service locations can't be expressed as a fixed flag family). Returns an
// error message or empty string if valid.
func (m *TemplateManifest) ValidateArch(arch string) string {
	if msg := m.checkIn(arch, m.Archs()); msg != "" {
		return msg + "; a microservices backend is declared directly in gh-optivem.yaml under system.backend-services:, not via init"
	}
	return ""
}

// ValidateSystemLang checks the monolith / backend language for arch.
func (m *TemplateManifest) ValidateSystemLang(arch, lang string) string {
	return m.checkIn(lang, m.SystemLangs(arch))
}

// ValidateFrontendLang checks the frontend language for arch.
func (m *TemplateManifest) ValidateFrontendLang(arch, lang string) string {
	return m.checkIn(lang, m.FrontendLangs(arch))
}

// ValidateTestLang checks the system-test language.
func (m *TemplateManifest) ValidateTestLang(lang string) string {
	return m.checkIn(lang, m.TestLanguages)
}

// FetchTemplateManifestFn returns the raw template.yaml of the template repo
// at ref with one GitHub API call. A seam: unit tests replace it (through
// SetTemplateManifestSource) so they never reach the network.
var FetchTemplateManifestFn = fetchTemplateManifest

// ResolveTemplateRefFn resolves --template-ref (empty: the baked-in pin, then the
// latest meta-v* release) to the ref init copies. A seam, like
// FetchTemplateManifestFn.
var ResolveTemplateRefFn = resolveTemplateRefErr

func fetchTemplateManifest(ref string) ([]byte, error) {
	return FetchTemplateFileFn(ref, templateManifestFile)
}

// FetchTemplateFileFn reads one repo-relative file of the template repo
// (optivem/greeter) at ref, e.g. its sample manifest for
// `gh optivem kickoff remove-sample`. A seam, like FetchTemplateManifestFn.
var FetchTemplateFileFn = fetchTemplateFile

// TemplateRepo is the template repo init copies (optivem/greeter).
func TemplateRepo() string { return templateRepo }

func fetchTemplateFile(ref, file string) ([]byte, error) {
	cmd := exec.Command("gh", "api", "-H", "Accept: application/vnd.github.raw",
		"repos/"+templateRepo+"/contents/"+file+"?ref="+url.QueryEscape(ref))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh api failed: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

var (
	manifestMu    sync.Mutex
	manifestCache = map[string]*TemplateManifest{}
)

// SetTemplateManifestSource replaces the fetch and ref-resolution seams and
// clears the cache; the returned func restores the previous ones. For tests.
func SetTemplateManifestSource(fetch func(ref string) ([]byte, error), resolve func(rawRef string) (string, error)) (restore func()) {
	manifestMu.Lock()
	defer manifestMu.Unlock()
	prevFetch, prevResolve := FetchTemplateManifestFn, ResolveTemplateRefFn
	FetchTemplateManifestFn, ResolveTemplateRefFn = fetch, resolve
	manifestCache = map[string]*TemplateManifest{}
	return func() {
		manifestMu.Lock()
		defer manifestMu.Unlock()
		FetchTemplateManifestFn, ResolveTemplateRefFn = prevFetch, prevResolve
		manifestCache = map[string]*TemplateManifest{}
	}
}

// LoadTemplateManifest resolves rawRef (--template-ref; may be empty) and reads
// template.yaml at the resolved ref. It returns the manifest and the resolved
// ref. A ref that cannot be resolved, an unreachable API, a missing file or a
// malformed one is an error naming optivem/greeter@<ref>:template.yaml; there
// is no fallback list. The manifest is cached per resolved ref, so the
// prompt and the validation after it share one call.
func LoadTemplateManifest(rawRef string) (*TemplateManifest, string, error) {
	manifestMu.Lock()
	defer manifestMu.Unlock()
	ref, err := ResolveTemplateRefFn(rawRef)
	if err != nil {
		return nil, "", fmt.Errorf("cannot resolve the %s ref to read %s: %w", templateRepo, templateManifestFile, err)
	}
	if m, ok := manifestCache[ref]; ok {
		return m, ref, nil
	}
	source := templateRepo + "@" + ref + ":" + templateManifestFile
	data, err := FetchTemplateManifestFn(ref)
	if err != nil {
		return nil, "", fmt.Errorf("cannot read %s (the architectures, languages and toolchain versions come from it): %w", source, err)
	}
	m, err := ParseTemplateManifest(data, source)
	if err != nil {
		return nil, "", err
	}
	manifestCache[ref] = m
	return m, ref, nil
}
