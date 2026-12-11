package ticketstatus

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type handler struct {
	match string // substring of the space-joined argv
	out   string
	err   error
}

// fakeGh answers gh calls from ordered handlers (first match wins) and records
// every call; an unmatched call fails the test.
type fakeGh struct {
	t        *testing.T
	handlers []handler
	calls    []string
}

func (f *fakeGh) on(match, out string, err error) {
	f.handlers = append(f.handlers, handler{match, out, err})
}

func (f *fakeGh) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for _, h := range f.handlers {
		if strings.Contains(line, h.match) {
			return []byte(h.out), h.err
		}
	}
	f.t.Fatalf("unexpected gh call: %s", line)
	return nil, nil
}

func (f *fakeGh) called(sub string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

var testRef = Ref{"o", "r", 5}

func TestGetIssue(t *testing.T) {
	cases := map[string]struct {
		out  string
		want Issue
	}{
		"open with status":  {`{"number":5,"state":"open","status":{"name":"In progress"}}`, Issue{Status: "In progress"}},
		"closed, no status": {`{"number":5,"state":"closed","status":null}`, Issue{Closed: true}},
		"pull request":      {`{"number":5,"state":"open","pull_request":{"url":"x"}}`, Issue{PullRequest: true}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			gh := &fakeGh{t: t}
			gh.on("issues/5", c.out, nil)
			got, err := GetIssue(context.Background(), gh, testRef)
			if err != nil || got != c.want {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !gh.called("-H " + apiVersion + " repos/o/r/issues/5") {
				t.Errorf("calls: %v", gh.calls)
			}
		})
	}
}

func TestGetIssueFailsLoud(t *testing.T) {
	cases := map[string]handler{
		"403":           {err: errors.New("gh api: HTTP 403: Resource not accessible")},
		"500":           {err: errors.New("gh api: HTTP 500")},
		"malformed":     {out: "<html>"},
		"unknown state": {out: `{"number":5}`},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			gh := &fakeGh{t: t}
			gh.on("issues/5", h.out, h.err)
			_, err := GetIssue(context.Background(), gh, testRef)
			if err == nil || errors.Is(err, ErrIssueNotFound) {
				t.Fatalf("got %v", err)
			}
		})
	}
	gh := &fakeGh{t: t}
	gh.on("issues/5", "", errors.New("gh api: HTTP 404: Not Found"))
	if _, err := GetIssue(context.Background(), gh, testRef); !errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestSetStatus(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("-X PATCH", "{}", nil)
	if err := SetStatus(context.Background(), gh, testRef, StatusInReview); err != nil {
		t.Fatal(err)
	}
	if !gh.called("api -H " + apiVersion + " -X PATCH repos/o/r/issues/5 -f status=In review") {
		t.Errorf("calls: %v", gh.calls)
	}
	gh = &fakeGh{t: t}
	gh.on("-X PATCH", "", errors.New("gh api: HTTP 422: Validation Failed"))
	if err := SetStatus(context.Background(), gh, testRef, "Nope"); err == nil || errors.Is(err, ErrIssueNotFound) || !strings.Contains(err.Error(), `"Nope"`) {
		t.Fatalf("got %v", err)
	}
}

func TestCommentCloseReopen(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("comments", "{}", nil)
	gh.on("-X PATCH", "{}", nil)
	ctx := context.Background()
	if err := Comment(ctx, gh, testRef, "hi"); err != nil {
		t.Fatal(err)
	}
	if err := Close(ctx, gh, testRef); err != nil {
		t.Fatal(err)
	}
	if err := Reopen(ctx, gh, testRef); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"repos/o/r/issues/5/comments -f body=hi",
		"repos/o/r/issues/5 -f state=closed -f state_reason=completed",
		"repos/o/r/issues/5 -f state=open",
	} {
		if !gh.called(want) {
			t.Errorf("missing %q in %v", want, gh.calls)
		}
	}
	gh = &fakeGh{t: t}
	gh.on("comments", "", errors.New("HTTP 404"))
	if err := Comment(ctx, gh, testRef, "x"); !errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("got %v", err)
	}
	gh = &fakeGh{t: t}
	gh.on("-X PATCH", "", errors.New("HTTP 403"))
	if err := Reopen(ctx, gh, testRef); err == nil || errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("got %v", err)
	}
}
