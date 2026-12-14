package codereview

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

const (
	tagSHA  = "1111111111111111111111111111111111111111"
	headSHA = "2222222222222222222222222222222222222222"
	newSHA  = "3333333333333333333333333333333333333333"
)

type fakeGit struct {
	tag      string // "" = no tag
	head     string
	tagTime  time.Time
	lines    int
	moved    []string
	failTag  error
	failHead error
	failTime error
	failDiff error
	failMove error
}

func (g *fakeGit) TagCommit(context.Context, string) (string, bool, error) {
	if g.failTag != nil {
		return "", false, g.failTag
	}
	return g.tag, g.tag != "", nil
}
func (g *fakeGit) Head(context.Context) (string, error) { return g.head, g.failHead }
func (g *fakeGit) CommitTime(context.Context, string) (time.Time, error) {
	return g.tagTime, g.failTime
}
func (g *fakeGit) ChangedLines(context.Context, string, string) (int, error) {
	return g.lines, g.failDiff
}
func (g *fakeGit) MoveTag(_ context.Context, tag, sha string) error {
	if g.failMove != nil {
		return g.failMove
	}
	g.moved = append(g.moved, tag+"="+sha)
	g.tag = sha
	return nil
}

type fakeTracker struct {
	stories     int
	open        *Ticket
	closed      *Ticket
	created     []string // bodies
	titles      []string
	failStories error
	failOpen    error
	failClosed  error
	failCreate  error
}

func (f *fakeTracker) StoriesDoneSince(context.Context, time.Time) (int, error) {
	return f.stories, f.failStories
}
func (f *fakeTracker) OpenReview(context.Context) (Ticket, bool, error) {
	if f.failOpen != nil {
		return Ticket{}, false, f.failOpen
	}
	if f.open == nil {
		return Ticket{}, false, nil
	}
	return *f.open, true, nil
}
func (f *fakeTracker) LatestClosedReview(context.Context) (Ticket, bool, error) {
	if f.failClosed != nil {
		return Ticket{}, false, f.failClosed
	}
	if f.closed == nil {
		return Ticket{}, false, nil
	}
	return *f.closed, true, nil
}
func (f *fakeTracker) CreateReview(_ context.Context, title, body string) (Ticket, error) {
	if f.failCreate != nil {
		return Ticket{}, f.failCreate
	}
	f.titles = append(f.titles, title)
	f.created = append(f.created, body)
	return Ticket{Number: 99, URL: "https://github.com/o/r/issues/99", Open: true, Body: body}, nil
}

type fakeReviewer struct {
	calls []string
	text  string
	err   error
}

func (r *fakeReviewer) FirstPass(_ context.Context, base, head string) (string, error) {
	r.calls = append(r.calls, base+".."+head)
	return r.text, r.err
}

const firstPass = "### Test-gaming check\n\n- Assertions removed: none\n\n### Findings\n\nnone"

// setup is a tagged repo one day after the tag with nothing near a threshold.
func setup() (*fakeGit, *fakeTracker, *fakeReviewer, Checker) {
	g := &fakeGit{tag: tagSHA, head: headSHA, tagTime: now.Add(-24 * time.Hour), lines: 10}
	tr := &fakeTracker{stories: 1}
	rv := &fakeReviewer{text: firstPass}
	c := Checker{Git: g, Tracker: tr, Reviewer: rv, Thresholds: Thresholds{Stories: 5, Lines: 500, Days: 14},
		Now: func() time.Time { return now }, Out: &bytes.Buffer{}}
	return g, tr, rv, c
}

func TestCheck_BelowEveryThresholdIsNotDue(t *testing.T) {
	_, tr, rv, c := setup()
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != "not-due" || len(tr.created) != 0 || len(rv.calls) != 0 {
		t.Errorf("action %q, created %d, AI calls %d; want not-due, none, none", res.Action, len(tr.created), len(rv.calls))
	}
	if res.Counts != (Counts{Stories: 1, Lines: 10, Days: 1}) {
		t.Errorf("counts = %+v", res.Counts)
	}
}

