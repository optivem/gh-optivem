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

var testStatuses = Statuses{Ready: "Ready", InAcceptance: "In Acceptance", InQa: "In QA", Done: "Done", StatusSource: SourceAuto}

var testRef = Ref{"o", "r", 5}

const boardJSON = `{"data":{"repository":{"projectsV2":{"nodes":[{"id":"PVT_old","url":"https://github.com/orgs/o/projects/1","closed":true},{"id":"PVT_1","url":"https://github.com/orgs/o/projects/2","closed":false}]}}}}`
const noBoardJSON = `{"data":{"repository":{"projectsV2":{"nodes":[]}}}}`
const fieldsJSON = `{"data":{"organization":{"projectV2":{"fields":{"nodes":[{"__typename":"ProjectV2SingleSelectField","id":"F1","name":"Status","options":[{"id":"opt-acc","name":"In Acceptance"},{"id":"opt-done","name":"Done"}]}]}}}}}`

func TestFindBoard(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("projectsV2", boardJSON, nil)
	b, err := FindBoard(context.Background(), gh, "o", "r")
	if err != nil || b == nil || b.ID != "PVT_1" || b.URL != "https://github.com/orgs/o/projects/2" {
		t.Fatalf("got %+v, %v", b, err)
	}
	gh = &fakeGh{t: t}
	gh.on("projectsV2", noBoardJSON, nil)
	if b, err := FindBoard(context.Background(), gh, "o", "r"); err != nil || b != nil {
		t.Fatalf("want nil board, got %+v, %v", b, err)
	}
}

func TestFindBoardFailsLoud(t *testing.T) {
	cases := map[string]handler{
		"403":             {out: "", err: errors.New("gh api: HTTP 403: Resource not accessible")},
		"500":             {out: "", err: errors.New("gh api: HTTP 500")},
		"malformed":       {out: "<html>", err: nil},
		"graphql errors":  {out: `{"errors":[{"message":"boom"}]}`, err: nil},
		"null repository": {out: `{"data":{"repository":null}}`, err: nil},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			gh := &fakeGh{t: t}
			gh.on("projectsV2", h.out, h.err)
			b, err := FindBoard(context.Background(), gh, "o", "r")
			if err == nil || b != nil {
				t.Fatalf("want error, got %+v, %v", b, err)
			}
		})
	}
}

func TestBoardWriterSetsStatusOnExistingItem(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("projectItems", `{"data":{"repository":{"issue":{"id":"I_1","projectItems":{"nodes":[{"id":"item-x","project":{"id":"PVT_other"}},{"id":"item-1","project":{"id":"PVT_1"}}]}}}}}`, nil)
	gh.on("fields", fieldsJSON, nil)
	gh.on("project item-edit", "{}", nil)
	w := NewBoardWriter(gh, testStatuses, Board{ID: "PVT_1", URL: "https://github.com/orgs/o/projects/2"})
	if err := w.Set(context.Background(), testRef, RoleInAcceptance); err != nil {
		t.Fatal(err)
	}
	last := gh.calls[len(gh.calls)-1]
	for _, want := range []string{"--id item-1", "--project-id PVT_1", "--field-id F1", "--single-select-option-id opt-acc"} {
		if !strings.Contains(last, want) {
			t.Errorf("item-edit %q lacks %q", last, want)
		}
	}
	if gh.called("addProjectV2ItemById") {
		t.Error("must not add an item that is already on the board")
	}
}

