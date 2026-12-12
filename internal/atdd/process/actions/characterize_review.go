package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// The review PRs of one characterize use case (optivem/gh-optivem#296): the
// use case's spec goes to a spec PR and, after it merges, its tests to a tests
// PR, each from a short-lived branch through the engine PR step
// (open-review-pr, optivem/gh-optivem#299); the merge is the approval.
//
//   - start-review-branch checks out the review branch of the current
//     resumable unit, so the unit's steps (the test layers and the
//     criteria deletion) commit on it; the PR step then pushes
//     it and opens the PR against review-base;
//   - file-suspicious-behaviour files one `human` ticket per behaviour the
//     spec agent flagged as looking wrong (the test still pins it), and writes
//     the links for the tests PR's body. It never labels anything `bug`: the
//     person decides.

// Unit ids of a characterize use case's review units: the calling process and
// node, then the use case id (driver resumeUnitKeyState).
const (
	CharacterizeSpecUnitPrefix  = "characterize-use-case@USE_CASE_SPEC@"
	CharacterizeTestsUnitPrefix = "characterize-use-case@USE_CASE_TESTS@"
)

const (
	// CtxKeyReviewBase is the branch a review branch started from: the base
	// of its PR.
	CtxKeyReviewBase = "review-base"
	// CtxKeySuspiciousBehaviourLinks is the Markdown list of the `human`
	// tickets filed for the current use case ("None." when there are none),
	// for the tests PR's body.
	CtxKeySuspiciousBehaviourLinks = "suspicious-behaviour-links"
)

// SuspiciousBehaviourHeading starts the spec section where the spec agent
// lists the behaviour that looks wrong to it.
const SuspiciousBehaviourHeading = "## Suspicious behaviour"

// SuspiciousBehaviourQuestion is the decision each ticket asks of a person.
const SuspiciousBehaviourQuestion = "keep it, or file a Bug?"

// HumanTicketFiler files a ticket a person must decide on, labelled
// statemachine.HumanLabel, and returns its URL. Filing the same title again
// returns the existing ticket (a resumed run files nothing twice).
type HumanTicketFiler interface {
	FileHumanTicket(title, body string) (url string, err error)
}

func (a actions) startReviewBranch(ctx *statemachine.Context) statemachine.Outcome {
	var base string
	var err error
	if branch := strings.TrimSpace(ctx.Params[ParamPRBranch]); branch != "" {
		// A named review branch (a story's story/<issue>-tests,
		// optivem/gh-optivem#317) needs no resumable unit.
		_, base, err = a.reviewStep().StartNamedBranch(branch, branch)
	} else {
		if ctx.Unit == "" {
			return statemachine.Outcome{Err: fmt.Errorf("start-review-branch: must run inside a resumable unit (its unit id names the review branch) or name its pr-branch")}
		}
		_, base, err = a.reviewStep().StartBranch(ctx.GetString("ticket-id"), ctx.Unit)
	}
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("start-review-branch: %w", err)}
	}
	ctx.Set(CtxKeyReviewBase, base)
	return statemachine.Outcome{}
}

// SuspiciousBehaviour is one item of a spec's suspicious behaviour section.
type SuspiciousBehaviour struct {
	Behaviour string
	Why       string
}

var whyMarker = regexp.MustCompile(`(?i)\bwhy:\s*`)

// ParseSuspiciousBehaviour reads the SuspiciousBehaviourHeading section of a
// spec: one bullet per behaviour, `- <behaviour>. Why: <one line>`, or
// `- None.`. A missing section means none. A bullet without its "Why:" is an
// error: the person needs the reason to decide.
func ParseSuspiciousBehaviour(content string) ([]SuspiciousBehaviour, error) {
	var out []SuspiciousBehaviour
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.EqualFold(trimmed, SuspiciousBehaviourHeading) {
			in = true
			continue
		}
		if !in {
			continue
		}
		if markdownHeading.MatchString(line) {
			break
		}
		item, ok := strings.CutPrefix(trimmed, "- ")
		if !ok {
			continue
		}
		item = strings.TrimSpace(item)
		if strings.EqualFold(strings.TrimSuffix(item, "."), "none") {
			continue
		}
		locs := whyMarker.FindAllStringIndex(item, -1)
		if len(locs) == 0 {
			return nil, fmt.Errorf("the %q item %q has no \"Why: <one line>\"", SuspiciousBehaviourHeading, item)
		}
		last := locs[len(locs)-1]
		behaviour := strings.TrimRight(strings.TrimSpace(item[:last[0]]), ".;:,(-— ")
		why := strings.TrimRight(strings.TrimSpace(item[last[1]:]), ")")
		if behaviour == "" || strings.TrimSpace(why) == "" {
			return nil, fmt.Errorf("the %q item %q needs both the behaviour and the why", SuspiciousBehaviourHeading, item)
		}
		out = append(out, SuspiciousBehaviour{Behaviour: behaviour, Why: strings.TrimSpace(why)})
	}
	return out, nil
}

// suspiciousTicketTitle is the ticket title for one behaviour, stable across
// runs so a resumed run finds the ticket it filed.
func suspiciousTicketTitle(useCase string, s SuspiciousBehaviour) string {
	b := s.Behaviour
	if r := []rune(b); len(r) > 80 {
		b = strings.TrimSpace(string(r[:80])) + "..."
	}
	return fmt.Sprintf("Characterize %s: looks wrong: %s", useCase, b)
}

