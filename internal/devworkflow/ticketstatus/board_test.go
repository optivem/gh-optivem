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
