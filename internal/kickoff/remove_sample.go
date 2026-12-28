package kickoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// `gh optivem kickoff remove-sample` (optivem/gh-optivem#501) removes the
// greeting sample (UC-000) once the student's first own story is green. It is
// never automatic: the student may keep the sample as a reference.

// SampleAllowFile is greeter's list of the sample references that may stay
// after the removal, read at the same ref as the manifest.
const SampleAllowFile = "scripts/dry-run-sample-removal.allow"

// fetchSampleAllowList reads greeter's allow list at a ref; a seam.
var fetchSampleAllowList = func(ref string) ([]byte, error) {
	return config.FetchTemplateFileFn(ref, SampleAllowFile)
}

// runCompile runs `gh optivem compile` in root (the commit stage after the
// delete) and returns its combined output; a seam.
var runCompile = func(root string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate gh-optivem binary: %w", err)
	}
	cmd := exec.Command(exe, "compile")
	cmd.Dir = root
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return out.String(), err
}

// listRepoFiles lists root's tracked and untracked-but-not-ignored files,
// slash-form and repo-relative (build output and dependencies are left out,
// as greeter's own scripts do); a seam.
var listRepoFiles = func(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("list the repo's files (git ls-files): %w", err)
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// statConfig looks for a sibling clone's gh-optivem.yaml; a seam.
var statConfig = os.Stat

// SampleLayoutFor reads from the project config where `init` put greeter's
// files. frameworks lists the template's multitier frontend frameworks of a
// frontend language (config.TemplateManifest.FrontendFrameworks); it is only
// called for a multitier project. A layout it cannot tell for sure is an
// error, never a guess.
func SampleLayoutFor(cfg *projectconfig.Config, l Layout, frameworks func(lang string) ([]string, error)) (SampleLayout, error) {
	s := SampleLayout{
		UseCases:   l.UseCasesRel(),
		Arch:       cfg.System.Architecture,
		Multirepo:  cfg.RepoStrategy == projectconfig.RepoStrategyMultiRepo,
		TestLang:   cfg.SystemTest.Lang,
		SystemName: cfg.SystemName,
	}
	for _, r := range cfg.Repos() {
		if owner, _, ok := strings.Cut(r, "/"); ok && owner != "" {
			s.Owner = owner
			break
		}
	}
	if s.Owner == "" || s.SystemName == "" {
		return SampleLayout{}, fmt.Errorf("gh-optivem.yaml needs system-name and an owner/repo slug to find where init renamed the sample's folders")
	}
	switch s.Arch {
	case projectconfig.ArchMonolith:
		s.Lang = cfg.System.Lang
	case projectconfig.ArchMultitier:
		s.BackendLang = cfg.System.Backend.Lang
		fws, err := frameworks(cfg.System.Frontend.Lang)
		if err != nil {
			return SampleLayout{}, err
		}
		if len(fws) != 1 {
			return SampleLayout{}, fmt.Errorf("cannot tell the frontend framework of frontend lang %q from greeter's template.yaml (it lists %v); remove-sample needs exactly one", cfg.System.Frontend.Lang, fws)
		}
		s.FrontendFramework = fws[0]
	default:
		return SampleLayout{}, fmt.Errorf("remove-sample supports the monolith and multitier architectures, not %q", s.Arch)
	}
	return s, nil
}

// RemoveSampleOptions configures one removal.
type RemoveSampleOptions struct {
	Layout Layout
	Sample SampleLayout
	// TemplateRef is the greeter ref `init` recorded in gh-optivem.yaml
	// (template-ref); empty for a project scaffolded before it was recorded,
	// which falls back to the binary's pinned ref.
	TemplateRef string
	// Clones are a multirepo project's sibling clones (SampleClonesFor);
	// empty for a monorepo.
	Clones    []SampleClone
	Publisher Publisher
	Stdout    io.Writer
}

// SampleClone is a sibling clone of a multirepo project, listed under repos:
// in gh-optivem.yaml: its absolute root, and the sample repo it holds (the
// system, backend or frontend repo), or SampleRepoMain for a listed clone
// that holds none of the sample's mapped paths (its marked regions are still
// stripped).
type SampleClone struct {
	Repo SampleRepo
	Root string
}

// SampleClonesFor finds a multirepo project's sibling clones from the repos:
// list of its config, root being the folder of gh-optivem.yaml. Each listed
// clone must be there: a missing one is an error naming it, so the removal
// deletes nothing anywhere. A clone is matched to the system, backend or
// frontend repo by its folder name, the repo name of that tier's slug (the
// sibling-folder convention `config migrate` fills repos: with). A monorepo
// has no sibling clones.
func SampleClonesFor(cfg *projectconfig.Config, root string) ([]SampleClone, error) {
	if cfg.RepoStrategy != projectconfig.RepoStrategyMultiRepo {
		return nil, nil
	}
	if len(cfg.LocalRepos) == 0 {
		return nil, fmt.Errorf("gh-optivem.yaml has no repos: list, which remove-sample needs to find the multirepo project's sibling clones (run `gh optivem config migrate` to fill it); nothing was deleted")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve the project root %s: %w", root, err)
	}
	tiers := map[string]SampleRepo{}
	switch cfg.System.Architecture {
	case projectconfig.ArchMonolith:
		tiers[repoName(cfg.System.Repo)] = SampleRepoSystem
	case projectconfig.ArchMultitier:
		tiers[repoName(cfg.System.Backend.Repo)] = SampleRepoBackend
		tiers[repoName(cfg.System.Frontend.Repo)] = SampleRepoFrontend
	}
	delete(tiers, "")
	rootInfo, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("check the project root %s: %w", absRoot, err)
	}
	var clones []SampleClone
	var missing []string
	for _, e := range cfg.LocalRepos {
		abs := filepath.FromSlash(e.Path)
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(absRoot, abs)
		}
		abs = filepath.Clean(abs)
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			missing = append(missing, fmt.Sprintf("%s (%s)", e.Path, abs))
			continue
		}
		if os.SameFile(info, rootInfo) {
			continue
		}
		clones = append(clones, SampleClone{Repo: tiers[filepath.Base(abs)], Root: abs})
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("these clones listed under repos: in gh-optivem.yaml are not here, so nothing was deleted; clone them, then run remove-sample again:\n  %s", strings.Join(missing, "\n  "))
	}
	return clones, nil
}