func TestBoardWriterAddsMissingItem(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("projectItems", `{"data":{"repository":{"issue":{"id":"I_1","projectItems":{"nodes":[]}}}}}`, nil)
	gh.on("addProjectV2ItemById", `{"data":{"addProjectV2ItemById":{"item":{"id":"item-new"}}}}`, nil)
	gh.on("fields", fieldsJSON, nil)
	gh.on("project item-edit", "{}", nil)
	w := NewBoardWriter(gh, testStatuses, Board{ID: "PVT_1", URL: "https://github.com/orgs/o/projects/2"})
	if err := w.Set(context.Background(), testRef, RoleDone); err != nil {
		t.Fatal(err)
	}
	if !gh.called("content=I_1") || !strings.Contains(gh.calls[len(gh.calls)-1], "--id item-new") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestBoardWriterErrors(t *testing.T) {
	board := Board{ID: "PVT_1", URL: "https://github.com/orgs/o/projects/2"}
	t.Run("lookup 403", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectItems", "", errors.New("HTTP 403"))
		if err := NewBoardWriter(gh, testStatuses, board).Set(context.Background(), testRef, RoleDone); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("issue not found", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectItems", `{"data":{"repository":{"issue":null}}}`, nil)
		if err := NewBoardWriter(gh, testStatuses, board).Set(context.Background(), testRef, RoleDone); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("status option missing", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectItems", `{"data":{"repository":{"issue":{"id":"I_1","projectItems":{"nodes":[{"id":"item-1","project":{"id":"PVT_1"}}]}}}}}`, nil)
		gh.on("fields", fieldsJSON, nil)
		if err := NewBoardWriter(gh, testStatuses, board).Set(context.Background(), testRef, RoleInQa); err == nil {
			t.Fatal("want error for missing In QA option")
		}
	})
	t.Run("unset role", func(t *testing.T) {
		gh := &fakeGh{t: t}
		st := testStatuses
		st.InQa = ""
		if err := NewBoardWriter(gh, st, board).Set(context.Background(), testRef, RoleInQa); err == nil {
			t.Fatal("want error for unset inQa")
		}
		if len(gh.calls) != 0 {
			t.Errorf("unset role must not call gh: %v", gh.calls)
		}
	})
}

func TestLabelWriterSwapsLabels(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("labels/status:%20in-acceptance", `{"name":"status: in-acceptance"}`, nil)
	gh.on("issues/5/labels?per_page=100", `[{"name":"bug"},{"name":"status: ready"}]`, nil)
	gh.on("-X POST repos/o/r/issues/5/labels", "[]", nil)
	gh.on("-X DELETE", "[]", nil)
	if err := NewLabelWriter(gh, testStatuses).Set(context.Background(), testRef, RoleInAcceptance); err != nil {
		t.Fatal(err)
	}
	if !gh.called("-X POST repos/o/r/issues/5/labels -f labels[]=status: in-acceptance") {
		t.Errorf("label not added: %v", gh.calls)
	}
	if !gh.called("-X DELETE repos/o/r/issues/5/labels/status:%20ready") {
		t.Errorf("stale label not removed: %v", gh.calls)
	}
	if gh.called("repos/o/r/labels -f") {
		t.Errorf("existing label must not be created: %v", gh.calls)
	}
}

func TestLabelWriterCreatesMissingLabelAndKeepsExisting(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("api repos/o/r/labels/status:%20done", "", errors.New("gh api: HTTP 404: Not Found"))
	gh.on("-X POST repos/o/r/labels", "{}", nil)
	gh.on("issues/5/labels?per_page=100", `[{"name":"status: done"}]`, nil)
	if err := NewLabelWriter(gh, testStatuses).Set(context.Background(), testRef, RoleDone); err != nil {
		t.Fatal(err)
	}
	if !gh.called("-X POST repos/o/r/labels -f name=status: done") {
		t.Errorf("label not created: %v", gh.calls)
	}
	if gh.called("issues/5/labels -f") || gh.called("DELETE") {
		t.Errorf("already-labelled issue must not be touched: %v", gh.calls)
	}
}

func TestLabelWriterFailsFast(t *testing.T) {
	for _, msg := range []string{"gh api: HTTP 403: forbidden", "gh api: HTTP 500", "gh api: HTTP 401"} {
		t.Run(msg, func(t *testing.T) {
			gh := &fakeGh{t: t}
			gh.on("api repos/o/r/labels/", "", errors.New(msg))
			if err := NewLabelWriter(gh, testStatuses).Set(context.Background(), testRef, RoleDone); err == nil {
				t.Fatal("want error")
			}
			if gh.called("POST") {
				t.Errorf("must not create a label on a non-404 failure: %v", gh.calls)
			}
		})
	}
}

func TestRouter(t *testing.T) {
	t.Run("auto with board uses board", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectsV2", boardJSON, nil)
		gh.on("projectItems", `{"data":{"repository":{"issue":{"id":"I_1","projectItems":{"nodes":[{"id":"item-1","project":{"id":"PVT_1"}}]}}}}}`, nil)
		gh.on("fields", fieldsJSON, nil)
		gh.on("project item-edit", "{}", nil)
		if err := NewRouter(gh, testStatuses).Set(context.Background(), testRef, RoleDone); err != nil {
			t.Fatal(err)
		}
		if gh.called("/labels") {
			t.Error("board in use: labels must not be written")
		}
	})
	t.Run("auto without board uses labels", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectsV2", noBoardJSON, nil)
		gh.on("api repos/o/r/labels/", "{}", nil)
		gh.on("per_page=100", `[]`, nil)
		gh.on("-X POST", "[]", nil)
		if err := NewRouter(gh, testStatuses).Set(context.Background(), testRef, RoleDone); err != nil {
			t.Fatal(err)
		}
		if !gh.called("labels[]=status: done") {
			t.Errorf("calls: %v", gh.calls)
		}
	})
	t.Run("auto does not coerce a failed lookup to no board", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectsV2", "", errors.New("gh api: HTTP 403"))
		if err := NewRouter(gh, testStatuses).Set(context.Background(), testRef, RoleDone); err == nil {
			t.Fatal("want error")
		}
		if gh.called("/labels") {
			t.Error("must not fall back to labels after a failed board lookup")
		}
	})
	t.Run("labels source skips board lookup", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("api repos/o/r/labels/", "{}", nil)
		gh.on("per_page=100", `[]`, nil)
		gh.on("-X POST", "[]", nil)
		st := testStatuses
		st.StatusSource = SourceLabels
		if err := NewRouter(gh, st).Set(context.Background(), testRef, RoleDone); err != nil {
			t.Fatal(err)
		}
		if gh.called("graphql") {
			t.Error("labels source must not query the board")
		}
	})
	t.Run("board source without board errors", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectsV2", noBoardJSON, nil)
		st := testStatuses
		st.StatusSource = SourceBoard
		if err := NewRouter(gh, st).Set(context.Background(), testRef, RoleDone); err == nil {
			t.Fatal("want error")
		}
	})
}

