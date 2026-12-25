package kickoff

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// versionsGH is a stand-in for gh with the issues of the repo o/r.
type versionsGH struct {
	t      *testing.T
	issues []*standInIssue
	fail   string // a call that has this fails
	err    string // how it fails; no network unless set
	stale  int    // the lists don't have the issues from this number on yet
	calls  []string
}

type standInIssue struct {
	title, body string
	labels      []string
	closed      bool
	reason      string
	parent      int
}

func (g *versionsGH) add(i standInIssue) int {
	g.issues = append(g.issues, &i)
	return len(g.issues)
}

func (g *versionsGH) rest(n int) string {
	i := g.issues[n-1]
	state, labels := "open", []map[string]string{}
	var reason *string
	if i.closed {
		state, reason = "closed", &i.reason
	}
	for _, l := range i.labels {
		labels = append(labels, map[string]string{"name": l})
	}
	out, err := json.Marshal(map[string]any{"id": n * 1000, "number": n, "title": i.title, "body": i.body, "state": state, "state_reason": reason, "labels": labels, "repository_url": "https://api.github.com/repos/o/r", "html_url": fmt.Sprintf("https://github.com/o/r/issues/%d", n)})
	if err != nil {
		g.t.Fatal(err)
	}
	return string(out)
}

var issuePathRe = regexp.MustCompile(`repos/o/r/issues/(\d+)(\S*)`)

func (g *versionsGH) Run(_ context.Context, stdin string, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	g.calls = append(g.calls, line)
	if g.fail != "" && strings.Contains(line+stdin, g.fail) {
		return nil, errors.New(cmp.Or(g.err, "gh: no network"))
	}
	switch {
	case strings.HasPrefix(line, "label create "):
		return nil, nil
	case strings.HasPrefix(line, "issue list "):
		return []byte(g.list(args)), nil
	case strings.HasPrefix(line, "api --method POST repos/o/r/issues "):
		var in struct {
			Title, Body string
			Labels      []string
		}
		if err := json.Unmarshal([]byte(stdin), &in); err != nil {
			g.t.Fatal(err)
		}
		return []byte(g.rest(g.add(standInIssue{title: in.Title, body: in.Body, labels: in.Labels}))), nil
	}
	m := issuePathRe.FindStringSubmatch(line)
	if m == nil {
		g.t.Fatalf("not expected: gh %s", line)
	}
	n, _ := strconv.Atoi(m[1])
	i := g.issues[n-1]
	value := func(name string) string {
		_, v, _ := strings.Cut(args[len(args)-1], name+"=")
		return v
	}
	switch rest, _, _ := strings.Cut(m[2], "?"); {
	case rest == "/parent" && i.parent == 0:
		return nil, errors.New("gh: Not Found (HTTP 404)")
	case rest == "/parent":
		return []byte(g.rest(i.parent)), nil
	case rest == "/sub_issues" && strings.Contains(line, "POST"):
		id, _ := strconv.Atoi(value("sub_issue_id"))
		g.issues[id/1000-1].parent = n
	case rest == "/sub_issues":
		var out []string
		for at, s := range g.issues {
			if s.parent == n {
				out = append(out, g.rest(at+1))
			}
		}
		return []byte(strings.Join(out, "\n")), nil
	case rest == "/labels":
		i.labels = append(i.labels, value("labels[]"))
	case strings.Contains(line, "state=closed"):
		i.closed, i.reason = true, "completed"
	case strings.Contains(line, "state=open"):
		i.closed = false
	}
	return []byte(g.rest(n)), nil
}

func (g *versionsGH) list(args []string) string {
	label, state := args[slices.Index(args, "--label")+1], args[slices.Index(args, "--state")+1]
	out := []map[string]any{}
	for n, i := range g.issues {
		if g.stale > 0 && n+1 >= g.stale || !slices.Contains(i.labels, label) || state == "open" && i.closed {
			continue
		}
		var labels []map[string]string
		for _, l := range i.labels {
			labels = append(labels, map[string]string{"name": l})
		}
		row := map[string]any{"number": n + 1, "title": i.title, "body": i.body, "state": "OPEN", "stateReason": "", "labels": labels}
		if i.closed {
			row["state"], row["stateReason"] = "CLOSED", strings.ToUpper(i.reason)
		}
		out = append(out, row)
	}
	data, err := json.Marshal(out)
	if err != nil {
		g.t.Fatal(err)
	}
	return string(data)
}

