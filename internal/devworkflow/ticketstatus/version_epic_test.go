package ticketstatus

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// epicGh answers the parent and the sub-issues of a story and records a close.
type epicGh struct {
	parent, subs string
	fail         string
	closed       bool
}

func (g *epicGh) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	switch {
	case g.fail != "" && strings.Contains(line, g.fail):
		return nil, errors.New("gh: HTTP 403: forbidden")
	case strings.HasSuffix(line, "issues/5/parent") && g.parent == "":
		return nil, errors.New("gh: Not Found (HTTP 404)")
	case strings.HasSuffix(line, "issues/5/parent"):
		return []byte(g.parent), nil
	case strings.Contains(line, "issues/9/sub_issues"):
		return []byte(g.subs), nil
	case strings.Contains(line, "PATCH repos/o/r/issues/9 -f state=closed"):
		g.closed = true
		return []byte(`{}`), nil
	}
	return nil, errors.New("not expected: " + line)
}

func TestCloseVersionOf(t *testing.T) {
	issue := func(n, state, reason, label string) string {
		return `{"number":` + n + `,"state":"` + state + `","state_reason":` + reason + `,"labels":[{"name":"` + label + `"}],"repository_url":"https://api.github.com/repos/o/r"}`
	}
	epic := issue("9", "open", "null", UseCaseVersionLabel)
	stale := issue("5", "open", "null", "kickoff") // the listing does not know yet that it is closed
	for name, tc := range map[string]struct {
		parent string
		subs   []string
		fail   string
		closed bool
		err    string
	}{
		"the last story":       {parent: epic, subs: []string{stale, issue("6", "closed", `"completed"`, "")}, closed: true},
		"the rest was dropped": {parent: epic, subs: []string{stale, issue("6", "closed", `"not_planned"`, "")}, closed: true},
		"one is open":          {parent: epic, subs: []string{stale, issue("6", "open", "null", "")}},
		"no parent":            {},
		"another epic":         {parent: issue("9", "open", "null", EpicLabel)},
		"closed already":       {parent: issue("9", "closed", `"completed"`, UseCaseVersionLabel)},
		"parent unread":        {parent: epic, fail: "/parent", err: "403"},
		"stories unread":       {parent: epic, fail: "/sub_issues", err: "403"},
		"epic not closed":      {parent: epic, subs: []string{stale}, fail: "PATCH", err: "close o/r#9"},
		"unknown state":        {parent: epic, subs: []string{issue("6", "paused", "null", "")}, err: "unexpected state"},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &epicGh{parent: tc.parent, subs: strings.Join(tc.subs, "\n"), fail: tc.fail}
			got, err := CloseVersionOf(context.Background(), gh, Ref{"o", "r", 5})
			if gh.closed != tc.closed || tc.closed && got != "o/r#9" || !tc.closed && tc.err == "" && got != "" {
				t.Errorf("closed %v, got %q", gh.closed, got)
			}
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("err %v, want %q", err, tc.err)
			}
		})
	}
}

func TestVersionDone(t *testing.T) {
	dropped := "duplicate"
	if VersionDone(nil) || VersionDone([]Linked{{State: "closed", StateReason: &dropped}}) || !VersionDone([]Linked{{State: "closed"}}) {
		t.Error("a version is done when a story was built and none is open")
	}
}
