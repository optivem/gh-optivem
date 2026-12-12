package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// fakeHumanTickets records the tickets filed; the same title returns the same
// URL, as the gh filer does.
type fakeHumanTickets struct {
	titles []string
	bodies []string
	urls   map[string]string
}

func (f *fakeHumanTickets) FileHumanTicket(title, body string) (string, error) {
	if f.urls == nil {
		f.urls = map[string]string{}
	}
	if u, ok := f.urls[title]; ok {
		return u, nil
	}
	f.titles = append(f.titles, title)
	f.bodies = append(f.bodies, body)
	u := "https://github.com/o/r/issues/" + string(rune('0'+len(f.titles)))
	f.urls[title] = u
	return u, nil
}

const suspiciousSpec = `---
id: UC-001
title: Browse Products
---

## Narrative

A customer browses products.

## Suspicious behaviour
- A negative price is shown as zero. Why: the code clamps it instead of rejecting it.
- Out-of-stock products are listed first. Why: the sort key is inverted (ProductService.java:42).

## Business rules
- BR-1. Why: not an item of the section.
`

func TestParseSuspiciousBehaviour(t *testing.T) {
	got, err := ParseSuspiciousBehaviour(suspiciousSpec)
	if err != nil {
		t.Fatal(err)
	}
	want := []SuspiciousBehaviour{
		{Behaviour: "A negative price is shown as zero", Why: "the code clamps it instead of rejecting it."},
		{Behaviour: "Out-of-stock products are listed first", Why: "the sort key is inverted (ProductService.java:42)."},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	for _, none := range []string{"## Narrative\n\nnothing\n", "## Suspicious behaviour\n- None.\n"} {
		if got, err := ParseSuspiciousBehaviour(none); err != nil || len(got) != 0 {
			t.Errorf("%q: got %+v, %v; want none", none, got, err)
		}
	}
	if _, err := ParseSuspiciousBehaviour("## Suspicious behaviour\n- A price is clamped.\n"); err == nil || !strings.Contains(err.Error(), "Why") {
		t.Errorf("an item without its why: err = %v, want an error naming Why", err)
	}
}

// Behaviour that looks wrong is filed as one `human` ticket per item, naming
// the use case, the behaviour, the why and the question; a resumed run files
// nothing twice; the links go to the tests PR's body.
func TestFileSuspiciousBehaviour_FilesHumanTickets(t *testing.T) {
	root := gitRepo(t, map[string]string{"docs/use-cases/UC-001-browse-products/acceptance-criteria.md": suspiciousSpec})
	filer := &fakeHumanTickets{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, HumanTickets: filer})
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, "UC-001")
	for range 2 {
		if out := a.fileSuspiciousBehaviour(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	if len(filer.titles) != 2 {
		t.Fatalf("filed %q, want 2 tickets once each", filer.titles)
	}
	if want := "Characterize UC-001: looks wrong: A negative price is shown as zero"; filer.titles[0] != want {
		t.Errorf("title = %q, want %q", filer.titles[0], want)
	}
	for _, s := range []string{"UC-001", "A negative price is shown as zero", "the code clamps it", "keep it, or file a Bug?"} {
		if !strings.Contains(filer.bodies[0], s) {
			t.Errorf("body lacks %q:\n%s", s, filer.bodies[0])
		}
	}
	links := ctx.GetString(CtxKeySuspiciousBehaviourLinks)
	if !strings.Contains(links, "https://github.com/o/r/issues/1") || !strings.Contains(links, "https://github.com/o/r/issues/2") {
		t.Errorf("links = %q, want both tickets", links)
	}

	ctx.Set(CtxKeyUseCaseID, "UC-002")
	if out := a.fileSuspiciousBehaviour(ctx); out.Err == nil {
		t.Error("a use case with no spec must be an error")
	}
}

func TestFileSuspiciousBehaviour_NoneFilesNothing(t *testing.T) {
	root := useCaseRepo(t)
	filer := &fakeHumanTickets{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, HumanTickets: filer})
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, "UC-001")
	if out := a.fileSuspiciousBehaviour(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if len(filer.titles) != 0 || ctx.GetString(CtxKeySuspiciousBehaviourLinks) != "None." {
		t.Errorf("filed %q, links %q; want nothing and None.", filer.titles, ctx.GetString(CtxKeySuspiciousBehaviourLinks))
	}
}

