package kickoff

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const stateDiagram = "| Use case | Who |\n|---|---|\n| UC-001 Place Order | Customer |\n| UC-002 Pay | Customer |\n\n" +
	"## Shop\n\n```mermaid\nflowchart LR\n  a([UC-001 Place Order])\n  b([\"UC-002 Pay an Order\"])\n```\n"

type oneAnswer struct {
	out   string
	err   error
	calls []string
}

func (o *oneAnswer) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	o.calls = append(o.calls, strings.Join(args, " "))
	return []byte(o.out), o.err
}

func issueJSON(number int, state, reason, covers string, labels ...string) string {
	for i, l := range labels {
		labels[i] = fmt.Sprintf(`{"name":%q}`, l)
	}
	return fmt.Sprintf(`{"number":%d,"title":"t","body":"## Description\n\nCovers %s.","state":%q,"stateReason":%q,"labels":[%s]}`,
		number, covers, state, reason, strings.Join(append([]string{`{"name":"kickoff"}`}, labels...), ","))
}

func TestTheStateOfAUseCaseComesFromItsStories(t *testing.T) {
	ready := issueJSON(1, "OPEN", "", "UC-001.1", "status:acceptance-criteria-approved")
	done := issueJSON(2, "CLOSED", "COMPLETED", "UC-001.2", "status:in-production-stage")
	dropped := issueJSON(3, "CLOSED", "NOT_PLANNED", "UC-001.3")
	narrative := func(criteria ...string) string {
		text := "---\nid: UC-001\ntitle: Place Order\n---\n\n# UC-001 Place Order\n\n## Acceptance criteria\n\n"
		for _, c := range criteria {
			text += "- " + c + ": It works.\n"
		}
		return text
	}
	for name, tc := range map[string]struct {
		issues    []string
		narrative string
		want      UseCaseState
		unclear   string
	}{
		"no story":                  {nil, "", UseCaseNone, ""},
		"no story, but written":     {nil, narrative("UC-001.1"), UseCaseNone, ""},
		"another use case's story":  {[]string{issueJSON(1, "OPEN", "", "UC-0011.1")}, "", UseCaseNone, ""},
		"only a dropped story":      {[]string{dropped}, "", UseCaseNone, ""},
		"none started":              {[]string{ready}, "", UseCaseStories, ""},
		"no status yet":             {[]string{issueJSON(1, "OPEN", "", "UC-001.1")}, "", UseCaseStories, ""},
		"back at the discovery":     {[]string{issueJSON(1, "OPEN", "", "UC-001.1", "status:business-needs-in-discovery")}, "", UseCaseStories, ""},
		"one started":               {[]string{ready, issueJSON(4, "OPEN", "", "UC-001.4", "status:acceptance-tests-in-progress")}, "", UseCaseBuilding, ""},
		"in production, not done":   {[]string{issueJSON(1, "OPEN", "", "UC-001.1", "status:in-production-stage")}, "", UseCaseBuilding, ""},
		"one done, one not started": {[]string{ready, done}, "", UseCaseBuilding, ""},
		"all done":                  {[]string{done}, "", UseCaseDone, ""},
		"all done, not pulled yet":  {[]string{done}, narrative("UC-001.2"), UseCaseDone, ""},
		"a new criterion":           {[]string{done}, narrative("UC-001.5"), UseCaseBuilding, ""},
		"the dropped part is left":  {[]string{done, dropped}, narrative("UC-001.3"), UseCaseBuilding, ""},
		"unknown status":            {[]string{issueJSON(1, "OPEN", "", "UC-001.1", "status:ready")}, "", "", `UC-001 can't be told: #1: its status label "status:ready" is unknown`},
		"two statuses":              {[]string{issueJSON(1, "OPEN", "", "UC-001.1", "status:selected", "status:code-in-progress")}, "", "", "more than one status label"},
		"unknown, but started":      {[]string{done, issueJSON(1, "OPEN", "", "UC-001.1", "status:ready")}, "", UseCaseBuilding, ""},
		"names no use case":         {[]string{done, issueJSON(9, "OPEN", "", "nothing")}, "", UseCaseDone, "#9 names no use case"},
	} {
		t.Run(name, func(t *testing.T) {
			l := Layout{Root: t.TempDir()}
			write(t, l.Root, l.DiagramFile(), stateDiagram)
			if tc.narrative != "" {
				write(t, l.Root, "docs/use-cases/UC-001-place-order.md", tc.narrative)
			}
			gh := &oneAnswer{out: "[" + strings.Join(tc.issues, ",") + "]"}
			tickets, err := GitHubPublisher{GH: gh, Repo: "acme/shop"}.Stories(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got, unclear, err := ProgressOfUseCases(l, tickets, nil)
			if err != nil || len(got) != 2 || got[0].ID != "UC-001" || got[1].State != UseCaseNone {
				t.Fatalf("%+v %v", got, err)
			}
			if got[0].State != tc.want {
				t.Errorf("state %q, want %q", got[0].State, tc.want)
			}
			if all := strings.Join(unclear, "\n"); !strings.Contains(all, tc.unclear) || tc.unclear == "" && all != "" {
				t.Errorf("unclear: %q", all)
			}
			if strings.Join(got[1].Titles, ", ") != "Pay, Pay an Order" || strings.Join(got[0].Titles, ", ") != "Place Order" {
				t.Errorf("titles: %+v", got)
			}
			if len(gh.calls) != 1 || !strings.HasPrefix(gh.calls[0], "issue list --repo acme/shop --label kickoff --state all ") {
				t.Errorf("calls: %q", gh.calls)
			}
		})
	}
}

func TestStoriesThatCannotBeReadAreAnError(t *testing.T) {
	many := strings.Repeat(issueJSON(1, "OPEN", "", "UC-001.1")+",", storyLimit-1) + issueJSON(1, "OPEN", "", "UC-001.1")
	for name, gh := range map[string]*oneAnswer{
		"no network":    {err: errors.New("no network")},
		"not the list":  {out: "Sign in"},
		"unknown state": {out: "[" + issueJSON(1, "PAUSED", "", "UC-001.1") + "]"},
		"cut off":       {out: "[" + many + "]"},
	} {
		if got, err := (GitHubPublisher{GH: gh, Repo: "acme/shop"}).Stories(context.Background()); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAProjectWithoutADiagramHasNoStates(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	if there, err := NumberedUseCases(l); there || err != nil {
		t.Errorf("%v %v", there, err)
	}
	if got, unclear, err := ProgressOfUseCases(l, []StoryTicket{{ID: "#1"}}, nil); got != nil || unclear != nil || err != nil {
		t.Errorf("%v %v %v", got, unclear, err)
	}
}