func suspiciousTicketBody(useCase string, s SuspiciousBehaviour) string {
	return fmt.Sprintf("Characterize found behaviour of use case **%s** that looks wrong to the agent.\n\n"+
		"- Use case: %s\n- Behaviour: %s\n- Why it looks wrong: %s\n\n"+
		"The characterization test pins this behaviour as the system does it today, so the baseline stays green against the unchanged system.\n\n"+
		"**Question: %s** Close this ticket to keep the behaviour, or file a Bug for it. The agent never marks it as a Bug: a person decides.\n",
		useCase, useCase, s.Behaviour, s.Why, SuspiciousBehaviourQuestion)
}

func (a actions) fileSuspiciousBehaviour(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("file-suspicious-behaviour: %w", err)}
	}
	id := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID))
	if id == "" {
		return fail(fmt.Errorf("%s is not in State; a use case must have been selected first", CtxKeyUseCaseID))
	}
	ucs, dir, err := a.loadUseCases()
	if err != nil {
		return fail(err)
	}
	var items []SuspiciousBehaviour
	found := false
	for _, uc := range ucs {
		if uc.ID != id {
			continue
		}
		found = true
		file := uc.File
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return fail(err)
		}
		got, err := ParseSuspiciousBehaviour(string(data))
		if err != nil {
			return fail(fmt.Errorf("%s: %w", file, err))
		}
		items = append(items, got...)
	}
	if !found {
		return fail(fmt.Errorf("use case %s has no spec under %s", id, dir))
	}
	if len(items) == 0 {
		ctx.Set(CtxKeySuspiciousBehaviourLinks, "None.")
		return statemachine.Outcome{}
	}
	filer := a.deps.HumanTickets
	if filer == nil {
		filer = ghHumanTickets{gh: a.deps.Gh}
	}
	var links []string
	for _, s := range items {
		url, err := filer.FileHumanTicket(suspiciousTicketTitle(id, s), suspiciousTicketBody(id, s))
		if err != nil {
			return fail(fmt.Errorf("use case %s: %w", id, err))
		}
		links = append(links, fmt.Sprintf("- %s: %s (%s)", url, s.Behaviour, SuspiciousBehaviourQuestion))
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: behaviour that looks wrong is pinned and handed to a person: %s\n", id, url)
	}
	ctx.Set(CtxKeySuspiciousBehaviourLinks, strings.Join(links, "\n"))
	return statemachine.Outcome{}
}

// ghHumanTickets is the real HumanTicketFiler: the gh CLI against the current
// repository. The label must exist for `gh issue create --label`, so it is
// created when missing.
type ghHumanTickets struct {
	gh GhRunner
}

func (g ghHumanTickets) run(args ...string) ([]byte, error) {
	return g.gh.Run(context.Background(), args...)
}

func (g ghHumanTickets) FileHumanTicket(title, body string) (string, error) {
	if err := g.ensureLabel(); err != nil {
		return "", err
	}
	// A re-run after a crash must find the ticket it filed: first the plain
	// listing of every `human` ticket (no search index, so a ticket filed
	// seconds ago is there), then a quoted title search for a repository
	// with more than the listing holds.
	for _, args := range [][]string{
		{"issue", "list", "--state", "all", "--label", statemachine.HumanLabel, "--limit", "1000", "--json", "title,url"},
		{"issue", "list", "--state", "all", "--label", statemachine.HumanLabel, "--search", searchPhrase(title) + " in:title", "--limit", "50", "--json", "title,url"},
	} {
		url, found, err := g.findTitle(title, args)
		if err != nil {
			return "", err
		}
		if found {
			return url, nil
		}
	}
	out, err := g.run("issue", "create", "--title", title, "--body", body, "--label", statemachine.HumanLabel)
	if err != nil {
		return "", fmt.Errorf("file ticket %q: %w", title, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	url := strings.TrimSpace(lines[len(lines)-1])
	if url == "" {
		return "", fmt.Errorf("file ticket %q: gh issue create printed no URL", title)
	}
	return url, nil
}

// findTitle runs a gh issue list and returns the ticket whose title is
// exactly title.
func (g ghHumanTickets) findTitle(title string, args []string) (string, bool, error) {
	out, err := g.run(args...)
	if err != nil {
		return "", false, fmt.Errorf("look up ticket %q: %w", title, err)
	}
	var issues []struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(out, &issues); err != nil {
		return "", false, fmt.Errorf("parse gh issue list: %w", err)
	}
	for _, i := range issues {
		if i.Title == title {
			return i.URL, true, nil
		}
	}
	return "", false, nil
}

// searchPhrase quotes a phrase for GitHub search (a title holds ":" and
// "UC-001"); an inner double quote cannot be escaped there, so it is dropped.
func searchPhrase(phrase string) string {
	return `"` + strings.ReplaceAll(phrase, `"`, "") + `"`
}

func (g ghHumanTickets) ensureLabel() error {
	out, err := g.run("label", "list", "--search", statemachine.HumanLabel, "--limit", "100", "--json", "name")
	if err != nil {
		return fmt.Errorf("look up label %q: %w", statemachine.HumanLabel, err)
	}
	var labels []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &labels); err != nil {
		return fmt.Errorf("parse gh label list: %w", err)
	}
	for _, l := range labels {
		if strings.EqualFold(l.Name, statemachine.HumanLabel) {
			return nil
		}
	}
	if _, err := g.run("label", "create", statemachine.HumanLabel, "--color", "D93F0B",
		"--description", "Needs a person to decide"); err != nil {
		return fmt.Errorf("create label %q: %w", statemachine.HumanLabel, err)
	}
	return nil
}
