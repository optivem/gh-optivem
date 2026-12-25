package ticketstatus

// The epic of a use case version (optivem/gh-optivem#654): kickoff creates it
// with the version's stories as sub-issues, and it closes when they are done.

import (
	"context"
	"fmt"
	"strings"

	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// The labels of the epic of a use case version. EpicLabel is what `tickets`
// knows any epic by; UseCaseVersionLabel tells this kind from the others.
const (
	EpicLabel           = "epic"
	UseCaseVersionLabel = "use-case-version"
)

// Dropped reports whether the issue was closed without being built.
func (l Linked) Dropped() bool {
	return l.State == "closed" && l.StateReason != nil && *l.StateReason != "" && *l.StateReason != "completed"
}

// SubIssues are the sub-issues of an issue.
func SubIssues(ctx context.Context, gh ghtracker.GhRunner, ref Ref) ([]Linked, error) {
	subs, err := linkedIssues(ctx, linkRunner(gh), ref, "/sub_issues", "sub-issues")
	if err != nil {
		return nil, err
	}
	for _, s := range subs {
		if s.State != "open" && s.State != "closed" {
			return nil, fmt.Errorf("ticketstatus: %s, a sub-issue of %s, has an unexpected state %q", s.Ref, ref, s.State)
		}
	}
	return subs, nil
}

// VersionDone reports whether a version with these stories is done: none is
// open, and at least one was built.
func VersionDone(stories []Linked) bool {
	built := false
	for _, s := range stories {
		if s.State != "closed" {
			return false
		}
		built = built || !s.Dropped()
	}
	return built
}

// CloseVersionOf closes the open version epic that a story just closed as
// completed belongs to, when that was its last open story. epic is "" when
// nothing was closed.
func CloseVersionOf(ctx context.Context, gh ghtracker.GhRunner, story Ref) (epic string, err error) {
	gh = linkRunner(gh)
	parent, iss, found, err := parentOf(ctx, gh, story)
	if err != nil || !found || !iss.hasAnyLabel(UseCaseVersionLabel) || iss.State == "closed" {
		return "", err
	}
	stories, err := SubIssues(ctx, gh, parent)
	if err != nil {
		return "", err
	}
	for i, s := range stories { // the listing may not know yet that it is closed
		if strings.EqualFold(s.Ref, story.String()) {
			stories[i].State, stories[i].StateReason = "closed", nil
		}
	}
	if !VersionDone(stories) {
		return "", nil
	}
	return parent.String(), Close(ctx, gh, parent)
}
