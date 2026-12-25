package ticketstatus

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func boardJSON(n int, status, labels, created string, subs int) string {
	var ls []string
	for _, l := range strings.Fields(labels) {
		ls = append(ls, fmt.Sprintf(`{"name":%q}`, l))
	}
	return fmt.Sprintf(`{"number":%d,"title":"t%d","state":"open","created_at":%q,"status":{"name":%q},"labels":[%s],"repository_url":"https://api.github.com/repos/o/r","sub_issues_summary":{"total":%d,"completed":0}}`,
		n, n, created, status, strings.Join(ls, ","), subs) + "\n"
}

// Epic 11 is in flight through #8; once epic 11 or #8 is left out, epic 10 is,
// through #9 (optivem/gh-optivem#583).
func TestListIgnoreLabels(t *testing.T) {
	for name, tc := range map[string]struct {
		epicLabels, subLabels string
		ignore                []string
		want, inFlight        string
	}{
		"no option":                   {"epic student", "Student", nil, "5 4", "o/r#11"},
		"another label":               {"epic student", "Student", []string{"other"}, "5 4", "o/r#11"},
		"ignored epic":                {"epic Student", "", []string{"other", "student"}, "4 5", "o/r#10"},
		"ignored sub-issue in flight": {"epic", "student", []string{"STUDENT"}, "4 5", "o/r#10"},
	} {
		t.Run(name, func(t *testing.T) {
			four, five := boardJSON(4, "Todo", "", "2026-01-04", 0), boardJSON(5, "Todo", "", "2026-01-05", 0)
			eight := boardJSON(8, "In progress", tc.subLabels, "2026-01-08", 0)
			nine := boardJSON(9, "In progress", "", "2026-01-09", 0)
			gh := &fakeGh{t: t}
			gh.on("repos/o/r/issues?state=open", four+five+eight+nine+
				boardJSON(11, "Backlog", tc.epicLabels, "2025-01-01", 2)+boardJSON(10, "Backlog", "epic", "2025-02-01", 2), nil)
			gh.on("issues/10/sub_issues", four+nine, nil)
			gh.on("issues/11/sub_issues", five+eight, nil)
			rows, err := List(context.Background(), gh, "o/r", "ready", tc.ignore, func(w string) { t.Error(w) })
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			inFlight := ""
			for _, r := range rows {
				got = append(got, fmt.Sprint(r.Number))
				if r.InFlight {
					inFlight = *r.Epic
				}
			}
			if strings.Join(got, " ") != tc.want || inFlight != tc.inFlight {
				t.Errorf("got %v with %q in flight, want %s with %s", got, inFlight, tc.want, tc.inFlight)
			}
		})
	}
}

// A pending-verification sub-issue is fixed and waits for its reporter, so it
// is not started work (optivem/gh-optivem#633).
func TestListPendingVerificationNotInFlight(t *testing.T) {
	for name, tc := range map[string]struct {
		status, label, otherStatus string
		want, inFlight             string
	}{
		"in review":                   {"In review", "Pending-Verification", "Todo", "4 5", "o/r#10"},
		"in progress":                 {"In progress", "pending-verification", "Todo", "4 5", "o/r#10"},
		"another sub-issue in review": {"In review", "pending-verification", "In review", "5 4", "o/r#11"},
		"another sub-issue in work":   {"In review", "pending-verification", "In progress", "5 4", "o/r#11"},
	} {
		t.Run(name, func(t *testing.T) {
			four, five := boardJSON(4, "Todo", "", "2026-01-04", 0), boardJSON(5, "Todo", "", "2026-01-05", 0)
			seven := boardJSON(7, tc.otherStatus, "", "2026-01-07", 0)
			eight := boardJSON(8, tc.status, tc.label, "2026-01-08", 0)
			nine := boardJSON(9, "In progress", "", "2026-01-09", 0)
			gh := &fakeGh{t: t}
			gh.on("repos/o/r/issues?state=open", four+five+seven+eight+nine+
				boardJSON(11, "Backlog", "epic", "2025-01-01", 3)+boardJSON(10, "Backlog", "epic", "2025-02-01", 2), nil)
			gh.on("issues/10/sub_issues", four+nine, nil)
			gh.on("issues/11/sub_issues", five+seven+eight, nil)
			rows, err := List(context.Background(), gh, "o/r", "ready", nil, func(w string) { t.Error(w) })
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			inFlight := ""
			for _, r := range rows {
				if r.Number != 4 && r.Number != 5 {
					continue
				}
				got = append(got, fmt.Sprint(r.Number))
				if r.InFlight {
					inFlight = *r.Epic
				}
			}
			if strings.Join(got, " ") != tc.want || inFlight != tc.inFlight {
				t.Errorf("got %v with %q in flight, want %s with %s", got, inFlight, tc.want, tc.inFlight)
			}
		})
	}
}

func TestEpicsPendingVerification(t *testing.T) {
	waiting := func(n int, status string) string {
		return boardJSON(n, status, "Pending-Verification", "2026-01-01", 0)
	}
	elsewhere := func(issue string) string { return strings.Replace(issue, "repos/o/r", "repos/o/other", 1) }
	for name, tc := range map[string]struct {
		subs                 string
		inProgress, inReview int
		inFlight             bool
	}{
		"in review":                 {waiting(8, "In review"), 0, 0, false},
		"in progress":               {waiting(8, "In progress"), 0, 0, false},
		"in another repo":           {elsewhere(waiting(8, "In review")), 0, 0, false},
		"another sub-issue started": {waiting(8, "In review") + boardJSON(9, "In review", "", "2026-01-09", 0), 0, 1, true},
		"another sub-issue in work": {waiting(8, "In review") + boardJSON(9, "In progress", "", "2026-01-09", 0), 1, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &fakeGh{t: t}
			gh.on("labels=epic", boardJSON(10, "Backlog", "epic", "2025-01-01", 2), nil)
			gh.on("issues/10/sub_issues", tc.subs, nil)
			rows, err := Epics(context.Background(), gh, []string{"o/r"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].InProgress != tc.inProgress || rows[0].InReview != tc.inReview || rows[0].InFlight != tc.inFlight {
				t.Errorf("got %+v, want in_progress %d, in_review %d, in_flight %t", rows, tc.inProgress, tc.inReview, tc.inFlight)
			}
		})
	}
}