// epics are "number title [open|closed]: its stories" of each epic.
func (g *versionsGH) epics() string {
	var out []string
	for n, i := range g.issues {
		if !slices.Contains(i.labels, ticketstatus.UseCaseVersionLabel) {
			continue
		}
		state := "open"
		if i.closed {
			state = "closed"
		}
		row := fmt.Sprintf("%s [%s]:", i.title, state)
		for _, s := range g.issues {
			if s.parent == n+1 {
				row += " " + s.title + ","
			}
		}
		out = append(out, row)
	}
	return strings.Join(out, "\n")
}

func (g *versionsGH) close(reason string, titles ...string) {
	for _, i := range g.issues {
		if slices.Contains(titles, i.title) {
			i.closed, i.reason = true, reason
		}
	}
}

const (
	v1Open   = "UC-003 Book Class: V1 [open]: Book a class, Refuse a full class,"
	v1Closed = "UC-003 Book Class: V1 [closed]: Book a class, Refuse a full class,"
)

// newVersionFlow is a project with a GitHub tracker and the approved UC-003.
func newVersionFlow(t *testing.T) (*useCaseFlow, *versionsGH) {
	t.Helper()
	f, gh := newUseCaseFlow(t), &versionsGH{t: t}
	f.Publisher = GitHubPublisher{GH: gh, Repo: "o/r"}
	f.FileURL = func(rel string) (string, error) { return "https://github.com/o/app/blob/HEAD/" + rel, nil }
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	return f, gh
}

