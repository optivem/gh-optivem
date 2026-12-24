package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// restFakeGh answers `gh api` by the first route whose key is the REST path of
// the call; writes are recorded and answered with {}. An unknown read is a 404.
type restFakeGh struct {
	routes map[string]string
	fail   map[string]error // substring of argv -> error
	calls  []string
}

func (f *restFakeGh) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for sub, err := range f.fail {
		if strings.Contains(line, sub) {
			return nil, err
		}
	}
	for i, a := range args {
		if a == "-X" && args[i+1] != "GET" {
			return []byte(`{}`), nil
		}
	}
	for _, a := range args {
		if out, ok := f.routes[a]; ok {
			return []byte(out), nil
		}
	}
	return nil, errors.New("gh api: HTTP 404: Not Found")
}

func (f *restFakeGh) writes() []string {
	var w []string
	for _, c := range f.calls {
		if strings.Contains(c, "-X ") {
			w = append(w, c)
		}
	}
	return w
}

func ticketsCliFor(gh *restFakeGh) (*ticketsCli, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &ticketsCli{gh: gh, out: &out, errOut: &errOut, currentRepo: func() (string, error) { return "o/r", nil }}, &out, &errOut
}

type fakeIssue struct {
	n                  int
	status             string // "" = none
	labels             []string
	created            string
	state              string
	association        string
	assignees          []string
	body               string
	subTotal, subDone  int
	blockedBy          int
	login, repo, title string
}

func (i fakeIssue) json() string {
	m := map[string]any{"id": 1000 + i.n, "number": i.n, "title": i.title, "body": i.body, "state": "open", "created_at": i.created, "updated_at": i.created,
		"author_association": "OWNER", "user": map[string]string{"login": i.login},
		"sub_issues_summary":         map[string]int{"total": i.subTotal, "completed": i.subDone},
		"issue_dependencies_summary": map[string]int{"blocked_by": i.blockedBy}}
	if i.title == "" {
		m["title"] = fmt.Sprintf("t%d", i.n)
	}
	if i.state != "" {
		m["state"] = i.state
	}
	if i.association != "" {
		m["author_association"] = i.association
	}
	if i.status != "" {
		m["status"] = map[string]string{"name": i.status}
	}
	labels, assignees := []map[string]string{}, []map[string]string{}
	for _, l := range i.labels {
		labels = append(labels, map[string]string{"name": l})
	}
	for _, a := range i.assignees {
		assignees = append(assignees, map[string]string{"login": a})
	}
	m["labels"], m["assignees"] = labels, assignees
	repo := i.repo
	if repo == "" {
		repo = "o/r"
	}
	m["repository_url"] = "https://api.github.com/repos/" + repo
	b, _ := json.Marshal(m)
	return string(b)
}

func lines(issues ...fakeIssue) string {
	var out []string
	for _, i := range issues {
		out = append(out, i.json())
	}
	return strings.Join(out, "\n")
}

const openList = "repos/o/r/issues?state=open&per_page=100"

func boardRoutes() map[string]string {
	return map[string]string{
		openList: lines(
			fakeIssue{n: 1, status: "Todo", created: "2026-01-01"},
			fakeIssue{n: 2, status: "Todo", created: "2026-01-02", labels: []string{"P1"}},
			fakeIssue{n: 3, status: "Todo", created: "2026-01-03", labels: []string{"run", "P0"}},
			fakeIssue{n: 4, status: "Todo", created: "2026-01-04"}, // sub-issue of epic 10
			fakeIssue{n: 5, status: "Todo", created: "2026-01-05"}, // sub-issue of the in-flight epic 11
			fakeIssue{n: 6, created: "2026-01-06", labels: []string{"human"}},
			fakeIssue{n: 7, status: "Backlog", created: "2026-01-07", association: "NONE", body: "Not before: 2.0.0"},
			fakeIssue{n: 8, status: "In progress", created: "2026-01-08"}, // sub-issue of epic 11
			fakeIssue{n: 10, status: "Backlog", created: "2025-01-01", labels: []string{"epic"}, subTotal: 1},
			fakeIssue{n: 11, status: "Backlog", created: "2025-02-01", labels: []string{"epic"}, subTotal: 2},
		),
		"repos/o/r/issues/10/sub_issues?per_page=100": lines(fakeIssue{n: 4}),
		"repos/o/r/issues/11/sub_issues?per_page=100": lines(fakeIssue{n: 5}, fakeIssue{n: 8}),
	}
}

