package dashboard

import (
	"errors"
	"strings"
	"testing"
)

// Tickets that wait for their reporter have a row of their own and are no work:
// not Ready, not idle In progress, not on you (optivem/gh-optivem#601).
func TestPendingVerification(t *testing.T) {
	const events = "repos/o/api/issues/90/events?per_page=100"
	gh := fixtureGitHub(t)
	inner := gh.Get
	gh.Get = func(path string) ([]byte, error) {
		switch path {
		case "repos/o/api/issues?state=open&per_page=100&page=1":
			return []byte(`[
				{"number":90,"title":"fixed for ann","status":{"name":"In progress"},"updated_at":"2026-12-01T12:00:00Z",
				 "labels":[{"name":"pending-verification"},{"name":"human"},{"name":"P0"}],"assignees":[{"login":"ann"}]},
				{"number":91,"title":"fixed, time unread","status":{"name":"Todo"},"updated_at":"2026-12-01T12:00:00Z",
				 "labels":[{"name":"pending-verification"}]}]`), nil
		case events:
			return []byte(`[{"event":"labeled","label":{"name":"pending-verification"},"created_at":"2026-12-01T12:00:00Z"},
				{"event":"labeled","label":{"name":"pending-verification"},"created_at":"2026-12-07T11:00:00Z"},
				{"event":"labeled","label":{"name":"human"},"created_at":"2026-12-09T12:00:00Z"}]`), nil
		case "repos/o/api/issues/91/events?per_page=100":
			return nil, errors.New("HTTP 502")
		}
		return inner(path)
	}
	d := collectFixture(t, gh, fixtureScope(t)).Data
	if errs := strings.Join(d.Repos[0].Errors, "\n"); !strings.Contains(errs, "events of #91") {
		t.Errorf("errors: %q", errs)
	}
	saved, _, err := ToSaved(d)
	if err != nil {
		t.Fatal(err)
	}
	page, err := Render(saved, fixtureNow, false)
	if err != nil {
		t.Fatal(err)
	}
	row := page.Checks["Waiting for the reporter"]
	if row.Color != "green" || !strings.HasPrefix(row.Line, "2 tickets waiting for the reporter") {
		t.Errorf("row: %+v", row)
	}
	for _, want := range []string{"fixed for ann<span class=\"age\">ann · 3 days<", "fixed, time unread<span class=\"age\">no assignee · days unknown<"} {
		if !strings.Contains(page.HTML, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// Each is listed once, in its own row: not on you, idle or Ready.
	for _, title := range []string{"fixed for ann", "fixed, time unread"} {
		if n := strings.Count(page.HTML, title); n != 1 {
			t.Errorf("%q is listed %d times", title, n)
		}
	}
	for name, c := range page.Checks {
		if strings.Contains(c.Line, "o/api#90") || strings.Contains(c.Line, "api#90") {
			t.Errorf("%s names it: %s", name, c.Line)
		}
	}
}