func (g *versionsGH) want(want ...string) {
	g.t.Helper()
	if got := g.epics(); got != strings.Join(want, "\n") {
		g.t.Errorf("epics:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

func TestVersions_TheFirstStoriesMakeTheEpicOfV1(t *testing.T) {
	f, gh := newVersionFlow(t)
	out := f.mustRun(t, RunUseCaseStories, "UC-003", "")
	gh.want(v1Open)
	if !strings.Contains(out, "2 stories of UC-003 V1 ready") || !strings.Contains(out, "Created the epic #1 of UC-003 V1") {
		t.Errorf("not said:\n%s", out)
	}
	if want := "<!-- gh-optivem use-case-version: UC-003 V1 -->\nUC-003 [Book Class](https://github.com/o/app/blob/HEAD/docs/use-cases/UC-003-book.md)\n"; gh.issues[0].body != want {
		t.Errorf("body %q", gh.issues[0].body)
	}
	if got := strings.Join(gh.issues[0].labels, ","); got != "epic,use-case-version" {
		t.Errorf("labels %s", got)
	}
	// The epic is in no list of stories, not even with their label.
	gh.issues[0].labels = append(gh.issues[0].labels, StoryLabel)
	p := f.Publisher.(GitHubPublisher)
	existing, err1 := p.Existing(t.Context())
	open, err2 := p.Open(t.Context())
	stories, err3 := p.Stories(t.Context())
	if len(existing) != 2 || len(open) != 2 || len(stories) != 2 || errors.Join(err1, err2, err3) != nil {
		t.Errorf("%v %v %v %v", existing, open, stories, errors.Join(err1, err2, err3))
	}
}

func TestVersions_ARunThatWasCutShortIsFinishedInTheSameVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		fail string
		want []string // in the error
		left string   // the epics after the failure
	}{
		"the epic":          {"V1", []string{"the epic of UC-003 V1 could not be created", "no network"}, ""},
		"the first link":    {"sub_issue_id=2000", []string{"1 of 2 stories created", "link the story #2 to the epic #1 of UC-003 V1", "no network"}, "UC-003 Book Class: V1 [open]:"},
		"the second story":  {"Refuse a full class", []string{"1 of 2 stories created", "no network"}, "UC-003 Book Class: V1 [open]: Book a class,"},
		"the second status": {"issues/3 -f status", []string{"2 of 2 stories created", "no network"}, "UC-003 Book Class: V1 [open]: Book a class,"},
	} {
		t.Run(name, func(t *testing.T) {
			f, gh := newVersionFlow(t)
			gh.fail = tc.fail
			_, err := f.run(RunUseCaseStories, "UC-003", "")
			wantRefusal(t, err, append(tc.want, "gh optivem use-case stories UC-003")...)
			if tc.left == "" {
				gh.want()
			} else {
				gh.want(tc.left)
			}
			gh.fail = ""
			f.mustRun(t, RunUseCaseStories, "UC-003", "")
			gh.want(v1Open)
		})
	}
}

// Its first story was built, and the epic closed with it, before the rest was
// created.
func TestVersions_AnEpicThatClosedTooEarlyIsReopened(t *testing.T) {
	f, gh := newVersionFlow(t)
	gh.fail = "Refuse a full class"
	if _, err := f.run(RunUseCaseStories, "UC-003", ""); err == nil {
		t.Fatal("no error")
	}
	gh.fail = ""
	gh.close("completed", "Book a class")
	out := f.mustRun(t, RunNarrative, "UC-003", "")
	gh.want("UC-003 Book Class: V1 [open]: Book a class,") // not done, stories are missing
	if !strings.Contains(out, "The epic #1 of UC-003 V1 stays open: its stories are closed, but 1 more") {
		t.Errorf("not said:\n%s", out)
	}
	gh.close("completed", "UC-003 Book Class: V1")
	if out := f.mustRun(t, RunUseCaseStories, "UC-003", ""); !strings.Contains(out, "Reopened the epic #1") {
		t.Errorf("not said:\n%s", out)
	}
	gh.want(v1Open)
}

// Every story was created, and only a later step failed: the drafts that are left
// must not hold the version open.
func TestVersions_LeftoverDraftsDoNotKeepAVersionOpen(t *testing.T) {
	for name, fail := range map[string]string{"status": "issues/3 -f status", "link": "sub_issue_id=3000"} {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, changed since: %v", name, changed), func(t *testing.T) {
				f, gh := newVersionFlow(t)
				gh.fail = fail
				_, err := f.run(RunUseCaseStories, "UC-003", "")
				wantRefusal(t, err, "2 of 2 stories created")
				gh.fail = ""

				f.NextVersion = true // while they are open
				_, err = f.run(RunUseCaseStories, "UC-003", "")
				wantRefusal(t, err, "already has open stories")
				gh.issues[2].parent = 0
				f.NextVersion = false

				gh.close("completed", "Book a class", "Refuse a full class")
				if changed {
					f.Feedback = "also show the price"
				}
				answers := ""
				if changed {
					answers = "y\n"
				}
				if out := f.mustRun(t, RunNarrative, "UC-003", answers); !strings.Contains(out, "closed its epic #1") {
					t.Errorf("not closed:\n%s", out)
				}
				f.Feedback = ""
				gh.want(v1Closed)

				_, err = f.run(RunUseCaseStories, "UC-003", "")
				wantRefusal(t, err, "UC-003 V1 is closed (#1)", "--next-version")
				gh.want(v1Closed)
				f.NextVersion = true
				f.mustRun(t, RunUseCaseStories, "UC-003", "")
				gh.want(v1Closed, strings.Replace(v1Open, "V1", "V2", 1))
			})
		}
	}
}

