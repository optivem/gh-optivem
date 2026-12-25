package kickoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	trackergithub "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
	"github.com/optivem/gh-optivem/internal/spec"
)

// How far a use case is, from its story tickets.
type UseCaseState string

const (
	UseCaseNone     UseCaseState = "none"     // no story yet
	UseCaseStories  UseCaseState = "stories"  // its stories are written, none is started
	UseCaseBuilding UseCaseState = "building" // a story is started, or a part is built
	UseCaseDone     UseCaseState = "done"     // every story is done and nothing is left to write one for
)

// StoryTicket is a story ticket with how far it is.
type StoryTicket struct {
	ID     string
	Covers []string // as in Created
	Closed bool
	// Dropped is a ticket closed without being built.
	Dropped bool
	// Status is the canonical status of an open ticket, "" when it has none yet.
	Status string
	// Unclear says why the status of an open ticket can't be told, "" when it can.
	Unclear string
}

// StoryTickets is a tracker that can tell how far the story tickets are.
type StoryTickets interface {
	Stories(ctx context.Context) ([]StoryTicket, error)
	Versions(ctx context.Context) ([]UseCaseVersion, error)
}

// storyLimit is how many tickets one listing reads.
const storyLimit = 500

// Stories lists every kickoff issue, open or closed, with one call.
func (p GitHubPublisher) Stories(ctx context.Context) ([]StoryTicket, error) {
	issues, err := p.issues(ctx, "all")
	if err != nil {
		return nil, err
	}
	if len(issues) >= storyLimit { // a story that is not in the list would give a wrong state
		return nil, fmt.Errorf("%s has %d or more issues with the label %q, more than can be read", p.Repo, storyLimit, StoryLabel)
	}
	var out []StoryTicket
	for _, i := range issues {
		t := StoryTicket{ID: fmt.Sprintf("#%d", i.Number), Covers: ticketCovers(i.Body)}
		switch {
		case strings.EqualFold(i.State, "CLOSED"):
			t.Closed = true
			t.Dropped = i.StateReason != "" && !strings.EqualFold(i.StateReason, "COMPLETED")
		case strings.EqualFold(i.State, "OPEN"):
			t.Status, t.Unclear = openStatus(i)
		default:
			return nil, fmt.Errorf("issue #%d of %s has the unknown state %q", i.Number, p.Repo, i.State)
		}
		out = append(out, t)
	}
	return out, nil
}

// openStatus reads the status label of an open issue.
func openStatus(i ghIssue) (status, unclear string) {
	var labels []string
	for _, l := range i.Labels {
		if strings.HasPrefix(l.Name, trackergithub.StatusLabelPrefix) {
			labels = append(labels, l.Name)
		}
	}
	switch len(labels) {
	case 0:
		return "", ""
	case 1:
		if status, ok := trackergithub.StatusOfLabel(labels[0]); ok {
			return status, ""
		}
		return "", fmt.Sprintf("its status label %q is unknown", labels[0])
	}
	return "", "it has more than one status label: " + strings.Join(labels, ", ")
}

// started reports whether an open story is past the status it is created in.
func (t StoryTicket) started() bool {
	return slices.Index(tracker.Statuses, t.Status) > slices.Index(tracker.Statuses, PublishStatus)
}

// UseCaseProgress is one use case of the diagram with how far it is.
type UseCaseProgress struct {
	ID     string       `json:"id"`
	Titles []string     `json:"titles,omitempty"` // as the diagram file names it
	State  UseCaseState `json:"state,omitempty"`  // "" when it can't be told
	// Version is the last version, which State is about; 0 when it has none.
	Version int `json:"version,omitempty"`
	// Finished is the latest version before that one that was built; 0 for none.
	Finished int `json:"finished,omitempty"`
}

// NumberedUseCases reports whether there is a diagram with use cases, so there
// can be stories.
func NumberedUseCases(l Layout) (bool, error) {
	ids, err := diagramUseCases(l)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return len(ids) > 0, err
}

// ProgressOfUseCases tells for each use case of the diagram how far it is by
// tickets, and in its last version when it has versions. unclear says why a use
// case has no state, one sentence each.
func ProgressOfUseCases(l Layout, tickets []StoryTicket, versions []UseCaseVersion) (useCases []UseCaseProgress, unclear []string, err error) {
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	stories := map[string][]StoryTicket{}
	for _, t := range tickets {
		if len(t.Covers) == 0 && !t.Closed {
			unclear = append(unclear, fmt.Sprintf("The story %s names no use case, so it counts for none.", t.ID))
		}
		var ids []string
		for _, criterion := range t.Covers {
			id, _, _ := strings.Cut(criterion, ".")
			ids = append(ids, id)
		}
		for _, id := range uniqueSorted(ids) {
			stories[id] = append(stories[id], t)
		}
	}
	titles := useCaseTitles(string(data))
	for _, id := range spec.ParseUseCaseDiagram(string(data)).UseCases() {
		u := UseCaseProgress{ID: id, Titles: titles[id]}
		var why string
		last := latestVersion(versions, id)
		if last != nil {
			u.Version = last.Number
			for _, v := range versions {
				if v.UseCase == id && v.done() && v.Number < last.Number {
					u.Finished = max(u.Finished, v.Number)
				}
			}
		}
		if u.State, why = versionState(l, id, stories[id], last); why != "" {
			unclear = append(unclear, fmt.Sprintf("The state of %s can't be told: %s.", id, why))
		}
		useCases = append(useCases, u)
	}
	return useCases, unclear, nil
}