// repoName is the name part of an owner/name slug.
func repoName(slug string) string {
	if i := strings.LastIndex(slug, "/"); i >= 0 {
		return slug[i+1:]
	}
	return slug
}

// OwnStoryGreen reports whether at least one kickoff story is done: in the
// done column of a markdown board, or closed as completed on GitHub (a story
// is closed when it reaches Done). One closed as not planned or as a duplicate
// was never built.
func OwnStoryGreen(ctx context.Context, p Publisher) (bool, error) {
	all, err := p.Existing(ctx)
	if err != nil {
		return false, fmt.Errorf("list the kickoff stories: %w", err)
	}
	open, err := p.Open(ctx)
	if err != nil {
		return false, fmt.Errorf("list the open kickoff stories: %w", err)
	}
	notDone := map[string]bool{}
	for _, c := range open {
		notDone[c.ID] = true
	}
	for _, c := range all {
		if !notDone[c.ID] && !c.Dropped {
			return true, nil
		}
	}
	return false, nil
}

// ErrNoStoryGreen is the guard's refusal: no kickoff story is done yet.
var ErrNoStoryGreen = errors.New("no kickoff story is Done yet: remove the greeting sample once your first own story is green (build one with `gh optivem implement`); until then the sample stays as a reference")

// RemoveSample removes the greeting sample: after the guard (an own story
// green) it reads greeter's manifest and allow list at the ref init recorded
// (or, without one, the binary's pinned ref, saying so), maps
// every manifest path to the layout `init` produced (in a multirepo project
// also to the sibling clones of o.Clones; a path in a repo with no clone stops
// it before anything is deleted), deletes them, strips every marked sample
// region in every repo, then per repo runs `gh optivem compile` and greps for
// leftover sample references (greet, UC-000) minus greeter's allow list. A
// red compile or a leftover is reported, naming its repo, and returned as an
// error; nothing is rolled back.
func RemoveSample(ctx context.Context, o RemoveSampleOptions) error {
	green, err := OwnStoryGreen(ctx, o.Publisher)
	if err != nil {
		return err
	}
	if !green {
		return ErrNoStoryGreen
	}
	ref, pinned, err := sampleTemplateRef(o.TemplateRef)
	if err != nil {
		return err
	}
	if pinned {
		fmt.Fprintf(o.Stdout, "gh-optivem.yaml records no template-ref (the %s ref init copied), so the sample is read at this gh-optivem's pinned ref %s, which may not match your scaffold.\n", config.TemplateRepo(), ref)
	}
	paths, source, err := loadSampleManifestAt(ref)
	if err != nil {
		return err
	}
	allowSource := config.TemplateRepo() + "@" + ref + ":" + SampleAllowFile
	allowData, err := fetchSampleAllowList(ref)
	if err != nil {
		return fmt.Errorf("cannot read %s (the sample references that may stay): %w", allowSource, err)
	}
	allow, err := ParseSampleAllowList(allowData, allowSource)
	if err != nil {
		return err
	}

	repos := []*sampleRepoWork{{root: o.Layout.Root}}
	byRepo := map[SampleRepo]*sampleRepoWork{SampleRepoMain: repos[0]}
	for _, c := range o.Clones {
		w := &sampleRepoWork{root: c.Root}
		repos = append(repos, w)
		if c.Repo != SampleRepoMain {
			byRepo[c.Repo] = w
		}
	}
	if len(repos) > 1 {
		for _, w := range repos {
			w.name = filepath.Base(w.root)
		}
	}

	var unplaced []string
	for _, p := range paths {
		for _, t := range o.Sample.Map(p) {
			w, ok := byRepo[t.Repo]
			if !ok {
				unplaced = append(unplaced, fmt.Sprintf("%s (%s repo)", t.Path, t.Repo))
				continue
			}
			w.targets = append(w.targets, t.Path)
		}
	}
	if len(unplaced) > 0 {
		return fmt.Errorf("the sample also lives in a multirepo project's other repos, and no clone listed under repos: in gh-optivem.yaml holds them, so nothing was deleted (add their clones to repos:; `gh optivem config migrate` fills it). Paths in the other repos:\n  %s", strings.Join(unplaced, "\n  "))
	}

	// Every delete must stay inside its repo: check them all before
	// anything is deleted.
	for _, w := range repos {
		for _, rel := range w.targets {
			if err := checkInsideRoot(w.root, rel); err != nil {
				return fmt.Errorf("%s%w; nothing was deleted", w.prefix(), err)
			}
		}
	}

	// Strip in memory first: a broken marker pair in any repo stops the
	// removal before anything is deleted.
	for _, w := range repos {
		if err := w.planStrips(); err != nil {
			return err
		}
	}

	for _, w := range repos {
		if err := w.apply(); err != nil {
			return err
		}
	}
	for _, w := range repos {
		fmt.Fprintf(o.Stdout, "%sDeleted %d of the %d sample path(s) listed in %s (the rest were already gone).\n", w.prefix(), w.deleted, len(w.targets), source)
		fmt.Fprintf(o.Stdout, "%sStripped %d marked sample region(s) in %d file(s).\n", w.prefix(), w.regions, len(w.strips))
	}

	var problems []string
	leftoverCount := 0
	for i, w := range repos {
		// A sibling clone without its own gh-optivem.yaml has no commit
		// stage gh optivem can run.
		compile := true
		if i > 0 {
			_, err := statConfig(filepath.Join(w.root, projectconfig.Path))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				fmt.Fprintf(o.Stdout, "%sNo %s here, so the commit stage is not run in this repo.\n", w.prefix(), projectconfig.Path)
				compile = false
			case err != nil:
				fmt.Fprintf(o.Stdout, "%sCannot read %s, so the commit stage was not run in this repo: %v\n", w.prefix(), projectconfig.Path, err)
				problems = append(problems, fmt.Sprintf("%s in %s cannot be read (%v), so its commit stage was not run", projectconfig.Path, w.name, err))
				compile = false
			}
		}
		if compile {
			fmt.Fprintf(o.Stdout, "%sRunning the commit stage: gh optivem compile ...\n", w.prefix())
			compileOut, compileErr := runCompile(w.root)
			if compileErr != nil {
				fmt.Fprintf(o.Stdout, "%sThe commit stage is red after the removal (%v):\n%s\n", w.prefix(), compileErr, strings.TrimSpace(compileOut))
				in := ""
				if w.name != "" {
					in = " in " + w.name
				}
				problems = append(problems, "the commit stage (gh optivem compile) is red"+in+": fix the failing files above")
			} else {
				fmt.Fprintf(o.Stdout, "%sThe commit stage is green.\n", w.prefix())
			}
		}
		leftovers, err := sampleLeftovers(Layout{Root: w.root}, allow)
		if err != nil {
			return err
		}
		if len(leftovers) > 0 {
			fmt.Fprintf(o.Stdout, "%s%d line(s) still reference the sample (greet, UC-000):\n", w.prefix(), len(leftovers))
			for _, l := range leftovers {
				fmt.Fprintln(o.Stdout, "  "+w.path(l))
			}
			leftoverCount += len(leftovers)
		}
	}
	if leftoverCount > 0 {
		problems = append(problems, fmt.Sprintf("%d leftover sample reference(s) listed above", leftoverCount))
	}
	if len(problems) > 0 {
		return fmt.Errorf("the greeting sample was removed, but %s; nothing was rolled back", strings.Join(problems, ", and "))
	}
	fmt.Fprintln(o.Stdout, "The greeting sample is removed. Review the changes and commit them.")
	return nil
}

