package kickoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// The versions of a use case (V1, V2, ...) in a project with a GitHub tracker:
// each is an epic with its stories as sub-issues. The use case file stays the
// source; the epic only groups the stories.

// NextVersionFlag is the option that starts the next version of a use case.
const NextVersionFlag = "next-version"

// versionTimeout keeps an unreachable GitHub from holding up a command that only
// looks whether a version is done.
const versionTimeout = time.Minute

// UseCaseVersion is a version of a use case, by its epic.
type UseCaseVersion struct {
	UseCase string
	Number  int
	Epic    int // the issue number
	Closed  bool
	Dropped bool // closed without being built
	// Stories are the ids of its stories ("#7"). Versions reads them only where
	// ProgressOfUseCases needs them: for an open version after the first.
	Stories []string
}

func (v UseCaseVersion) String() string { return fmt.Sprintf("%s V%d", v.UseCase, v.Number) }

// done reports whether the version was built and closed.
func (v UseCaseVersion) done() bool { return v.Closed && !v.Dropped }

// versionMarkerRe finds the hidden line in the epic's body that says which
// version it is: its title is the user's to change.
var versionMarkerRe = regexp.MustCompile(`<!-- gh-optivem use-case-version: (UC-\d+) V([1-9]\d*) -->`)

func (p GitHubPublisher) ref(issue int) (ticketstatus.Ref, error) {
	return ticketstatus.ParseIssueRef(strconv.Itoa(issue), p.Repo)
}

// epics lists the epics of all versions, sorted by use case and number. An epic
// it can't place is an error: a version taken for missing would get a second one.
func (p GitHubPublisher) epics(ctx context.Context) ([]UseCaseVersion, error) {
	issues, err := p.labelled(ctx, ticketstatus.UseCaseVersionLabel, "all")
	if err != nil {
		return nil, fmt.Errorf("read the versions of the use cases: %w", err)
	}
	if len(issues) >= storyLimit {
		return nil, fmt.Errorf("%s has %d or more issues with the label %q, more than can be read", p.Repo, storyLimit, ticketstatus.UseCaseVersionLabel)
	}
	var out []UseCaseVersion
	for _, i := range issues {
		m := versionMarkerRe.FindStringSubmatch(i.Body)
		if m == nil {
			return nil, fmt.Errorf("issue #%d of %s has the label %q, but not the hidden line in its text that says which version it is, like `<!-- gh-optivem use-case-version: UC-001 V1 -->`; put that line back, or remove the label", i.Number, p.Repo, ticketstatus.UseCaseVersionLabel)
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return nil, fmt.Errorf("issue #%d of %s: %w", i.Number, p.Repo, err)
		}
		v := UseCaseVersion{UseCase: m[1], Number: n, Epic: i.Number}
		switch {
		case strings.EqualFold(i.State, "CLOSED"):
			v.Closed = true
			v.Dropped = i.StateReason != "" && !strings.EqualFold(i.StateReason, "COMPLETED")
		case !strings.EqualFold(i.State, "OPEN"):
			return nil, fmt.Errorf("issue #%d of %s has the unknown state %q", i.Number, p.Repo, i.State)
		}
		at := slices.IndexFunc(out, func(o UseCaseVersion) bool { return o.UseCase == v.UseCase && o.Number == v.Number })
		switch {
		case at < 0:
			out = append(out, v)
		case v.Dropped: // the one that was not wanted
		case out[at].Dropped:
			out[at] = v
		default:
			return nil, fmt.Errorf("%s has two epics for %s, #%d and #%d; close the one you don't want as \"not planned\"", p.Repo, v, out[at].Epic, v.Epic)
		}
	}
	slices.SortFunc(out, func(a, b UseCaseVersion) int {
		if c := strings.Compare(a.UseCase, b.UseCase); c != 0 {
			return c
		}
		return a.Number - b.Number
	})
	return out, nil
}