func TestTicketsListOrdersByPriorityInFlightEpicAndAge(t *testing.T) {
	gh := &restFakeGh{routes: boardRoutes()}
	c, out, _ := ticketsCliFor(gh)
	if err := c.list(context.Background(), "", "ready", nil, false); err != nil {
		t.Fatal(err)
	}
	want := "o/r#2 #2 t2\no/r#1 #1 t1\no/r#5 #5 t5\no/r#4 #4 t4\n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
	if len(gh.writes()) != 0 {
		t.Errorf("list must not write: %v", gh.writes())
	}
}

func TestTicketsListIntakeJSON(t *testing.T) {
	c, out, _ := ticketsCliFor(&restFakeGh{routes: boardRoutes()})
	if err := c.list(context.Background(), "", "intake", nil, true); err != nil {
		t.Fatal(err)
	}
	rows := map[float64]map[string]any{}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		rows[m["number"].(float64)] = m
	}
	if len(rows) != 4 || rows[6] == nil || rows[7] == nil || rows[10] == nil {
		t.Fatalf("intake is Backlog plus no status: %v", out.String())
	}
	for _, k := range []string{"number", "title", "priority", "labels", "assignees", "created_at", "updated_at", "ref", "status", "workable",
		"open_sub_issues", "parent", "epic", "in_flight", "order", "not_before", "author_association", "outside"} {
		if _, ok := rows[6][k]; !ok {
			t.Errorf("json lacks %q: %s", k, out.String())
		}
	}
	if rows[6]["workable"] != false || rows[6]["status"] != nil {
		t.Errorf("#6 (human, no status): %v", rows[6])
	}
	if rows[7]["outside"] != true || rows[7]["workable"] != false || rows[7]["not_before"] != nil {
		t.Errorf("#7 (outside author): %v", rows[7])
	}
	if rows[10]["parent"] != true || rows[10]["workable"] != false {
		t.Errorf("#10 (epic): %v", rows[10])
	}
}

func TestTicketsListUnreadableRepoIsAnError(t *testing.T) {
	c, out, _ := ticketsCliFor(&restFakeGh{fail: map[string]error{openList: errors.New("gh api: HTTP 403")}})
	if err := c.list(context.Background(), "", "ready", nil, false); err == nil || !strings.Contains(err.Error(), "o/r") || out.Len() != 0 {
		t.Fatalf("got %v, out %q", err, out.String())
	}
	if err := c.list(context.Background(), "", "nope", nil, false); err == nil {
		t.Error("unknown status must fail")
	}
}

func TestTicketsStatus(t *testing.T) {
	gh := &restFakeGh{routes: map[string]string{"repos/x/y/issues/3": fakeIssue{n: 3, status: "In review"}.json(), "repos/o/r/issues/4": fakeIssue{n: 4}.json()}}
	c, out, _ := ticketsCliFor(gh)
	for _, ref := range []string{"x/y#3", "https://github.com/x/y/issues/3", "#4", "4"} {
		if err := c.status(context.Background(), "", ref); err != nil {
			t.Fatal(ref, err)
		}
	}
	if out.String() != "In review\nIn review\n\n\n" {
		t.Errorf("out %q", out.String())
	}
	if err := c.status(context.Background(), "", "#99"); err == nil || !strings.Contains(err.Error(), "o/r#99") {
		t.Errorf("missing issue: %v", err)
	}
}

// parents: #5 -> x/y#6 (Todo) -> o/r#7 (no status) -> o/r#8 (In review).
func moveRoutes() map[string]string {
	return map[string]string{
		"repos/o/r/issues/5":        fakeIssue{n: 5, status: "Todo"}.json(),
		"repos/o/r/issues/5/parent": fakeIssue{n: 6, repo: "x/y", status: "Todo"}.json(),
		"repos/x/y/issues/6/parent": fakeIssue{n: 7}.json(),
		"repos/o/r/issues/7/parent": fakeIssue{n: 8, status: "In review"}.json(),
	}
}

