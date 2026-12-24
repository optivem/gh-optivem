package kickoff

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
)

// The greeting sample's removal (`gh optivem kickoff remove-sample`,
// optivem/gh-optivem#501) reads what belongs only to the sample from greeter
// itself (optivem/greeter#179), so greeter stays the one source of truth:
//
//   - its manifest (SampleManifestFile) lists the sample's whole files and
//     folders, as greeter paths;
//   - its shared files mark every sample-only region with an
//     optivem-sample:begin / optivem-sample:end comment line.
//
// The manifest's greeter paths are mapped to the layout `init` produced
// (SampleLayout.Map); the marked regions survive init's copy unchanged, so
// they are stripped wherever they are (StripSampleRegions).

// SampleManifestFile is greeter's sample manifest, at its repo root.
const SampleManifestFile = "sample-manifest.yaml"

// sampleToken is the marker token of a sample-only region.
const sampleToken = "optivem-sample"

// fetchSampleManifest reads greeter's sample manifest at a ref; a seam.
var fetchSampleManifest = func(ref string) ([]byte, error) {
	return config.FetchTemplateFileFn(ref, SampleManifestFile)
}

// resolveTemplateRef resolves the greeter ref this binary's `init` pins; a
// seam.
var resolveTemplateRef = func() (string, error) { return config.ResolveTemplateRefFn("") }

// sampleTemplateRef returns the greeter ref to read the sample manifest and
// allow list at: the ref `init` recorded in gh-optivem.yaml (template-ref),
// else, for a project scaffolded before init recorded it, the ref this
// binary's `init` pins, with pinned true.
func sampleTemplateRef(recorded string) (ref string, pinned bool, err error) {
	if recorded != "" {
		return recorded, false, nil
	}
	ref, err = resolveTemplateRef()
	if err != nil {
		return "", true, fmt.Errorf("cannot resolve the %s ref to read %s: %w", config.TemplateRepo(), SampleManifestFile, err)
	}
	return ref, true, nil
}

// LoadSampleManifest reads greeter's sample manifest at the ref `init` pins
// and returns its paths and the file it read them from
// (optivem/greeter@<ref>:sample-manifest.yaml).
func LoadSampleManifest() ([]string, string, error) {
	ref, err := resolveTemplateRef()
	if err != nil {
		return nil, "", fmt.Errorf("cannot resolve the %s ref to read %s: %w", config.TemplateRepo(), SampleManifestFile, err)
	}
	return loadSampleManifestAt(ref)
}

var sampleManifestItemRe = regexp.MustCompile(`^\s+-\s+(\S(?:.*\S)?)\s*$`)

// ParseSampleManifest reads the manifest's `files:` list: one repo-relative
// greeter path per `- ` item (a folder may end in /, which is dropped), as
// greeter's own scripts read it. source names the file in every error. A
// manifest without a `files:` key or with no path, and an absolute or
// escaping path, are errors: a removal that cannot trust its list fails loud.
func ParseSampleManifest(data []byte, source string) ([]string, error) {
	var out []string
	inFiles := false
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if line == "files:" {
			inFiles = true
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inFiles = false
			continue
		}
		m := sampleManifestItemRe.FindStringSubmatch(line)
		if !inFiles || m == nil {
			continue
		}
		p := strings.TrimSuffix(m[1], "/")
		// A backslash or a colon would let a Windows path escape the repo
		// (a\..\..\x, C:x) past the slash-form checks.
		if p == "" || strings.ContainsAny(p, `\:`) || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
			return nil, fmt.Errorf("%s:%d: %q is not a clean repo-relative path", source, i+1, m[1])
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s is malformed: no `files:` list with at least one path", source)
	}
	return out, nil
}

// SampleRepo names the repo a mapped sample path lands in. With a monorepo
// every path lands in the main repo; with a multirepo the system code lands in
// its own repo, as `init` split it.
type SampleRepo string

const (
	// SampleRepoMain is the main repo (docs, system tests, and with a
	// monorepo everything).
	SampleRepoMain SampleRepo = ""
	// SampleRepoSystem is a multirepo monolith's system repo.
	SampleRepoSystem SampleRepo = "system"
	// SampleRepoBackend is a multirepo multitier's backend repo.
	SampleRepoBackend SampleRepo = "backend"
	// SampleRepoFrontend is a multirepo multitier's frontend repo.
	SampleRepoFrontend SampleRepo = "frontend"
)

// SampleTarget is a sample path in the layout `init` produced: the repo and
// the slash-form path inside it.
type SampleTarget struct {
	Repo SampleRepo
	Path string
}

// SampleLayout is what `init` chose that decides where greeter's files
// landed: the architecture and repo strategy, the languages, the use cases
// folder and the names that replaced greeter's MyCompany / MyGreeter
// placeholders in paths.
type SampleLayout struct {
	// UseCases is the repo-relative, slash-form use cases folder.
	UseCases string
	// Arch is "monolith" or "multitier".
	Arch string
	// Multirepo is true for the multirepo strategy.
	Multirepo bool
	// Lang is a monolith's system language.
	Lang string
	// BackendLang and FrontendFramework are a multitier's backend language
	// and frontend framework (greeter's frontend-<framework> folder, e.g.
	// react).
	BackendLang, FrontendFramework string
	// TestLang is the system tests' language.
	TestLang string
	// Owner is the GitHub owner and SystemName the system name `init` put in
	// place of greeter's company and system placeholders.
	Owner, SystemName string
}

