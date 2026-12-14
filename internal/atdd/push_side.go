package atdd

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The side check (optivem/gh-optivem#292, #397), the CI layer of scope
// enforcement: the hook guards the agent's edits, check-phase-scope the step's
// commit, and this check each push to trunk, also catching work done outside
// the orchestrator. A story's test side and code side go to trunk as separate
// pushes (optivem/gh-optivem#392, #393): a test-side push changes only the
// test side and the use cases folder; a code-side push changes no test-side
// file except by deleting its story's disable annotation lines. Every path
// comes from the repo's gh-optivem config, never a hard-coded layout.

// Git runs git with args in the repo and returns its output.
type Git func(args ...string) ([]byte, error)

// ZeroSHA is the before commit of a push that created its branch.
const ZeroSHA = "0000000000000000000000000000000000000000"

// emptyTree is git's empty tree: what a new branch's push is compared to.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// TestSidePaths returns the repo-relative test-side folders from cfg: the
// system-test tier's own folder (when it is a subfolder of the repo), every
// system-test.paths: entry except the use cases and guidelines folders, and
// the external systems' stub and simulator folders. Sorted, cleaned, unique.
func TestSidePaths(cfg *projectconfig.Config) []string {
	set := map[string]bool{}
	add := func(p string) {
		p = cleanPath(p)
		if p == "" || p == "." || p == "/" {
			return
		}
		set[p] = true
	}
	if cfg == nil {
		return nil
	}
	add(cfg.SystemTest.Path)
	for key, p := range cfg.SystemTest.Paths {
		if key == projectconfig.UseCasesPathKey || key == projectconfig.GuidelinesPathKey {
			continue
		}
		add(p)
	}
	for key := range ExternalRegistryPathKeysInScope {
		if ps, ok := cfg.ExternalRegistryPaths(key); ok {
			for _, p := range ps {
				add(p)
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func cleanPath(p string) string {
	return path.Clean(strings.TrimPrefix(strings.TrimSpace(p), "./"))
}

// StoryCodeTestSideViolations returns the test-side files (TestSidePaths) a
// code-side change of story ticket, from base to head, changes other than by
// removing exactly the story's disable annotations
// (disabledtests.Enable by the reason string, never by judgement), each as
// "<file>:<line>: <what>": a file added or deleted, or changed any other way
// (the first line that differs). push-story-code runs it before its push
// (optivem/gh-optivem#393), `gh optivem push check-side` on each push
// (optivem/gh-optivem#397). base may be git's empty tree.
func StoryCodeTestSideViolations(cfg *projectconfig.Config, git Git, base, head, ticket string) ([]string, error) {
	side := TestSidePaths(cfg)
	if len(side) == 0 {
		return nil, fmt.Errorf("gh-optivem.yaml names no test-side path (system-test.path / system-test.paths:); the side check has nothing to check against")
	}
	out, err := git(append([]string{"diff", "--name-status", "--no-renames", "-z", base, head, "--"}, side...)...)
	if err != nil {
		return nil, fmt.Errorf("list the test-side files the story's commits change: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	reason := disabledtests.Reason(ticket)
	fields := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	var bad []string
	for i := 0; i+1 < len(fields); i += 2 {
		status, file := strings.TrimSpace(fields[i]), fields[i+1]
		switch {
		case strings.HasPrefix(status, "A"):
			bad = append(bad, file+":1: a new test-side file")
			continue
		case strings.HasPrefix(status, "D"):
			bad = append(bad, file+": a test-side file deleted")
			continue
		}
		old, err := git("show", base+":"+file)
		if err != nil {
			return nil, fmt.Errorf("read %s before the story's commits: %w", file, err)
		}
		now, err := git("show", head+":"+file)
		if err != nil {
			return nil, fmt.Errorf("read %s at the story's last commit: %w", file, err)
		}
		want := old
		if lang, ok := disabledtests.LangOf(file); ok {
			if want, _, err = disabledtests.Enable(lang, file, old, reason); err != nil {
				return nil, fmt.Errorf("find the disable annotations for %s in %s: %w", reason, file, err)
			}
		}
		if bytes.Equal(want, now) {
			continue
		}
		bad = append(bad, fmt.Sprintf("%s:%d: changed beyond removing the disable annotations for %s", file, firstDiffLine(want, now), reason))
	}
	return bad, nil
}

// firstDiffLine is the 1-based line of now where it first differs from want.
func firstDiffLine(want, now []byte) int {
	w := strings.Split(strings.ReplaceAll(string(want), "\r\n", "\n"), "\n")
	n := strings.Split(strings.ReplaceAll(string(now), "\r\n", "\n"), "\n")
	for i := range n {
		if i >= len(w) || w[i] != n[i] {
			return i + 1
		}
	}
	return len(n)
}

// issueMention is a bare `#N` in a commit message: not `owner/repo#N`, not
// `abc#N`.
var issueMention = regexp.MustCompile(`(?:^|[^A-Za-z0-9/_.-])#([0-9]+)`)

// PushSide is the verdict of CheckPushSide on a push that passes.
type PushSide struct {
	// Story is the story the push belongs to ("" when it names none).
	Story string
	// Side is "tests" or "code" ("" when no story is named).
	Side string
	// Changed counts the files the push changes.
	Changed int
}

// CheckPushSide checks the push before..after (GitHub's push event
// github.event.before / after; ZeroSHA before for a new branch, compared to
// the empty tree) against the side rules (optivem/gh-optivem#397):
//
//   - its story is the `#N` its commit messages name whose disable
//     annotation (the reason disabledtests.Reason(N), quoted) is in the test
//     side's history up to after: a story's tests go to trunk disabled
//     (optivem/gh-optivem#392). A push naming no story has nothing to check;
//     a push naming several stories fails, naming them: one story per push.
//   - a push changing only the test side and the use cases folder is the
//     story's test side: it stays on its side.
//   - any other push is the story's code side: every test-side file it
//     changes must be the old file with exactly the story's disable
//     annotations removed (StoryCodeTestSideViolations). So a push mixing a
//     new test with system code fails too.
//
// A git error is an error, never a pass.
func CheckPushSide(cfg *projectconfig.Config, git Git, before, after string) (PushSide, error) {
	before, after = strings.TrimSpace(before), strings.TrimSpace(after)
	if before == "" || after == "" {
		return PushSide{}, fmt.Errorf("the push's before and after commits are both required (GitHub's github.event.before / github.event.after)")
	}
	if strings.Trim(after, "0") == "" {
		return PushSide{}, fmt.Errorf("the push deletes its branch (after %s): there is nothing to check; the workflow must not run on a branch deletion", after)
	}
	side := TestSidePaths(cfg)
	if len(side) == 0 {
		return PushSide{}, fmt.Errorf("gh-optivem.yaml names no test-side path (system-test.path / system-test.paths:); the side check has nothing to check against")
	}
	base, rng := before, before+".."+after
	if strings.Trim(before, "0") == "" {
		base, rng = emptyTree, after
	}
	out, err := git("log", "--format=%B%x1e", rng)
	if err != nil {
		return PushSide{}, fmt.Errorf("read the push's commits %s: %w (%s)", rng, err, strings.TrimSpace(string(out)))
	}
	named := map[string]bool{}
	var tickets []string
	for _, m := range issueMention.FindAllStringSubmatch(string(out), -1) {
		if !named[m[1]] {
			named[m[1]] = true
			tickets = append(tickets, m[1])
		}
	}
	var stories []string
	for _, n := range tickets {
		story, err := disabledInHistory(git, after, n, side)
		if err != nil {
			return PushSide{}, err
		}
		if story {
			stories = append(stories, "#"+n)
		}
	}
	out, err = git("diff", "--name-only", "--no-renames", "-z", base, after)
	if err != nil {
		return PushSide{}, fmt.Errorf("list the push's changed files %s..%s: %w (%s)", base, after, err, strings.TrimSpace(string(out)))
	}
	var changed []string
	for _, f := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if f = cleanPath(f); f != "" && f != "." {
			changed = append(changed, f)
		}
	}
	res := PushSide{Changed: len(changed)}
	switch len(stories) {
	case 0:
		return res, nil
	case 1:
	default:
		sort.Strings(stories)
		return res, fmt.Errorf("the push names several stories (%s): push one story at a time, so each is checked against its own side", strings.Join(stories, ", "))
	}
	res.Story = stories[0]
	testSide := true
	useCases := []string{cleanPath(cfg.UseCasesPath())}
	for _, f := range changed {
		if !under(f, side) && !under(f, useCases) {
			testSide = false
			break
		}
	}
	if testSide {
		res.Side = "tests"
		return res, nil
	}
	res.Side = "code"
	bad, err := StoryCodeTestSideViolations(cfg, git, base, after, res.Story)
	if err != nil {
		return res, err
	}
	if len(bad) > 0 {
		return res, fmt.Errorf("story %s's code-side push changes the test side (%s) beyond removing its own disable annotations (a test-side push changes only the test side and the use cases):\n  %s", res.Story, strings.Join(side, ", "), strings.Join(bad, "\n  "))
	}
	return res, nil
}

// disabledInHistory reports whether ticket n's disable annotation (its
// reason in a string literal) was ever added or removed in the test side up
// to commit at: then n is a story.
func disabledInHistory(git Git, at, n string, side []string) (bool, error) {
	re := "[\"'`]" + regexp.QuoteMeta(disabledtests.Reason(n)) + "[\"'`]"
	out, err := git(append([]string{"log", "-1", "--format=%H", "-G", re, at, "--"}, side...)...)
	if err != nil {
		return false, fmt.Errorf("read whether #%s's tests were ever disabled on the test side: %w (%s)", n, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func under(f string, dirs []string) bool {
	for _, d := range dirs {
		if f == d || strings.HasPrefix(f, d+"/") {
			return true
		}
	}
	return false
}