// versionState is the state of one use case in its last version, or why there is
// none. Without a version all its stories count.
func versionState(l Layout, id string, all []StoryTicket, last *UseCaseVersion) (state UseCaseState, why string) {
	if last == nil {
		return useCaseState(l, id, all, all)
	}
	// An open story is always for the last version, also when its link is missing.
	open := func(t StoryTicket) bool { return !t.Closed }
	if last.done() && !slices.ContainsFunc(all, open) {
		return UseCaseDone, ""
	}
	stories := all
	if last.Number > 1 {
		stories = slices.DeleteFunc(slices.Clone(all), func(t StoryTicket) bool { return !open(t) && !slices.Contains(last.Stories, t.ID) })
	}
	return useCaseState(l, id, stories, all)
}

// useCaseState is the state of one use case by the given stories, or why there is
// none. A criterion that any of all its stories covers is not left to be written.
func useCaseState(l Layout, id string, stories, all []StoryTicket) (state UseCaseState, why string) {
	covered := map[string]bool{}
	for _, t := range all {
		if !t.Dropped {
			for _, c := range t.Covers {
				covered[c] = true
			}
		}
	}
	open, closed, building := 0, 0, false
	for _, t := range stories {
		switch {
		case t.Dropped:
			continue
		case t.Closed:
			closed++
		default:
			open++
			building = building || t.started()
			if t.Unclear != "" {
				why = t.ID + ": " + t.Unclear
			}
		}
	}
	switch {
	case building || open > 0 && closed > 0:
		return UseCaseBuilding, ""
	case why != "":
		return "", why
	case open > 0:
		return UseCaseStories, ""
	case closed == 0:
		return UseCaseNone, ""
	}
	// Building a story deletes its criteria from the narrative. One that is left
	// there and in no story is still to be built.
	file, err := useCaseFile(l, id)
	if err != nil {
		return "", err.Error()
	}
	if file == "" {
		return UseCaseDone, ""
	}
	uc, err := parseUseCase(l, id, file)
	if err != nil {
		return "", err.Error()
	}
	for c := range spec.CriterionIDs([]spec.UseCase{uc}) {
		if !covered[c] {
			return UseCaseBuilding, ""
		}
	}
	return UseCaseDone, ""
}

var (
	titleInTable = regexp.MustCompile(`(?m)^\s*\|\s*(UC-\d+)[ \t:]+([^|\n]+?)\s*\|`)
	titleInNode  = regexp.MustCompile(`[(\[{"](UC-\d+)[ \t:]+([^()\[\]{}"\n]+?)\s*["\])}]`)
)

// useCaseTitles are the titles the diagram file gives each use case: in its
// table and in its diagrams.
func useCaseTitles(diagram string) map[string][]string {
	out := map[string][]string{}
	diagram = strings.ReplaceAll(diagram, "\r\n", "\n")
	for _, re := range []*regexp.Regexp{titleInTable, titleInNode} {
		for _, m := range re.FindAllStringSubmatch(diagram, -1) {
			if !slices.Contains(out[m[1]], m[2]) {
				out[m[1]] = append(out[m[1]], m[2])
			}
		}
	}
	return out
}

// issues lists the kickoff issues in state (open, closed or all). The epic of a
// version is no story, also when somebody gave it the label of one.
func (p GitHubPublisher) issues(ctx context.Context, state string) ([]ghIssue, error) {
	issues, err := p.labelled(ctx, StoryLabel, state)
	return slices.DeleteFunc(issues, func(i ghIssue) bool {
		for _, l := range i.Labels {
			if l.Name == ticketstatus.UseCaseVersionLabel {
				return true
			}
		}
		return false
	}), err
}

// labelled lists the issues with the label in state (open, closed or all).
func (p GitHubPublisher) labelled(ctx context.Context, label, state string) ([]ghIssue, error) {
	out, err := p.GH.Run(ctx, "", "issue", "list", "--repo", p.Repo, "--label", label, "--state", state, "--limit", fmt.Sprint(storyLimit), "--json", "number,title,url,body,state,stateReason,labels")
	if err != nil {
		return nil, err
	}
	var issues []ghIssue
	if err := json.Unmarshal(out, &issues); err != nil {
		return nil, fmt.Errorf("parse gh issue list: %w", err)
	}
	return issues, nil
}