// A new epic can be missing in the lists of issues for a while.
func TestVersions_AStaleListMakesNoSecondEpic(t *testing.T) {
	cutShort := func(t *testing.T) (*useCaseFlow, *versionsGH) {
		f, gh := newVersionFlow(t)
		gh.stale, gh.fail = 1, `"type":"Story"`
		if _, err := f.run(RunUseCaseStories, "UC-003", ""); err == nil {
			t.Fatal("no error")
		}
		gh.fail = ""
		return f, gh
	}
	f, gh := cutShort(t)
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	gh.want(v1Open)

	for name, tc := range map[string]struct {
		err   string
		epics int
	}{
		"unread":    {"gh: Forbidden (HTTP 403)", 1},
		"deleted":   {"gh: This issue was deleted (HTTP 410)", 2},
		"not found": {"gh: Not Found (HTTP 404)", 2},
	} {
		t.Run(name, func(t *testing.T) {
			f, gh := cutShort(t)
			gh.fail, gh.err = "api repos/o/r/issues/1", tc.err
			_, err := f.run(RunUseCaseStories, "UC-003", "")
			if tc.epics == 1 {
				wantRefusal(t, err, "read the epic #1 of UC-003 V1", "403")
			} else if err != nil {
				t.Error(err)
			}
			if got := strings.Count(gh.epics(), "UC-003 Book Class: V1"); got != tc.epics {
				t.Errorf("%d epics:\n%s", got, gh.epics())
			}
		})
	}
}

// A new story can be missing in the list of open stories for a while, which does
// not make it a closed one.
func TestVersions_AStaleListMakesNoSecondStory(t *testing.T) {
	cutShort := func(t *testing.T) (*useCaseFlow, *versionsGH) {
		f, gh := newVersionFlow(t)
		gh.fail = "sub_issue_id=3000"
		_, err := f.run(RunUseCaseStories, "UC-003", "")
		wantRefusal(t, err, "2 of 2 stories created")
		gh.stale, gh.fail = 1, ""
		return f, gh
	}
	f, gh := cutShort(t)
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	gh.want(v1Open)
	if len(gh.issues) != 3 {
		t.Errorf("%d issues, want the epic and its two stories", len(gh.issues))
	}

	f, gh = cutShort(t)
	gh.fail, gh.err = "api repos/o/r/issues/2", "gh: Forbidden (HTTP 403)"
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "read the story #2", "403")
	if len(gh.issues) != 3 {
		t.Errorf("%d issues after a failed read, want 3", len(gh.issues))
	}
}

func TestVersions_AMissingLinkOfAnOpenStoryIsAdded(t *testing.T) {
	f, gh := newVersionFlow(t)
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	gh.issues[2].parent = 0
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "already has open stories")
	gh.want(v1Open)

	gh.issues[2].parent, gh.fail = 0, "sub_issue_id"
	_, err = f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "the story #3 could not be linked to the epic #1 of UC-003 V1", "no network")
}

func TestVersions_TheNextOneStartsOnlyWhenAsked(t *testing.T) {
	f, gh := newVersionFlow(t)
	f.NextVersion = true
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "UC-003 has no version yet", "without --next-version")
	f.NextVersion = false
	f.mustRun(t, RunUseCaseStories, "UC-003", "")

	// Closed by hand: the next command closes the epic, and creates nothing.
	gh.close("completed", "Book a class", "Refuse a full class")
	out, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "UC-003 V1 is closed (#1), so no story was created", "gh optivem use-case stories UC-003 --next-version")
	if !strings.Contains(out, "UC-003 V1 is done: closed its epic #1.") || len(gh.issues) != 3 || len(f.ran) != 2 {
		t.Errorf("%d issues, ran %v\n%s", len(gh.issues), f.ran, out)
	}
	gh.want(v1Closed)

	// Cut short after the epic, the option does not start V3.
	f.NextVersion = true
	gh.fail = `"type":"Story"`
	if _, err = f.run(RunUseCaseStories, "UC-003", ""); err == nil {
		t.Fatal("no error")
	}
	gh.fail = ""
	out = f.mustRun(t, RunUseCaseStories, "UC-003", "")
	v2 := strings.Replace(v1Open, "V1", "V2", 1)
	gh.want(v1Closed, v2)
	if !strings.Contains(out, "V2 are not all created yet") {
		t.Errorf("not said:\n%s", out)
	}
}

func TestVersions_NewStoriesGoToTheOpenVersion(t *testing.T) {
	f, gh := newVersionFlow(t)
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	gh.close("not_planned", "Book a class", "Refuse a full class") // nothing was built, so V1 is not done
	f.NextVersion = true
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "UC-003 V1 is still open (#1), so V2 can't start yet", "without --next-version")
	f.NextVersion = false
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	gh.want(v1Open + " Book a class, Refuse a full class,")
}