// sampleRepoWork is the removal's work in one repo: the sample paths to
// delete and the files whose marked regions are stripped.
type sampleRepoWork struct {
	// name is the clone's folder name in a multirepo project, "" otherwise.
	name    string
	root    string
	targets []string
	strips  []strippedFile
	regions int
	deleted int
}

type strippedFile struct {
	rel     string
	content string
}

// prefix starts an output line about this repo: its name in a multirepo
// project, nothing otherwise.
func (w *sampleRepoWork) prefix() string {
	if w.name == "" {
		return ""
	}
	return w.name + ": "
}

// path names a repo-relative file: under the clone's folder name in a
// multirepo project.
func (w *sampleRepoWork) path(rel string) string {
	if w.name == "" {
		return rel
	}
	return w.name + "/" + rel
}

// planStrips strips every marked sample region of the repo's files in
// memory; a broken marker pair is an error, and nothing is written.
func (w *sampleRepoWork) planStrips() error {
	l := Layout{Root: w.root}
	files, err := listRepoFiles(w.root)
	if err != nil {
		return err
	}
	for _, rel := range files {
		data, ok, err := readText(l.Abs(rel))
		if err != nil {
			return err
		}
		if !ok || !strings.Contains(data, sampleToken+":") {
			continue
		}
		out, n, err := StripSampleRegions(data)
		if err != nil {
			return fmt.Errorf("%s: %w; nothing was deleted", w.path(rel), err)
		}
		// A file the delete removes is not stripped: writing it back would
		// re-create a deleted sample file.
		if n > 0 && !underAny(rel, w.targets) {
			w.strips = append(w.strips, strippedFile{rel, out})
			w.regions += n
		}
	}
	return nil
}