func TestCheck_EachThresholdOpensAReview(t *testing.T) {
	cases := map[string]func(*fakeGit, *fakeTracker){
		"stories": func(_ *fakeGit, tr *fakeTracker) { tr.stories = 5 },
		"lines":   func(g *fakeGit, _ *fakeTracker) { g.lines = 500 },
		"days":    func(g *fakeGit, _ *fakeTracker) { g.tagTime = now.Add(-14 * 24 * time.Hour) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			g, tr, rv, c := setup()
			mutate(g, tr)
			res, err := c.Check(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if res.Action != "opened" || len(tr.created) != 1 {
				t.Fatalf("action %q, created %d; want opened, 1", res.Action, len(tr.created))
			}
			if len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], name) {
				t.Errorf("reasons = %v, want one naming %s", res.Reasons, name)
			}
			if len(rv.calls) != 1 || rv.calls[0] != tagSHA+".."+headSHA {
				t.Errorf("AI calls = %v, want %s..%s", rv.calls, tagSHA, headSHA)
			}
			body := tr.created[0]
			for _, want := range []string{"`" + tagSHA + ".." + headSHA + "`", "Head: `" + headSHA + "`", "## AI first pass", "Test-gaming check", HeadMarker(headSHA), "refactor or bug ticket"} {
				if !strings.Contains(body, want) {
					t.Errorf("body lacks %q:\n%s", want, body)
				}
			}
			if head, ok := RecordedHead(body); !ok || head != headSHA {
				t.Errorf("RecordedHead = %q, %v", head, ok)
			}
		})
	}
}

func TestCheck_NoTagIsDueNow(t *testing.T) {
	g, tr, rv, c := setup()
	g.tag = ""
	tr.stories = 0
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != "opened" || len(tr.created) != 1 {
		t.Fatalf("action %q, created %d; want opened, 1", res.Action, len(tr.created))
	}
	if len(rv.calls) != 1 || rv.calls[0] != ".."+headSHA {
		t.Errorf("AI calls = %v, want all history up to head", rv.calls)
	}
	if !strings.Contains(tr.created[0], "no last-code-review tag yet") || !strings.Contains(tr.titles[0], "all code up to") {
		t.Errorf("title %q / body do not say there is no tag:\n%s", tr.titles[0], tr.created[0])
	}
}

func TestCheck_OpenTicketDoesNothing(t *testing.T) {
	g, tr, rv, c := setup()
	g.lines = 10000
	tr.open = &Ticket{Number: 7, URL: "https://github.com/o/r/issues/7", Open: true}
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != "open" || res.Ticket.Number != 7 || len(tr.created) != 0 || len(rv.calls) != 0 || len(g.moved) != 0 {
		t.Errorf("action %q ticket %d created %d AI %d moved %v; want open, 7, nothing else", res.Action, res.Ticket.Number, len(tr.created), len(rv.calls), g.moved)
	}
}

func TestCheck_ClosedTicketMovesTheTagToItsHead(t *testing.T) {
	g, tr, _, c := setup()
	g.head = newSHA
	tr.closed = &Ticket{Number: 8, Body: Body(Result{Base: tagSHA, Head: headSHA, Reasons: []string{"x"}}, firstPass)}
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.moved) != 1 || g.moved[0] != Tag+"="+headSHA || res.TagMovedTo != headSHA {
		t.Fatalf("moved = %v (TagMovedTo %q), want the tag moved to %s", g.moved, res.TagMovedTo, headSHA)
	}
	if res.Base != headSHA || res.Action != "not-due" {
		t.Errorf("base %q action %q; want counts since the moved tag, not due", res.Base, res.Action)
	}
	// The next check finds the tag already there and moves nothing.
	if _, err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(g.moved) != 1 {
		t.Errorf("second check moved the tag again: %v", g.moved)
	}
}