// readEpic reads the epic of a version directly; nil when GitHub says that it was
// deleted. The lists of issues can lag behind.
func (p GitHubPublisher) readEpic(ctx context.Context, v UseCaseVersion) (*UseCaseVersion, error) {
	path := fmt.Sprintf("repos/%s/issues/%d", p.Repo, v.Epic)
	out, err := p.GH.Run(ctx, "", "api", path)
	if err != nil {
		if goneRe.MatchString(err.Error()) {
			return nil, nil
		}
		return nil, fmt.Errorf("read the epic #%d of %s: %w", v.Epic, v, err)
	}
	var issue struct {
		Number      int    `json:"number"`
		Body        string `json:"body"`
		State       string `json:"state"`
		StateReason string `json:"state_reason"`
	}
	if err := json.Unmarshal(out, &issue); err != nil || issue.Number != v.Epic || issue.State != "open" && issue.State != "closed" {
		return nil, fmt.Errorf("read the epic #%d of %s: unexpected response %q", v.Epic, v, strings.TrimSpace(string(out)))
	}
	if m := versionMarkerRe.FindStringSubmatch(issue.Body); m == nil || m[1] != v.UseCase || m[2] != strconv.Itoa(v.Number) {
		return nil, fmt.Errorf("issue #%d of %s is noted as the epic of %s, but has no line `<!-- gh-optivem use-case-version: %s -->` in its text; put that line back", v.Epic, p.Repo, v, v)
	}
	v.Closed = issue.State == "closed"
	v.Dropped = v.Closed && issue.StateReason != "" && issue.StateReason != "completed"
	return &v, nil
}

// openByNumber adds to open the noted stories that are open although the list of
// open stories doesn't have them: it can lag behind, and a story taken for closed
// would be created a second time.
func openByNumber(ctx context.Context, o Options, state draftState, open []Created) ([]Created, error) {
	p, ok := o.Publisher.(GitHubPublisher)
	if !ok {
		return open, nil
	}
	for _, id := range slices.Sorted(maps.Values(state.Created)) {
		if slices.ContainsFunc(open, func(c Created) bool { return c.ID == id }) {
			continue
		}
		out, err := p.GH.Run(ctx, "", "api", fmt.Sprintf("repos/%s/issues/%s", p.Repo, id))
		if err != nil {
			if goneRe.MatchString(err.Error()) {
				continue // deleted
			}
			return nil, fmt.Errorf("read the story #%s: %w", id, err)
		}
		var issue struct {
			Title string `json:"title"`
			State string `json:"state"`
		}
		if err := json.Unmarshal(out, &issue); err != nil || issue.State != "open" && issue.State != "closed" {
			return nil, fmt.Errorf("read the story #%s: unexpected response %q", id, strings.TrimSpace(string(out)))
		}
		if issue.State == "open" {
			open = append(open, Created{ID: id, Title: issue.Title})
		}
	}
	return open, nil
}

// latestVersion is the last version of the use case, nil when it has none.
func latestVersion(versions []UseCaseVersion, id string) *UseCaseVersion {
	var last *UseCaseVersion
	for i, v := range versions {
		if v.UseCase == id && (last == nil || v.Number > last.Number) {
			last = &versions[i]
		}
	}
	return last
}

func (p GitHubPublisher) storiesOf(ctx context.Context, v UseCaseVersion) ([]ticketstatus.Linked, error) {
	epic, err := p.ref(v.Epic)
	if err != nil {
		return nil, err
	}
	return ticketstatus.SubIssues(ctx, trackerGH{p.GH}, epic)
}

// storyID is the id of a linked story in this repo, as in StoryTicket.
func (p GitHubPublisher) storyID(l ticketstatus.Linked) string {
	if repo, num, ok := strings.Cut(l.Ref, "#"); ok && strings.EqualFold(repo, p.Repo) {
		return "#" + num
	}
	return l.Ref
}

// Versions lists the versions of all use cases.
func (p GitHubPublisher) Versions(ctx context.Context) ([]UseCaseVersion, error) {
	versions, err := p.epics(ctx)
	if err != nil {
		return nil, err
	}
	for i, v := range versions {
		if v.Closed || v.Number == 1 || latestVersion(versions, v.UseCase) != &versions[i] {
			continue
		}
		stories, err := p.storiesOf(ctx, v)
		if err != nil {
			return nil, err
		}
		for _, s := range stories {
			versions[i].Stories = append(versions[i].Stories, p.storyID(s))
		}
	}
	return versions, nil
}