// apply deletes the repo's sample paths and writes its stripped files.
func (w *sampleRepoWork) apply() error {
	l := Layout{Root: w.root}
	for _, rel := range w.targets {
		abs := l.Abs(rel)
		if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return fmt.Errorf("check %s: %w", w.path(rel), err)
		}
		if err := os.RemoveAll(abs); err != nil {
			return fmt.Errorf("delete %s: %w", w.path(rel), err)
		}
		w.deleted++
	}
	for _, s := range w.strips {
		if err := os.WriteFile(l.Abs(s.rel), []byte(s.content), 0o644); err != nil {
			return fmt.Errorf("strip the sample regions of %s: %w", w.path(s.rel), err)
		}
	}
	return nil
}

// underAny reports whether rel is one of the targets or lies under one.
func underAny(rel string, targets []string) bool {
	for _, t := range targets {
		if rel == t || strings.HasPrefix(rel, t+"/") {
			return true
		}
	}
	return false
}

// checkInsideRoot refuses a delete target that would leave the project root:
// a path that resolves outside it (or to the root itself), one with a
// backslash or a colon, and one whose own entry or any parent folder below
// the root is a symlink (os.RemoveAll would follow a symlinked parent).
func checkInsideRoot(root, rel string) error {
	if rel == "" || strings.ContainsAny(rel, `\:`) {
		return fmt.Errorf("refusing to delete %q: not a plain repo-relative path", rel)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve the project root %s: %w", root, err)
	}
	abs := filepath.Join(absRoot, filepath.FromSlash(rel))
	r, err := filepath.Rel(absRoot, abs)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return fmt.Errorf("refusing to delete %q: it resolves outside the project root %s", rel, absRoot)
	}
	cur := absRoot
	for _, part := range strings.Split(r, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check %s: %w", cur, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing to delete %q: %s is a symlink", rel, cur)
		}
	}
	return nil
}