// A list that can't be read, or an epic it can't place, is never "no epic".
func TestVersions_AFailedReadMakesNoSecondEpic(t *testing.T) {
	marker := func(v string) string { return "<!-- gh-optivem use-case-version: " + v + " -->" }
	epic := func(body string) standInIssue {
		return standInIssue{title: "e", body: body, labels: []string{ticketstatus.UseCaseVersionLabel}}
	}
	for name, tc := range map[string]struct {
		fail   string
		issues []standInIssue
		want   string
	}{
		"no network":       {"--label use-case-version", nil, "no network"},
		"no marker":        {"", []standInIssue{epic("edited")}, "issue #1 of o/r has the label"},
		"two for one":      {"", []standInIssue{epic(marker("UC-003 V1")), epic(marker("UC-003 V1"))}, "two epics for UC-003 V1, #1 and #2"},
		"stories unread":   {"/sub_issues", []standInIssue{epic(marker("UC-003 V1"))}, "no network"},
		"epic not closing": {"state=closed", []standInIssue{epic(marker("UC-003 V1")), {title: "s", closed: true, reason: "completed", parent: 1}}, "its epic #1 is still open"},
	} {
		t.Run(name, func(t *testing.T) {
			f, gh := newVersionFlow(t)
			for _, i := range tc.issues {
				gh.add(i)
			}
			gh.fail = tc.fail
			out, err := f.run(RunUseCaseStories, "UC-003", "")
			wantRefusal(t, err, tc.want)
			if len(gh.issues) != len(tc.issues) || len(f.ran) != 1 {
				t.Errorf("%d issues, ran %v", len(gh.issues), f.ran)
			}
			if tc.fail == "state=closed" && !strings.Contains(out, "Could not check or close the epic #1 of UC-003 V1: ") {
				t.Errorf("the reason is not said:\n%s", out)
			}
		})
	}
	// Closing the one that is not wanted settles two for one version.
	gh := &versionsGH{t: t}
	gh.add(epic(marker("UC-003 V1")))
	unwanted := epic(marker("UC-003 V1"))
	unwanted.closed, unwanted.reason = true, "not_planned"
	gh.add(unwanted)
	got, err := GitHubPublisher{GH: gh, Repo: "o/r"}.Versions(t.Context())
	if err != nil || len(got) != 1 || got[0].Epic != 1 {
		t.Errorf("%+v %v", got, err)
	}
}

func TestVersions_KickoffClosesAnEpicWhoseStoriesAreDone(t *testing.T) {
	f, gh := newVersionFlow(t)
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	kickoff := func(ctx context.Context, o Options, _ string) error {
		o.Interactive = false
		return Run(ctx, o)
	}
	f.mustRun(t, kickoff, "", "")
	gh.want(v1Open)
	gh.close("completed", "Book a class", "Refuse a full class")
	gh.fail = "state=closed"
	if out := f.mustRun(t, kickoff, "", ""); !strings.Contains(out, "no network") {
		t.Errorf("not said:\n%s", out)
	}
	gh.fail = ""
	f.mustRun(t, kickoff, "", "")
	gh.want(v1Closed)
}

func TestVersions_AMarkdownBoardHasNone(t *testing.T) {
	f := newUseCaseFlow(t)
	f.Publisher = MarkdownPublisher{BoardDir: t.TempDir()}
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	f.NextVersion = true
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "--next-version needs a project with a GitHub tracker")
	f.NextVersion = false
	out := f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if strings.Contains(out, "V1") || strings.Contains(out, "epic") {
		t.Errorf("a version is named:\n%s", out)
	}
}