// The gh filer creates the `human` label when it is missing, finds a ticket it
// filed before by its exact title, and labels only `human`, never `bug`.
func TestGhHumanTickets(t *testing.T) {
	const title = "Characterize UC-001: looks wrong: x"
	labelList := []string{"label", "list", "--search", "human", "--limit", "100", "--json", "name"}
	listAll := []string{"issue", "list", "--state", "all", "--label", "human", "--limit", "1000", "--json", "title,url"}
	issueList := []string{"issue", "list", "--state", "all", "--label", "human", "--search", `"` + title + `" in:title`, "--limit", "50", "--json", "title,url"}
	create := []string{"issue", "create", "--title", title, "--body", "b", "--label", "human"}

	gh := newFakeRunner(t, "gh")
	gh.on(labelList, []byte(`[{"name":"humans"}]`), nil)
	gh.on([]string{"label", "create", "human", "--color", "D93F0B", "--description", "Needs a person to decide"}, nil, nil)
	gh.on(listAll, []byte(`[{"title":"other","url":"u1"}]`), nil)
	gh.on(issueList, []byte(`[{"title":"`+title+` (old)","url":"u0"}]`), nil)
	gh.on(create, []byte("https://github.com/o/r/issues/5\n"), nil)
	url, err := ghHumanTickets{gh: gh}.FileHumanTicket(title, "b")
	if err != nil || url != "https://github.com/o/r/issues/5" {
		t.Fatalf("FileHumanTicket = %q, %v", url, err)
	}
	for _, c := range gh.calls {
		if slices.Contains(c, "bug") {
			t.Errorf("gh %v names bug; the agent never labels anything bug", c)
		}
	}

	gh = newFakeRunner(t, "gh")
	gh.on(labelList, []byte(`[{"name":"human"}]`), nil)
	gh.on(listAll, []byte(`[]`), nil)
	gh.on(issueList, []byte(`[{"title":"`+title+`","url":"https://github.com/o/r/issues/5"}]`), nil)
	if url, err := (ghHumanTickets{gh: gh}).FileHumanTicket(title, "b"); err != nil || url != "https://github.com/o/r/issues/5" {
		t.Errorf("existing ticket: %q, %v; want issues/5 without filing again", url, err)
	}

	gh = newFakeRunner(t, "gh")
	gh.on(labelList, []byte(`[]`), nil)
	gh.on([]string{"label", "create", "human", "--color", "D93F0B", "--description", "Needs a person to decide"}, nil, errors.New("forbidden"))
	if _, err := (ghHumanTickets{gh: gh}).FileHumanTicket(title, "b"); err == nil || !strings.Contains(err.Error(), "create label") {
		t.Errorf("label create failure: err = %v, want it loud", err)
	}
}

// start-review-branch checks out the unit's review branch and records the
// branch it started from as the PR's base.
func TestStartReviewBranch(t *testing.T) {
	git := newFakeRunner(t, "git")
	const branch = "atdd/characterize/characterize-use-case--USE_CASE_TESTS--UC-001"
	git.on([]string{"rev-parse", "--abbrev-ref", "HEAD"}, []byte("main\n"), nil)
	git.on([]string{"rev-parse", "--verify", "--quiet", "refs/heads/" + branch}, nil, errors.New("exit 1"))
	git.on([]string{"ls-remote", "--heads", "origin", "refs/heads/" + branch}, nil, nil)
	git.on([]string{"switch", "-c", branch}, nil, nil)
	a := newActions(Deps{Gh: newFakeRunner(t, "gh"), Git: git, Stdout: &bytes.Buffer{}})
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "characterize")
	ctx.Unit = CharacterizeTestsUnitPrefix + "UC-001"
	if out := a.startReviewBranch(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyReviewBase); got != "main" {
		t.Errorf("review-base = %q, want main", got)
	}
	ctx.Unit = ""
	if out := a.startReviewBranch(ctx); out.Err == nil {
		t.Error("outside a unit: want an error")
	}
}

// statefulGh is a gh whose `human` tickets persist across calls; its title
// search finds nothing (the search index lags behind a ticket just filed).
type statefulGh struct {
	issues  []map[string]string
	created int
}

func (g *statefulGh) Run(_ context.Context, args ...string) ([]byte, error) {
	switch {
	case args[0] == "label":
		return []byte(`[{"name":"human"}]`), nil
	case args[0] == "issue" && args[1] == "list":
		if slices.Contains(args, "--search") {
			return []byte(`[]`), nil
		}
		return json.Marshal(g.issues)
	case args[0] == "issue" && args[1] == "create":
		g.created++
		url := fmt.Sprintf("https://github.com/o/r/issues/%d", 10+g.created)
		g.issues = append(g.issues, map[string]string{"title": args[3], "url": url})
		return []byte(url + "\n"), nil
	}
	return nil, fmt.Errorf("unexpected gh %v", args)
}

// Fix (optivem/gh-optivem#296 review): a re-run after a crash reuses the
// ticket it filed, even when GitHub's search index does not list it yet.
func TestGhHumanTickets_RerunReusesTicket(t *testing.T) {
	gh := &statefulGh{}
	filer := ghHumanTickets{gh: gh}
	const title = "Characterize UC-001: looks wrong: a negative price is shown as zero"
	first, err := filer.FileHumanTicket(title, "b")
	if err != nil {
		t.Fatal(err)
	}
	again, err := filer.FileHumanTicket(title, "b")
	if err != nil || again != first || gh.created != 1 {
		t.Errorf("re-run = %q, %v (created %d); want %q reused, filed once", again, err, gh.created, first)
	}
}