func TestStatusesName(t *testing.T) {
	if n, err := testStatuses.Name(RoleInQa); err != nil || n != "In QA" {
		t.Fatalf("got %q, %v", n, err)
	}
	if _, err := testStatuses.Name(Role("nope")); err == nil {
		t.Fatal("want error")
	}
}

func TestLabelWriterStaleDelete404IsSuccess(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("api repos/o/r/labels/", "{}", nil)
	gh.on("per_page=100", `[{"name":"status: ready"}]`, nil)
	gh.on("-X POST repos/o/r/issues/5/labels", "[]", nil)
	gh.on("-X DELETE", "", errors.New("gh api: HTTP 404: Label does not exist"))
	if err := NewLabelWriter(gh, testStatuses).Set(context.Background(), testRef, RoleDone); err != nil {
		t.Fatal(err)
	}
}

func TestIssueNotFoundIsDistinguished(t *testing.T) {
	t.Run("label writer 404 on issue", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("api repos/o/r/labels/", "{}", nil)
		gh.on("per_page=100", "", errors.New("gh api: HTTP 404: Not Found"))
		err := NewLabelWriter(gh, testStatuses).Set(context.Background(), testRef, RoleDone)
		if !errors.Is(err, ErrIssueNotFound) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("board writer graphql not found", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectItems", "", errors.New("gh api graphql: Could not resolve to an Issue with the number of 5"))
		w := NewBoardWriter(gh, testStatuses, Board{ID: "PVT_1", URL: "https://github.com/orgs/o/projects/2"})
		if err := w.Set(context.Background(), testRef, RoleDone); !errors.Is(err, ErrIssueNotFound) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("board writer null issue", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("projectItems", `{"data":{"repository":{"issue":null}}}`, nil)
		w := NewBoardWriter(gh, testStatuses, Board{ID: "PVT_1", URL: "https://github.com/orgs/o/projects/2"})
		if err := w.Set(context.Background(), testRef, RoleDone); !errors.Is(err, ErrIssueNotFound) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("403 is not not-found", func(t *testing.T) {
		gh := &fakeGh{t: t}
		gh.on("api repos/o/r/labels/", "{}", nil)
		gh.on("per_page=100", "", errors.New("gh api: HTTP 403"))
		err := NewLabelWriter(gh, testStatuses).Set(context.Background(), testRef, RoleDone)
		if err == nil || errors.Is(err, ErrIssueNotFound) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestCommentAndClose(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("comments", "{}", nil)
	gh.on("-X PATCH", "{}", nil)
	if err := Comment(context.Background(), gh, testRef, "hi"); err != nil {
		t.Fatal(err)
	}
	if err := Close(context.Background(), gh, testRef); err != nil {
		t.Fatal(err)
	}
	if !gh.called("repos/o/r/issues/5/comments -f body=hi") || !gh.called("repos/o/r/issues/5 -f state=closed -f state_reason=completed") {
		t.Errorf("calls: %v", gh.calls)
	}
	gh = &fakeGh{t: t}
	gh.on("comments", "", errors.New("HTTP 404"))
	if err := Comment(context.Background(), gh, testRef, "x"); !errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestIsPullRequest(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("issues/5", `{"number":5,"pull_request":{"url":"x"}}`, nil)
	if pr, err := IsPullRequest(context.Background(), gh, testRef); err != nil || !pr {
		t.Fatalf("got %v, %v", pr, err)
	}
	gh = &fakeGh{t: t}
	gh.on("issues/5", `{"number":5}`, nil)
	if pr, err := IsPullRequest(context.Background(), gh, testRef); err != nil || pr {
		t.Fatalf("got %v, %v", pr, err)
	}
	gh = &fakeGh{t: t}
	gh.on("issues/5", "", errors.New("HTTP 404"))
	if _, err := IsPullRequest(context.Background(), gh, testRef); !errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("got %v", err)
	}
	gh = &fakeGh{t: t}
	gh.on("issues/5", "", errors.New("HTTP 403"))
	if _, err := IsPullRequest(context.Background(), gh, testRef); err == nil || errors.Is(err, ErrIssueNotFound) {
		t.Fatalf("got %v", err)
	}
}