// createEpic creates the epic of a version. address is where its use case file is.
func (p GitHubPublisher) createEpic(ctx context.Context, v UseCaseVersion, title, address string) (UseCaseVersion, error) {
	if _, err := p.GH.Run(ctx, "", "label", "create", ticketstatus.UseCaseVersionLabel, "--repo", p.Repo, "--force", "--description", "A version of a use case, with its stories as sub-issues"); err != nil {
		return v, err
	}
	payload, err := json.Marshal(map[string]any{
		"title":  fmt.Sprintf("%s %s: V%d", v.UseCase, title, v.Number),
		"body":   fmt.Sprintf("<!-- gh-optivem use-case-version: %s -->\n%s [%s](%s)\n", v, v.UseCase, title, address),
		"labels": []string{ticketstatus.EpicLabel, ticketstatus.UseCaseVersionLabel},
	})
	if err != nil {
		return v, err
	}
	out, err := p.GH.Run(ctx, string(payload), "api", "--method", "POST", "repos/"+p.Repo+"/issues", "--input", "-")
	if err != nil {
		return v, err
	}
	var issue struct {
		Number int `json:"number"`
	}
	if err := json.Unmarshal(out, &issue); err != nil || issue.Number == 0 {
		return v, fmt.Errorf("unexpected response %q", strings.TrimSpace(string(out)))
	}
	v.Epic = issue.Number
	return v, nil
}

// linkStory makes the story a sub-issue of the epic; one that is already stays.
func (p GitHubPublisher) linkStory(ctx context.Context, v UseCaseVersion, story string) error {
	epic, err := p.ref(v.Epic)
	if err != nil {
		return err
	}
	child, err := ticketstatus.ParseIssueRef(story, p.Repo)
	if err != nil {
		return err
	}
	_, err = ticketstatus.SetParent(ctx, trackerGH{p.GH}, child, epic, false)
	return err
}