func TestVersions_TheStateIsAboutTheLastOne(t *testing.T) {
	built := StoryTicket{ID: "#2", Covers: []string{"UC-001.1"}, Closed: true}
	open := StoryTicket{ID: "#4", Covers: []string{"UC-001.2"}, Status: PublishStatus}
	built2 := StoryTicket{ID: "#5", Covers: []string{"UC-001.2"}, Closed: true}
	started := open
	started.Status = "Code In Progress"
	v1 := UseCaseVersion{UseCase: "UC-001", Number: 1, Epic: 1}
	v1Done, v2 := v1, UseCaseVersion{UseCase: "UC-001", Number: 2, Epic: 3, Stories: []string{"#4", "#5"}}
	v1Done.Closed = true
	v2Done := v2
	v2Done.Closed = true
	for name, tc := range map[string]struct {
		tickets  []StoryTicket
		versions []UseCaseVersion
		version  int
		want     UseCaseState
	}{
		"no version":                 {[]StoryTicket{built, open}, nil, 0, UseCaseBuilding},
		"V1 building":                {[]StoryTicket{built, open}, []UseCaseVersion{v1}, 1, UseCaseBuilding},
		"V1 done, a new criterion":   {[]StoryTicket{built}, []UseCaseVersion{v1Done}, 1, UseCaseDone},
		"V2 written, V1 not counted": {[]StoryTicket{built, open}, []UseCaseVersion{v1Done, v2}, 2, UseCaseStories},
		"V2 building":                {[]StoryTicket{built, started}, []UseCaseVersion{v1Done, v2}, 2, UseCaseBuilding},
		"V2 partly":                  {[]StoryTicket{built, built2, open}, []UseCaseVersion{v1Done, v2}, 2, UseCaseBuilding},
		"V2 without a story":         {[]StoryTicket{built}, []UseCaseVersion{v1Done, v2}, 2, UseCaseNone},
		"V2 done":                    {[]StoryTicket{built, built2}, []UseCaseVersion{v1Done, v2Done}, 2, UseCaseDone},
		"V2 done, a story reopened":  {[]StoryTicket{built, started}, []UseCaseVersion{v1Done, v2Done}, 2, UseCaseBuilding},
	} {
		t.Run(name, func(t *testing.T) {
			l := Layout{Root: t.TempDir()}
			write(t, l.Root, l.DiagramFile(), stateDiagram)
			write(t, l.Root, "docs/use-cases/UC-001-place-order.md", narrativeOf("UC-001")+"- UC-001.3: New.\n")
			got, unclear, err := ProgressOfUseCases(l, tc.tickets, tc.versions)
			if err != nil || len(unclear) > 0 || got[0].State != tc.want || got[0].Version != tc.version || got[1].Version != 0 {
				t.Errorf("%+v %v %v", got, unclear, err)
			}
		})
	}
}

func TestVersions_OnlyABuiltOneCountsAsFinished(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, l.DiagramFile(), stateDiagram)
	v := func(n int, closed, dropped bool) UseCaseVersion {
		return UseCaseVersion{UseCase: "UC-001", Number: n, Closed: closed, Dropped: dropped}
	}
	for name, tc := range map[string]struct {
		versions []UseCaseVersion
		want     int
	}{
		"V1 built":            {[]UseCaseVersion{v(1, true, false), v(2, false, false)}, 1},
		"V1 dropped":          {[]UseCaseVersion{v(1, true, true), v(2, false, false)}, 0},
		"V2 dropped after V1": {[]UseCaseVersion{v(1, true, false), v(2, true, true), v(3, false, false)}, 1},
		"the last one":        {[]UseCaseVersion{v(1, true, false)}, 0},
	} {
		got, _, err := ProgressOfUseCases(l, nil, tc.versions)
		if err != nil || got[0].Finished != tc.want {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestVersions_ReadsTheStoriesOnlyWhereTheyDecide(t *testing.T) {
	gh := &versionsGH{t: t}
	for _, v := range []string{"UC-001 V1", "UC-001 V2", "UC-002 V1"} {
		gh.add(standInIssue{body: "<!-- gh-optivem use-case-version: " + v + " -->", labels: []string{ticketstatus.UseCaseVersionLabel}, closed: v == "UC-001 V1", reason: "completed"})
	}
	gh.add(standInIssue{title: "s", parent: 2})
	got, err := GitHubPublisher{GH: gh, Repo: "o/r"}.Versions(t.Context())
	if err != nil || len(got) != 3 || strings.Join(got[1].Stories, ",") != "#4" || len(gh.calls) != 2 {
		t.Errorf("%+v %v\n%s", got, err, strings.Join(gh.calls, "\n"))
	}
}