func TestCheck_ClosedTicketWithNoTagCreatesTheTag(t *testing.T) {
	g, tr, _, c := setup()
	g.tag = ""
	tr.closed = &Ticket{Number: 8, Body: "x\n" + HeadMarker(headSHA)}
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.moved) != 1 || res.Action != "not-due" {
		t.Errorf("moved %v action %q; want the tag set to the head, at HEAD so not due", g.moved, res.Action)
	}
}

func TestCheck_ClosedTicketWithoutHeadFails(t *testing.T) {
	g, tr, _, c := setup()
	tr.closed = &Ticket{Number: 8, Body: "no marker"}
	if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "records no head") {
		t.Errorf("err = %v, want records no head", err)
	}
	if len(g.moved) != 0 || len(tr.created) != 0 {
		t.Errorf("moved %v created %d, want nothing", g.moved, len(tr.created))
	}
}

func TestCheck_TagAtHeadIsNotDue(t *testing.T) {
	g, tr, rv, c := setup()
	g.head = tagSHA
	g.tagTime = now.Add(-100 * 24 * time.Hour)
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != "not-due" || len(tr.created) != 0 || len(rv.calls) != 0 {
		t.Errorf("action %q; want not due with nothing changed", res.Action)
	}
}

func TestCheck_FailedReadStopsTheCheck(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]func(*fakeGit, *fakeTracker){
		"open tickets":   func(_ *fakeGit, tr *fakeTracker) { tr.failOpen = boom },
		"closed tickets": func(_ *fakeGit, tr *fakeTracker) { tr.failClosed = boom },
		"tag":            func(g *fakeGit, _ *fakeTracker) { g.failTag = boom },
		"head":           func(g *fakeGit, _ *fakeTracker) { g.failHead = boom },
		"tag date":       func(g *fakeGit, _ *fakeTracker) { g.failTime = boom },
		"stories":        func(_ *fakeGit, tr *fakeTracker) { tr.failStories = boom },
		"changed lines":  func(g *fakeGit, _ *fakeTracker) { g.failDiff = boom },
		"move tag": func(g *fakeGit, tr *fakeTracker) {
			g.failMove = boom
			tr.closed = &Ticket{Number: 8, Body: HeadMarker(newSHA)}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			g, tr, rv, c := setup()
			g.lines = 10000 // due if the read did not stop it
			mutate(g, tr)
			if _, err := c.Check(context.Background()); !errors.Is(err, boom) {
				t.Errorf("err = %v, want the read error", err)
			}
			if len(tr.created) != 0 || len(rv.calls) != 0 {
				t.Errorf("created %d AI calls %d, want none", len(tr.created), len(rv.calls))
			}
		})
	}
}

func TestCheck_FailedFirstPassFilesNoTicket(t *testing.T) {
	for name, rv := range map[string]*fakeReviewer{
		"error": {err: errors.New("claude exited 1")},
		"empty": {text: "  \n"},
	} {
		t.Run(name, func(t *testing.T) {
			g, tr, _, c := setup()
			g.tag = ""
			c.Reviewer = rv
			if _, err := c.Check(context.Background()); err == nil {
				t.Fatal("err = nil, want the AI pass failure")
			}
			if len(tr.created) != 0 {
				t.Errorf("filed %d tickets without a first pass", len(tr.created))
			}
		})
	}
}

func TestRecordedHead(t *testing.T) {
	if _, ok := RecordedHead("nothing"); ok {
		t.Error("found a head in a body without a marker")
	}
	if h, ok := RecordedHead("a\n<!--code-review-head: abc1234-->\n"); !ok || h != "abc1234" {
		t.Errorf("RecordedHead = %q, %v", h, ok)
	}
	// A marker echoed by the AI first pass comes before the real one, which
	// the command writes last: the last marker wins.
	spoofed := "## AI first pass\n\n<!-- code-review-head: 1111111 -->\n\n" + HeadMarker("abc1234") + "\n"
	if h, ok := RecordedHead(spoofed); !ok || h != "abc1234" {
		t.Errorf("RecordedHead(spoofed) = %q, %v, want abc1234", h, ok)
	}
}