// closeDoneVersions closes each epic whose last story was closed without it,
// e.g. on GitHub by hand. A failure is said and nothing else: the next run
// tries again.
func closeDoneVersions(ctx context.Context, o Options) {
	p, ok := o.Publisher.(GitHubPublisher)
	if !ok {
		return
	}
	if there, err := NumberedUseCases(o.Layout); err == nil && !there {
		return // without a use case there is no version
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	versions, err := p.epics(ctx)
	if err != nil {
		fmt.Fprintf(o.Stdout, "Could not check whether a version of a use case is done: %v\n", err)
		return
	}
	for _, v := range versions {
		if v.Closed {
			continue
		}
		closed, err := p.closeIfDone(ctx, o, v)
		if err != nil {
			fmt.Fprintf(o.Stdout, "Could not check or close the epic #%d of %s: %v\nThe next run of this command tries it again.\n", v.Epic, v, err)
		} else if closed {
			fmt.Fprintf(o.Stdout, "%s is done: closed its epic #%d.\n", v, v.Epic)
		}
	}
}

// closeIfDone closes the epic when the version is done. The drafts of a run that
// was cut short may hold stories that are not linked to it, or not created yet.
func (p GitHubPublisher) closeIfDone(ctx context.Context, o Options, v UseCaseVersion) (bool, error) {
	state, ok, err := loadDraftState(o.Layout, v.UseCase)
	if err != nil {
		return false, err
	}
	left := 0
	if ok && state.Version == v.Number {
		if left, err = state.uncreated(o.Layout, v.UseCase); err != nil {
			return false, err
		}
		for file, story := range state.Created {
			if slices.Contains(state.Finished, file) {
				continue
			}
			if err := p.linkStory(ctx, v, story); err != nil {
				return false, fmt.Errorf("link the story #%s: %w", story, err)
			}
		}
	}
	stories, err := p.storiesOf(ctx, v)
	if err != nil || !ticketstatus.VersionDone(stories) {
		return false, err
	}
	if left > 0 {
		fmt.Fprintf(o.Stdout, "The epic #%d of %s stays open: its stories are closed, but %d more in %s are not created yet. Create them with `gh optivem use-case stories %s`.\n", v.Epic, v, left, useCaseDrafts(v.UseCase), v.UseCase)
		return false, nil
	}
	epic, err := p.ref(v.Epic)
	if err != nil {
		return false, err
	}
	return true, ticketstatus.Close(ctx, trackerGH{p.GH}, epic)
}

// linkOpenStories links the open stories of the use case that are missing in its
// open version.
func linkOpenStories(ctx context.Context, o Options, id string) error {
	p, ok := o.Publisher.(GitHubPublisher)
	if !ok {
		return nil
	}
	versions, err := p.epics(ctx)
	if err != nil {
		return err
	}
	v := latestVersion(versions, id)
	if v == nil || v.Closed {
		return nil
	}
	open, err := openStoriesOf(ctx, o, id)
	if err != nil || len(open) == 0 {
		return err
	}
	linked, err := p.storiesOf(ctx, *v)
	if err != nil {
		return err
	}
	for _, c := range open {
		if slices.ContainsFunc(linked, func(l ticketstatus.Linked) bool { return p.storyID(l) == "#"+c.ID }) {
			continue
		}
		if err := p.linkStory(ctx, *v, c.ID); err != nil {
			return fmt.Errorf("the story #%s could not be linked to the epic #%d of %s: %w", c.ID, v.Epic, v, err)
		}
		fmt.Fprintf(o.Stdout, "Linked the story #%s to the epic #%d of %s.\n", c.ID, v.Epic, v)
	}
	return nil
}

// storyVersion is the version that a run creates stories in; nil on a tracker
// without versions.
type storyVersion struct {
	UseCaseVersion // Epic is 0 while there is none
	tracker        GitHubPublisher
	title, address string
}

// planVersion picks the version for the new stories of the use case without
// creating it, or refuses.
func planVersion(ctx context.Context, o Options, id, file string, state draftState) (*storyVersion, error) {
	p, ok := o.Publisher.(GitHubPublisher)
	if !ok {
		if o.NextVersion {
			return nil, fmt.Errorf("--%s needs a project with a GitHub tracker: only there a use case has versions", NextVersionFlag)
		}
		return nil, nil
	}
	uc, err := parseUseCase(o.Layout, id, file)
	if err != nil {
		return nil, err
	}
	if o.FileURL == nil {
		return nil, errors.New("the address of the use case file is not known, so its version can't link to it")
	}
	address, err := o.FileURL(file)
	if err != nil {
		return nil, fmt.Errorf("the epic of a version links to %s, but its address is not known: %w", file, err)
	}
	versions, err := p.epics(ctx)
	if err != nil {
		return nil, err
	}
	v, err := pickVersion(ctx, p, o.Stdout, versions, id, state, o.NextVersion)
	if err != nil {
		return nil, err
	}
	return &storyVersion{UseCaseVersion: v, tracker: p, title: uc.Title, address: address}, nil
}

// pickVersion is the version noted by a run that was cut short before it created
// every story, or else the open one, or with next the one after it.
func pickVersion(ctx context.Context, p GitHubPublisher, out io.Writer, versions []UseCaseVersion, id string, state draftState, next bool) (UseCaseVersion, error) {
	if noted := state.Version; noted > 0 {
		if next {
			fmt.Fprintf(out, "The stories of %s V%d are not all created yet, so this run goes on with them.\n", id, noted)
		}
		if state.Epic > 0 {
			if v, err := p.readEpic(ctx, UseCaseVersion{UseCase: id, Number: noted, Epic: state.Epic}); err != nil {
				return UseCaseVersion{}, err
			} else if v != nil {
				return *v, nil
			}
		}
		for _, v := range versions {
			if v.UseCase == id && v.Number == noted && v.Epic != state.Epic {
				return v, nil
			}
		}
		return UseCaseVersion{UseCase: id, Number: noted}, nil // its epic was deleted
	}
	last := latestVersion(versions, id)
	if last != nil { // it may have been closed a moment ago
		listed := *last
		var err error
		if last, err = p.readEpic(ctx, listed); err != nil {
			return UseCaseVersion{}, err
		} else if last == nil {
			return UseCaseVersion{}, fmt.Errorf("GitHub still lists the epic #%d of %s, which was deleted, so no story was created; run the command again in a minute", listed.Epic, listed)
		}
	}
	switch {
	case last == nil && next:
		return UseCaseVersion{}, fmt.Errorf("%s has no version yet, so there is no next one; run `gh optivem use-case stories %s` without --%s to start V1", id, id, NextVersionFlag)
	case last == nil:
		return UseCaseVersion{UseCase: id, Number: 1}, nil
	case last.Closed && !next:
		return UseCaseVersion{}, fmt.Errorf("%s is closed (#%d), so no story was created; to start V%d, run `gh optivem use-case stories %s --%s`", last, last.Epic, last.Number+1, id, NextVersionFlag)
	case last.Closed:
		return UseCaseVersion{UseCase: id, Number: last.Number + 1}, nil
	}
	stories, err := p.storiesOf(ctx, *last)
	switch {
	case err != nil:
		return UseCaseVersion{}, err
	case ticketstatus.VersionDone(stories):
		return UseCaseVersion{}, fmt.Errorf("every story of %s is closed, but its epic #%d is still open, so no story was created; close it on GitHub, then run `gh optivem use-case stories %s --%s` to start V%d", last, last.Epic, id, NextVersionFlag, last.Number+1)
	case next && len(stories) > 0:
		return UseCaseVersion{}, fmt.Errorf("%s is still open (#%d), so V%d can't start yet; run `gh optivem use-case stories %s` without --%s to add stories to V%d, or close the epic first", last, last.Epic, last.Number+1, id, NextVersionFlag, last.Number)
	}
	return *last, nil
}

// ensure makes sure that the version has an open epic and notes it in the state
// of the drafts, so a run after a failure goes on with the same version.
func (v *storyVersion) ensure(ctx context.Context, o Options, state *draftState) error {
	if v == nil {
		return nil
	}
	again := fmt.Sprintf("fix the cause, then run `gh optivem use-case stories %s` again", v.UseCase)
	switch {
	case v.Epic == 0:
		made, err := v.tracker.createEpic(ctx, v.UseCaseVersion, v.title, v.address)
		if err != nil {
			return fmt.Errorf("the epic of %s could not be created: %w; %s", v, err, again)
		}
		v.UseCaseVersion = made
		fmt.Fprintf(o.Stdout, "Created the epic #%d of %s\n", v.Epic, v)
	case v.Closed: // its first stories were done before the rest was created
		epic, err := v.tracker.ref(v.Epic)
		if err == nil {
			err = ticketstatus.Reopen(ctx, trackerGH{v.tracker.GH}, epic)
		}
		if err != nil {
			return fmt.Errorf("the epic #%d of %s could not be reopened for the rest of its stories: %w; %s", v.Epic, v, err, again)
		}
		v.Closed = false
		fmt.Fprintf(o.Stdout, "Reopened the epic #%d of %s for the rest of its stories\n", v.Epic, v)
	}
	if state.Version == v.Number && state.Epic == v.Epic {
		return nil
	}
	state.Version, state.Epic = v.Number, v.Epic
	return state.save(o.Layout, v.UseCase)
}

// link links the story to the version's epic.
func (v *storyVersion) link(ctx context.Context, story string) error {
	if v == nil {
		return nil
	}
	if err := v.tracker.linkStory(ctx, v.UseCaseVersion, story); err != nil {
		return fmt.Errorf("link the story #%s to the epic #%d of %s: %w", story, v.Epic, v, err)
	}
	return nil
}

// in says which version stories are for.
func (v *storyVersion) in() string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf(" V%d", v.Number)
}