func TestTicketsMoveToInProgressMovesWaitingParents(t *testing.T) {
	gh := &restFakeGh{routes: moveRoutes()}
	c, out, _ := ticketsCliFor(gh)
	if err := c.move(context.Background(), "", "#5", "inProgress"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "o/r#5 In progress\nparent x/y#6 In progress\nparent o/r#7 In progress\n" {
		t.Errorf("out %q", out.String())
	}
	writes := gh.writes()
	if len(writes) != 3 {
		t.Fatalf("writes %v", writes)
	}
	for _, w := range writes {
		if !strings.Contains(w, "-X PATCH") || !strings.HasSuffix(w, "-f status=In progress") {
			t.Errorf("unexpected write %q", w)
		}
	}
}

func TestTicketsMoveReadyMeansTodoAndLeavesParentsAlone(t *testing.T) {
	gh := &restFakeGh{routes: moveRoutes()}
	c, _, _ := ticketsCliFor(gh)
	if err := c.move(context.Background(), "", "5", "ready"); err != nil {
		t.Fatal(err)
	}
	if w := gh.writes(); len(w) != 1 || !strings.HasSuffix(w[0], "repos/o/r/issues/5 -f status=Todo") {
		t.Errorf("writes %v", w)
	}
}

func TestTicketsMoveRefusesAStory(t *testing.T) {
	gh := &restFakeGh{routes: map[string]string{"repos/o/r/issues/5": fakeIssue{n: 5, labels: []string{"status:code-in-progress"}}.json()}}
	c, _, _ := ticketsCliFor(gh)
	err := c.move(context.Background(), "", "5", "done")
	if err == nil || !strings.Contains(err.Error(), "story") || len(gh.writes()) != 0 {
		t.Fatalf("got %v, writes %v", err, gh.writes())
	}
}

func TestTicketsMoveFailsWhenTheParentCannotBeRead(t *testing.T) {
	gh := &restFakeGh{routes: moveRoutes(), fail: map[string]error{"issues/5/parent": errors.New("gh api: HTTP 502")}}
	c, _, _ := ticketsCliFor(gh)
	err := c.move(context.Background(), "", "5", "in progress")
	if err == nil || !strings.Contains(err.Error(), "o/r#5") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("got %v", err)
	}
}