// loadSampleManifestAt reads and parses greeter's manifest at ref.
func loadSampleManifestAt(ref string) ([]string, string, error) {
	source := config.TemplateRepo() + "@" + ref + ":" + SampleManifestFile
	data, err := fetchSampleManifest(ref)
	if err != nil {
		return nil, "", fmt.Errorf("cannot read %s (the list of the greeting sample's files): %w", source, err)
	}
	paths, err := ParseSampleManifest(data, source)
	if err != nil {
		return nil, "", err
	}
	return paths, source, nil
}

// readText reads a file; ok is false for a missing file, a directory or a
// binary file (a NUL byte).
func readText(p string) (string, bool, error) {
	info, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("stat %s: %w", p, err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", p, err)
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false, nil
	}
	return string(data), true, nil
}

// SampleAllowList is greeter's list of the sample references that may stay.
type SampleAllowList struct {
	// Paths are whole files left out (bash globs on the repo-relative path,
	// * spans /).
	Paths []*regexp.Regexp
	// Texts are lowercase EREs erased from every line before the grep.
	Texts []*regexp.Regexp
}

// ParseSampleAllowList reads greeter's allow list: one `path <glob>` or
// `text <ERE>` rule per line, its reason after a `#`. An unknown rule or a bad
// pattern is an error naming the line.
func ParseSampleAllowList(data []byte, source string) (SampleAllowList, error) {
	var a SampleAllowList
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if j := strings.Index(line, "#"); j >= 0 {
			line = line[:j]
		}
		kind, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		value = strings.TrimSpace(value)
		if kind == "" {
			continue
		}
		var err error
		var re *regexp.Regexp
		switch {
		case kind == "path" && value != "":
			re, err = regexp.Compile("^" + globRegexp(value) + "$")
			a.Paths = append(a.Paths, re)
		case kind == "text" && value != "":
			re, err = regexp.Compile(value)
			a.Texts = append(a.Texts, re)
		default:
			return SampleAllowList{}, fmt.Errorf("%s:%d: want `path <glob>` or `text <ERE>`, got %q", source, i+1, strings.TrimSpace(line))
		}
		if err != nil {
			return SampleAllowList{}, fmt.Errorf("%s:%d: %w", source, i+1, err)
		}
	}
	return a, nil
}

// globRegexp turns a bash glob (* spans /) into a regexp.
func globRegexp(glob string) string {
	var b strings.Builder
	for _, r := range glob {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return b.String()
}

// sampleLeftovers greps the repo's files, case-insensitively, for greet and
// uc-000, after erasing the allowed texts and leaving out the allowed paths.
// Each hit is "file:line: text".
func sampleLeftovers(l Layout, allow SampleAllowList) ([]string, error) {
	files, err := listRepoFiles(l.Root)
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []string
	for _, rel := range files {
		if allowedPath(rel, allow) {
			continue
		}
		data, ok, err := readText(l.Abs(rel))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for i, line := range strings.Split(data, "\n") {
			low := strings.ToLower(line)
			for _, re := range allow.Texts {
				low = re.ReplaceAllString(low, "")
			}
			if strings.Contains(low, "greet") || strings.Contains(low, "uc-000") {
				out = append(out, fmt.Sprintf("%s:%d: %s", rel, i+1, strings.TrimSpace(strings.TrimSuffix(line, "\r"))))
			}
		}
	}
	return out, nil
}

func allowedPath(rel string, allow SampleAllowList) bool {
	for _, re := range allow.Paths {
		if re.MatchString(rel) {
			return true
		}
	}
	return false
}

// RemoveSampleHint is the one-line reminder of the removal command, printed
// by `kickoff --status` and at the end of `implement`; neither deletes
// anything.
const RemoveSampleHint = "Your first story is green: remove the greeting sample (UC-000) with `gh optivem kickoff remove-sample` once you no longer need it as a reference."

// SampleReminder returns RemoveSampleHint while the greeting sample is still
// there (its UC-000 use case folder) and at least one own story is green, and
// "" otherwise. The tracker is asked only while the sample is there.
func SampleReminder(ctx context.Context, l Layout, p Publisher) (string, error) {
	there, err := HasGreetingSample(l)
	if err != nil || !there {
		return "", err
	}
	green, err := OwnStoryGreen(ctx, p)
	if err != nil || !green {
		return "", err
	}
	return RemoveSampleHint, nil
}

// HasGreetingSample reports whether the greeting sample is still there: its
// renumbered UC-000 use case folder.
func HasGreetingSample(l Layout) (bool, error) {
	_, err := os.Stat(l.Abs(path.Join(l.UseCasesRel(), renumberedSampleFolder)))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check the greeting sample: %w", err)
	}
	return true, nil
}