// Map returns where a greeter path of the manifest landed, or nothing when
// `init` did not copy it (another language or architecture than the
// student's, or a part of greeter `init` leaves out):
//
//   - docs/use-cases/UC-001-greet-user → <use cases>/UC-000-greet-user (the
//     first use case written renumbers it, keyed on the sample's own name);
//   - system/db/migrations/… → db/migrations/… (with a multirepo also in the
//     system or backend repo, which `init` gives its own copy);
//   - system/monolith/<lang>/… → system/…;
//   - system/multitier/backend-<lang>/… → backend/…, frontend-<framework>/… →
//     frontend/…;
//   - system-test/<test lang>/… → system-test/….
//
// greeter's MyCompany / MyGreeter placeholders in the path are replaced by
// the owner's and the system name's casings, as `init` renamed them.
func (s SampleLayout) Map(p string) []SampleTarget {
	var out []SampleTarget
	add := func(repo SampleRepo, rel string) { out = append(out, SampleTarget{Repo: repo, Path: s.rename(rel)}) }
	under := func(prefix string) (string, bool) {
		if p == prefix {
			return "", true
		}
		rest, ok := strings.CutPrefix(p, prefix+"/")
		return rest, ok
	}
	join := func(dir, rest string) string {
		if rest == "" {
			return dir
		}
		return dir + "/" + rest
	}
	if rest, ok := under("docs/use-cases/" + greetingSampleFolder); ok {
		uc := s.UseCases
		if uc == "" {
			uc = UseCasesDir
		}
		add(SampleRepoMain, join(path.Join(uc, renumberedSampleFolder), rest))
		return out
	}
	if rest, ok := under("system/db/migrations"); ok {
		add(SampleRepoMain, join("db/migrations", rest))
		if s.Multirepo {
			repo := SampleRepoSystem
			if s.Arch == config.ArchMultitier {
				repo = SampleRepoBackend
			}
			add(repo, join("db/migrations", rest))
		}
		return out
	}
	if s.TestLang != "" {
		if rest, ok := under("system-test/" + s.TestLang); ok {
			add(SampleRepoMain, join(SystemTestDir, rest))
			return out
		}
	}
	switch s.Arch {
	case config.ArchMonolith:
		if rest, ok := under("system/monolith/" + s.Lang); ok && s.Lang != "" {
			add(s.repo(SampleRepoSystem), join("system", rest))
		}
	case config.ArchMultitier:
		if rest, ok := under("system/multitier/backend-" + s.BackendLang); ok && s.BackendLang != "" {
			add(s.repo(SampleRepoBackend), join("backend", rest))
		} else if rest, ok := under("system/multitier/frontend-" + s.FrontendFramework); ok && s.FrontendFramework != "" {
			add(s.repo(SampleRepoFrontend), join("frontend", rest))
		}
	}
	return out
}

func (s SampleLayout) repo(multi SampleRepo) SampleRepo {
	if s.Multirepo {
		return multi
	}
	return SampleRepoMain
}

// rename replaces greeter's company and system placeholders in a path, as
// `init` renamed folders and files (the six casings of each, see
// steps.ReplaceNamespaces / steps.ReplaceSystemName).
func (s SampleLayout) rename(p string) string {
	var pairs []string
	if s.Owner != "" {
		c := config.OwnerCasings(s.Owner)
		pairs = append(pairs, "MyCompany", c.Pascal, "myCompany", c.Camel, "my-company", c.Kebab, "mycompany", c.Lower, "my_company", c.Snake, "MY_COMPANY", c.Screaming)
	}
	if s.SystemName != "" {
		c := config.SystemCasings(s.SystemName)
		pairs = append(pairs, "MyGreeter", c.Pascal, "myGreeter", c.Camel, "my-greeter", c.Kebab, "mygreeter", c.Lower, "my_greeter", c.Snake, "MY_GREETER", c.Screaming)
	}
	if len(pairs) == 0 {
		return p
	}
	return strings.NewReplacer(pairs...).Replace(p)
}

// sampleMarkerRe matches a sample marker line, as greeter defines it
// (CONTRIBUTING.md, "Sample markers and manifest"): leading whitespace, the
// comment opener, the token, the closer of that opener, nothing else. The
// comment styles are //, # and -- (no closer), <!-- -->, /* */ and {/* */}.
var sampleMarkerRe = regexp.MustCompile(`^[ \t]*(?:(?://|#|--)[ \t]*` + sampleToken + `:(begin|end)[ \t]*|<!--[ \t]*` + sampleToken + `:(begin|end)[ \t]*-->|/\*[ \t]*` + sampleToken + `:(begin|end)[ \t]*\*/|\{/\*[ \t]*` + sampleToken + `:(begin|end)[ \t]*\*/\})[ \t]*\r?$`)

// StripSampleRegions deletes every marked sample region of a file's content:
// each line from a begin-marker line through its end-marker line, both
// included. It returns the content and the number of regions stripped. A
// begin inside a region, an end without a begin, and a region left open are
// errors (greeter's markers never nest), and the content is then returned
// unchanged. Line endings are kept as they are.
func StripSampleRegions(content string) (string, int, error) {
	var b strings.Builder
	regions, open := 0, 0
	lines := strings.SplitAfter(content, "\n")
	for i, line := range lines {
		m := sampleMarkerRe.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if m == nil {
			if open == 0 {
				b.WriteString(line)
			}
			continue
		}
		kind := m[1] + m[2] + m[3] + m[4]
		switch {
		case kind == "begin" && open > 0:
			return content, 0, fmt.Errorf("line %d: %s:begin inside the region opened at line %d (sample regions do not nest)", i+1, sampleToken, open)
		case kind == "begin":
			open = i + 1
		case open == 0:
			return content, 0, fmt.Errorf("line %d: %s:end without a begin", i+1, sampleToken)
		default:
			open = 0
			regions++
		}
	}
	if open > 0 {
		return content, 0, fmt.Errorf("line %d: %s:begin has no end", open, sampleToken)
	}
	return b.String(), regions, nil
}