func TestTicketsEpics(t *testing.T) {
	routes := map[string]string{
		"repos/o/r/issues?state=open&labels=epic&per_page=100": lines(
			fakeIssue{n: 1, created: "2026-02-01", labels: []string{"epic"}, subTotal: 4, subDone: 1, title: "Busy"},
			fakeIssue{n: 2, created: "2026-01-01", labels: []string{"epic"}, title: "Empty"},
		),
		"repos/o/r/issues/1/sub_issues?per_page=100": lines(
			fakeIssue{n: 11, status: "Todo"}, fakeIssue{n: 12, status: "Todo", blockedBy: 1},
			fakeIssue{n: 13, status: "In progress"}, fakeIssue{n: 14, state: "closed"}),
		"repos/o/r/issues/2/sub_issues?per_page=100": "",
	}
	c, out, _ := ticketsCliFor(&restFakeGh{routes: routes})
	if err := c.epics(context.Background(), "", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	want := "o/r#2 P2 Empty | 0 / 0, not split yet\no/r#1 P2 Busy | 1 / 4 done | 1 ready | 1 in progress | 1 blocked | in flight\n"
	if out.String() != want {
		t.Errorf("got %q", out.String())
	}
	out.Reset()
	if err := c.epics(context.Background(), "", []string{"o/r"}, nil, true); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"ref":"o/r#1"`, `"number":1`, `"total":4`, `"closed":1`, `"ready":1`, `"in_progress":1`, `"in_review":0`, `"blocked":1`, `"in_flight":true`, `"created_at"`, `"priority":"P2"`, `"title":"Busy"`} {
		if !strings.Contains(out.String(), k) {
			t.Errorf("json lacks %s: %s", k, out.String())
		}
	}
	if err := c.epics(context.Background(), "", []string{"o/gone"}, nil, false); err == nil {
		t.Error("unreadable repo must fail")
	}
}

func TestTicketsListIgnoreLabelLeavesTheTicketOut(t *testing.T) {
	c, out, _ := ticketsCliFor(&restFakeGh{routes: boardRoutes()})
	if err := c.list(context.Background(), "", "ready", []string{"p1"}, false); err != nil {
		t.Fatal(err)
	}
	if want := "o/r#1 #1 t1\no/r#5 #5 t5\no/r#4 #4 t4\n"; out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
}

func TestTicketsEpicsIgnoreLabel(t *testing.T) {
	routes := map[string]string{
		"repos/o/r/issues?state=open&labels=epic&per_page=100": lines(
			fakeIssue{n: 1, created: "2026-01-01", labels: []string{"epic", "Student"}, subTotal: 1, title: "Ignored"},
			fakeIssue{n: 2, created: "2026-02-01", labels: []string{"epic"}, subTotal: 5, subDone: 2, title: "Mixed"},
			fakeIssue{n: 3, created: "2026-03-01", labels: []string{"epic"}, subTotal: 1, title: "Busy"},
			fakeIssue{n: 4, created: "2026-04-01", labels: []string{"epic"}, subTotal: 1, title: "All ignored"},
		),
		"repos/o/r/issues/4/sub_issues?per_page=100": lines(fakeIssue{n: 40, status: "Todo", labels: []string{"student"}}),
		"repos/o/r/issues/1/sub_issues?per_page=100": lines(fakeIssue{n: 10, status: "In progress"}),
		"repos/o/r/issues/2/sub_issues?per_page=100": lines(
			fakeIssue{n: 20, status: "In progress", labels: []string{"student"}},
			fakeIssue{n: 21, status: "Todo", blockedBy: 1, labels: []string{"student"}},
			fakeIssue{n: 22, state: "closed", labels: []string{"student"}},
			fakeIssue{n: 23, state: "closed"}, fakeIssue{n: 24, status: "Todo"}),
		"repos/o/r/issues/3/sub_issues?per_page=100": lines(fakeIssue{n: 30, status: "In review"}),
	}
	c, out, _ := ticketsCliFor(&restFakeGh{routes: routes})
	if err := c.epics(context.Background(), "", nil, []string{"student"}, false); err != nil {
		t.Fatal(err)
	}
	want := "o/r#2 P2 Mixed | 1 / 2 done | 1 ready | 0 in progress | 0 blocked\n" +
		"o/r#3 P2 Busy | 0 / 1 done | 0 ready | 0 in progress | 0 blocked | in flight\n" +
		"o/r#4 P2 All ignored | 0 / 0, every sub-issue has an ignored label\n"
	if out.String() != want {
		t.Errorf("got:\n%swant:\n%s", out.String(), want)
	}
	out.Reset()
	if err := c.epics(context.Background(), "", nil, []string{"student"}, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "o/r#1") || !strings.Contains(out.String(), `"total":2,"closed":1`) {
		t.Errorf("json: %s", out.String())
	}
}

func TestTicketsIgnoreLabelFlagIsRepeatable(t *testing.T) {
	for _, cmd := range []*cobra.Command{newTicketsListCmd(), newTicketsEpicsCmd()} {
		if err := cmd.Flags().Parse([]string{"--ignore-label", "student", "--ignore-label", "a, b"}); err != nil {
			t.Fatal(err)
		}
		if got, err := cmd.Flags().GetStringArray("ignore-label"); err != nil || !slices.Equal(got, []string{"student", "a, b"}) {
			t.Errorf("%s: got %q, %v", cmd.Name(), got, err)
		}
	}
}

// A ticket that waits for its reporter is nobody's work, like a deferred one
// (optivem/gh-optivem#601).
func TestTicketsListPendingVerificationIsNotWorkable(t *testing.T) {
	c, out, _ := ticketsCliFor(&restFakeGh{routes: map[string]string{openList: lines(
		fakeIssue{n: 1, status: "Todo", created: "2026-01-01", labels: []string{"pending-verification"}},
		fakeIssue{n: 2, status: "Todo", created: "2026-01-02"},
	)}})
	if err := c.list(context.Background(), "", "ready", nil, true); err != nil {
		t.Fatal(err)
	}
	workable := map[float64]any{}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		workable[m["number"].(float64)] = m["workable"]
	}
	if workable[1] != false || workable[2] != true {
		t.Errorf("workable: %v", workable)
	}
}
