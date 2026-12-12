package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// ---------------------------------------------------------------------------
// Compile-time interface assertion
// ---------------------------------------------------------------------------

// *Tracker must satisfy tracker.Tracker — the assignment is a
// compile-time assertion that every interface method is present on the
// receiver.
var _ tracker.Tracker = (*Tracker)(nil)

// ---------------------------------------------------------------------------
// Fakes
// ---------------------------------------------------------------------------

// fakeRunner records each invocation and returns canned responses keyed
// by the joined argv. Unmatched invocations are an explicit test failure
// — surfaces argv drift loudly.
type fakeRunner struct {
	t        *testing.T
	calls    [][]string
	canned   map[string]cannedResponse
	fallback func(args []string) ([]byte, error)
}

type cannedResponse struct {
	out []byte
	err error
}

func newFakeRunner(t *testing.T) *fakeRunner {
	return &fakeRunner{t: t, canned: map[string]cannedResponse{}}
}

func (f *fakeRunner) on(args []string, out []byte, err error) {
	f.canned[joinArgs(args)] = cannedResponse{out: out, err: err}
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	if r, ok := f.canned[joinArgs(args)]; ok {
		return r.out, r.err
	}
	if f.fallback != nil {
		return f.fallback(args)
	}
	f.t.Fatalf("gh: unexpected invocation %v (no canned response)", args)
	return nil, fmt.Errorf("unreachable")
}

func joinArgs(args []string) string {
	return strings.Join(args, "\x00")
}

// ---------------------------------------------------------------------------
// Fixtures — REST issue payloads
// ---------------------------------------------------------------------------

const repoURL = "https://github.com/optivem/shop"

func issueJSON(num int, labels ...string) []byte {
	ls := make([]string, 0, len(labels))
	for _, l := range labels {
		ls = append(ls, fmt.Sprintf(`{"name":%q}`, l))
	}
	return []byte(fmt.Sprintf(`{"number":%d,"title":"top ready","html_url":"https://github.com/optivem/shop/issues/%d","labels":[%s],"status":{"name":"Todo"}}`,
		num, num, strings.Join(ls, ",")))
}

func getIssueArgs(repo string, num int) []string {
	return []string{"api", "-H", apiVersionHeader, "repos/" + repo + "/issues/" + strconv.Itoa(num)}
}

func patchStatusArgs(native string) []string {
	return []string{"api", "-H", apiVersionHeader, "-X", "PATCH", "repos/optivem/shop/issues/42", "-f", "status=" + native}
}

func addLabelArgs(label string) []string {
	return []string{"api", "-X", "POST", "repos/optivem/shop/issues/42/labels", "-f", "labels[]=" + label}
}

func removeLabelArgs(label string) []string {
	return []string{"api", "-X", "DELETE", "repos/optivem/shop/issues/42/labels/" + label}
}

// assertNoProjectCalls fails when any recorded call reaches Projects v2
// (GraphQL projectV2 or `gh project`).
func assertNoProjectCalls(t *testing.T, calls [][]string) {
	t.Helper()
	for _, c := range calls {
		j := strings.Join(c, " ")
		if strings.Contains(j, "projectV2") || (len(c) > 0 && c[0] == "project") || strings.Contains(j, "graphql") {
			t.Errorf("unexpected Projects v2 / GraphQL call: %v", c)
		}
	}
}

// ---------------------------------------------------------------------------
// New
// ---------------------------------------------------------------------------

func TestNew_RejectsBadURL(t *testing.T) {
	for _, u := range []string{
		"", "not a url", "https://example.com/optivem/shop",
		"https://github.com/optivem", "https://github.com/orgs/optivem",
		"https://github.com/optivem/shop/issues/42",
	} {
		if _, err := New(u, newFakeRunner(t)); err == nil {
			t.Errorf("New(%q): want error, got nil", u)
		}
	}
}

func TestNew_AcceptsRepoAndLegacyProjectURLs(t *testing.T) {
	for _, tc := range []struct{ url, repo string }{
		{repoURL, "optivem/shop"},
		{repoURL + "/", "optivem/shop"},
		{repoURL + ".git", "optivem/shop"},
		{"https://github.com/my-org/my.repo_x", "my-org/my.repo_x"},
		{"https://github.com/orgs/optivem/projects/20", ""},
		{"https://github.com/users/jdoe/projects/3", ""},
	} {
		tr, err := New(tc.url, newFakeRunner(t))
		if err != nil {
			t.Errorf("New(%q): %v", tc.url, err)
			continue
		}
		if tr.repo != tc.repo {
			t.Errorf("New(%q).repo = %q, want %q", tc.url, tr.repo, tc.repo)
		}
	}
}

// ---------------------------------------------------------------------------
// FindIssue
// ---------------------------------------------------------------------------

func TestFindIssue_ByID(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(getIssueArgs("optivem/shop", 42), issueJSON(42), nil)
	got, err := mustNew(t, repoURL, gh).FindIssue(context.Background(), "42")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	want := tracker.Issue{ID: "42", Title: "top ready", URL: "https://github.com/optivem/shop/issues/42", Handle: "optivem/shop#42"}
	if got != want {
		t.Errorf("FindIssue = %+v, want %+v", got, want)
	}
	assertNoProjectCalls(t, gh.calls)
}

var repoViewArgs = []string{"repo", "view", "--json", "nameWithOwner"}

// captureWarn swaps warnOut for the test and returns what was written.
func captureWarn(t *testing.T) *strings.Builder {
	t.Helper()
	var b strings.Builder
	old := warnOut
	warnOut = &b
	t.Cleanup(func() { warnOut = old })
	return &b
}

func TestFindIssue_LegacyProjectURLResolvesRepoOnceWithWarning(t *testing.T) {
	warn := captureWarn(t)
	gh := newFakeRunner(t)
	gh.on(repoViewArgs, []byte(`{"nameWithOwner":"optivem/shop"}`), nil)
	gh.on(getIssueArgs("optivem/shop", 42), issueJSON(42), nil)
	gh.on(getIssueArgs("optivem/shop", 43), issueJSON(43), nil)
	tr := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh)
	got, err := tr.FindIssue(context.Background(), "42")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if got.Handle != "optivem/shop#42" {
		t.Errorf("Handle = %q, want optivem/shop#42", got.Handle)
	}
	if _, err := tr.FindIssue(context.Background(), "43"); err != nil {
		t.Fatalf("FindIssue(43): %v", err)
	}
	views := 0
	for _, c := range gh.calls {
		if joinArgs(c) == joinArgs(repoViewArgs) {
			views++
		}
		if strings.Contains(strings.Join(c, " "), "{owner}") {
			t.Errorf("unexpected gh placeholder call: %v", c)
		}
	}
	if views != 1 {
		t.Errorf("gh repo view ran %d times, want 1", views)
	}
	w := warn.String()
	if strings.Count(w, "\n") != 1 || !strings.Contains(w, "optivem/shop") || !strings.Contains(w, "legacy Projects v2") {
		t.Errorf("warning = %q, want one line naming optivem/shop", w)
	}
}

func TestFindIssue_LegacyProjectURLUnresolvableRepoFailsLoudly(t *testing.T) {
	captureWarn(t)
	gh := newFakeRunner(t)
	gh.on(repoViewArgs, nil, errors.New("gh: not a git repository"))
	_, err := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh).FindIssue(context.Background(), "42")
	if err == nil || !strings.Contains(err.Error(), "set project.url to the repository URL, https://github.com/<owner>/<repo>") {
		t.Fatalf("FindIssue: want error naming project.url, got %v", err)
	}
	if len(gh.calls) != 1 {
		t.Errorf("calls = %v, want only the repo view", gh.calls)
	}
}

func TestFindIssue_RepoURLNeverResolvesFromCwd(t *testing.T) {
	warn := captureWarn(t)
	gh := newFakeRunner(t)
	gh.on(getIssueArgs("optivem/shop", 42), issueJSON(42), nil)
	if _, err := mustNew(t, repoURL, gh).FindIssue(context.Background(), "42"); err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if warn.Len() != 0 {
		t.Errorf("unexpected warning %q", warn.String())
	}
}

func TestFindIssue_ByURLUsesTheURLsRepo(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(getIssueArgs("optivem/shop", 42), issueJSON(42), nil)
	got, err := mustNew(t, "https://github.com/optivem/other", gh).FindIssue(context.Background(), "https://github.com/optivem/shop/issues/42")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if got.ID != "42" || got.Handle != "optivem/shop#42" {
		t.Errorf("FindIssue = %+v", got)
	}
}

func TestFindIssue_NotFound(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(getIssueArgs("optivem/shop", 99), nil, errors.New("gh: Not Found (HTTP 404)"))
	_, err := mustNew(t, repoURL, gh).FindIssue(context.Background(), "99")
	if err == nil || !strings.Contains(err.Error(), "#99 not found in optivem/shop") {
		t.Fatalf("FindIssue(99): want not-found error, got %v", err)
	}
}

func TestFindIssue_RejectsPullRequest(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(getIssueArgs("optivem/shop", 7),
		[]byte(`{"number":7,"title":"pr","html_url":"https://github.com/optivem/shop/pull/7","pull_request":{"url":"x"}}`), nil)
	_, err := mustNew(t, repoURL, gh).FindIssue(context.Background(), "7")
	if err == nil || !strings.Contains(err.Error(), "pull request") {
		t.Fatalf("FindIssue(7): want pull-request error, got %v", err)
	}
}

func TestFindIssue_RejectsEmptyAndBadInput(t *testing.T) {
	tr := mustNew(t, repoURL, newFakeRunner(t))
	for _, in := range []string{"", "0", "-3", "abc", "https://github.com/optivem/shop/pull/4"} {
		if _, err := tr.FindIssue(context.Background(), in); err == nil {
			t.Errorf("FindIssue(%q): want error, got nil", in)
		}
	}
}

// ---------------------------------------------------------------------------
// SetStatus
// ---------------------------------------------------------------------------

// TestSetStatus_Flow walks the story through every move of the approved
// status flow and checks each sets the native status over REST, adds the
// review label with each In review move and removes it on leaving.
func TestSetStatus_Flow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    string
		before    []string // labels on the issue after the PATCH
		native    string
		wantCalls [][]string
	}{
		{name: "backlog", status: tracker.StatusBacklog, native: "Backlog"},
		{name: "todo", status: tracker.StatusTodo, native: "Todo"},
		{name: "in progress (test side)", status: tracker.StatusInProgress, native: "In progress"},
		{name: "in review tests", status: tracker.StatusInReviewTests, native: "In review",
			wantCalls: [][]string{addLabelArgs("tests")}},
		{name: "in progress (system side) drops tests", status: tracker.StatusInProgress, before: []string{"tests", "P1"}, native: "In progress",
			wantCalls: [][]string{removeLabelArgs("tests")}},
		{name: "in review code", status: tracker.StatusInReviewCode, before: []string{"P1"}, native: "In review",
			wantCalls: [][]string{addLabelArgs("code")}},
		{name: "done drops code", status: tracker.StatusDone, before: []string{"code"}, native: "Done",
			wantCalls: [][]string{removeLabelArgs("code")}},
		{name: "done to todo on red CI", status: tracker.StatusAfterMerge(false), native: "Todo"},
		{name: "in review code replaces stale tests label", status: tracker.StatusInReviewCode, before: []string{"tests"}, native: "In review",
			wantCalls: [][]string{addLabelArgs("code"), removeLabelArgs("tests")}},
		{name: "label already set", status: tracker.StatusInReviewTests, before: []string{"tests"}, native: "In review"},
		{name: "legacy Ready is Todo", status: "Ready", native: "Todo"},
		{name: "legacy In acceptance is the code review", status: "In acceptance", native: "In review",
			wantCalls: [][]string{addLabelArgs("code")}},
		{name: "case-insensitive", status: "IN PROGRESS", native: "In progress"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := newFakeRunner(t)
			gh.on(patchStatusArgs(tc.native), issueJSON(42, tc.before...), nil)
			for _, c := range tc.wantCalls {
				gh.on(c, []byte(`{}`), nil)
			}
			if err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", tc.status); err != nil {
				t.Fatalf("SetStatus(%q): %v", tc.status, err)
			}
			want := append([][]string{patchStatusArgs(tc.native)}, tc.wantCalls...)
			if len(gh.calls) != len(want) {
				t.Fatalf("calls = %v, want %v", gh.calls, want)
			}
			for i := range want {
				if joinArgs(gh.calls[i]) != joinArgs(want[i]) {
					t.Errorf("call %d = %v, want %v", i, gh.calls[i], want[i])
				}
			}
			assertNoProjectCalls(t, gh.calls)
		})
	}
}

func TestSetStatus_RejectsUnknownStatus(t *testing.T) {
	tr := mustNew(t, repoURL, newFakeRunner(t))
	for _, s := range []string{"In review", "Shipped", ""} {
		err := tr.SetStatus(context.Background(), "optivem/shop#42", s)
		if !errors.Is(err, ErrUnknownStatus) {
			t.Errorf("SetStatus(%q): want ErrUnknownStatus, got %v", s, err)
		}
	}
}

func TestSetStatus_RejectsMalformedHandle(t *testing.T) {
	tr := mustNew(t, repoURL, newFakeRunner(t))
	for _, h := range []string{"", "optivem/shop", "#42", "shop#42", "optivem/shop#x", "optivem/shop#0", "PVT_x:PVTI_y"} {
		if err := tr.SetStatus(context.Background(), h, tracker.StatusTodo); err == nil {
			t.Errorf("SetStatus(handle %q): want error, got nil", h)
		}
	}
}

func TestSetStatus_PatchErrorFailsLoudly(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(patchStatusArgs("Done"), nil, errors.New("gh: Forbidden (HTTP 403)"))
	err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", tracker.StatusDone)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), `"Done"`) {
		t.Fatalf("SetStatus: want wrapped 403, got %v", err)
	}
}

func TestSetStatus_LabelErrorFailsLoudly(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(patchStatusArgs("In review"), issueJSON(42), nil)
	gh.on(addLabelArgs("tests"), nil, errors.New("gh: boom"))
	err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", tracker.StatusInReviewTests)
	if err == nil || !strings.Contains(err.Error(), `add label "tests"`) {
		t.Fatalf("SetStatus: want label error, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Verify
// ---------------------------------------------------------------------------

func TestVerify_HappyPath(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on([]string{"api", "-H", apiVersionHeader, "repos/optivem/shop"}, []byte(`{"full_name":"optivem/shop"}`), nil)
	if err := mustNew(t, repoURL, gh).Verify(context.Background()); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	assertNoProjectCalls(t, gh.calls)
}

func TestVerify_NotAccessible(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on([]string{"api", "-H", apiVersionHeader, "repos/optivem/shop"}, nil, errors.New("gh: Not Found (HTTP 404)"))
	err := mustNew(t, repoURL, gh).Verify(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not accessible") || !strings.Contains(err.Error(), "optivem/shop") {
		t.Fatalf("Verify: want not-accessible error, got %v", err)
	}
}

func TestVerify_LegacyProjectURLValidatesResolvedRepo(t *testing.T) {
	warn := captureWarn(t)
	gh := newFakeRunner(t)
	gh.on(repoViewArgs, []byte(`{"nameWithOwner":"optivem/shop"}`), nil)
	gh.on([]string{"api", "-H", apiVersionHeader, "repos/optivem/shop"}, []byte(`{}`), nil)
	if err := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh).Verify(context.Background()); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !strings.Contains(warn.String(), "optivem/shop") {
		t.Errorf("warning = %q, want it to name the resolved repo", warn.String())
	}
}

func TestVerify_LegacyProjectURLUnresolvableRepo(t *testing.T) {
	captureWarn(t)
	gh := newFakeRunner(t)
	gh.on(repoViewArgs, nil, errors.New("gh: no git remotes"))
	err := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh).Verify(context.Background())
	if err == nil || !strings.Contains(err.Error(), "project.url") {
		t.Fatalf("Verify: want error naming project.url, got %v", err)
	}
}

// TestSetStatus_InRefinementIsNoOp: there is no In refinement status, so
// the legacy name must not demote a Todo / In progress ticket to Backlog
// nor touch its labels — no gh call at all.
func TestSetStatus_InRefinementIsNoOp(t *testing.T) {
	gh := newFakeRunner(t)
	for _, s := range []string{"In refinement", " in REFINEMENT "} {
		if err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", s); err != nil {
			t.Fatalf("SetStatus(%q): %v", s, err)
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("calls = %v, want none", gh.calls)
	}
}

// ---------------------------------------------------------------------------
// Classify / ReadBody
// ---------------------------------------------------------------------------

func TestClassify_NativeIssueType(t *testing.T) {
	for _, tc := range []struct {
		name         string
		responseJSON string
		wantKind     string
		wantOK       bool
	}{
		{name: "story", responseJSON: `{"data":{"repository":{"issue":{"issueType":{"name":"Story"}}}}}`, wantKind: "story", wantOK: true},
		{name: "bug", responseJSON: `{"data":{"repository":{"issue":{"issueType":{"name":"Bug"}}}}}`, wantKind: "bug", wantOK: true},
		{name: "task_uppercase", responseJSON: `{"data":{"repository":{"issue":{"issueType":{"name":"TASK"}}}}}`, wantKind: "task", wantOK: true},
		{name: "no_type", responseJSON: `{"data":{"repository":{"issue":{"issueType":null}}}}`, wantKind: "", wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := newFakeRunner(t)
			gh.on(
				[]string{
					"api", "graphql",
					"-f", "owner=optivem",
					"-f", "name=shop",
					"-F", "number=42",
					"-f", "query=" + issueTypeQuery,
				},
				[]byte(tc.responseJSON),
				nil,
			)
			tr := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh)
			issue := tracker.Issue{ID: "42", URL: "https://github.com/optivem/shop/issues/42"}
			kind, ok, err := tr.Classify(context.Background(), issue)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if kind != tc.wantKind || ok != tc.wantOK {
				t.Errorf("got (%q, %v), want (%q, %v)", kind, ok, tc.wantKind, tc.wantOK)
			}
		})
	}
}

func TestSubtypes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		responseJSON string
		want         []string
	}{
		{
			name:         "single",
			responseJSON: `{"labels":[{"name":"area:billing"},{"name":"subtype:system-interface-redesign"}]}`,
			want:         []string{"system-interface-redesign"},
		},
		{
			name:         "multiple",
			responseJSON: `{"labels":[{"name":"subtype:system-interface-redesign"},{"name":"subtype:system-implementation-refactoring"}]}`,
			want:         []string{"system-interface-redesign", "system-implementation-refactoring"},
		},
		{
			name:         "none",
			responseJSON: `{"labels":[{"name":"area:billing"}]}`,
			want:         nil,
		},
		{
			name:         "empty_labels",
			responseJSON: `{"labels":[]}`,
			want:         nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gh := newFakeRunner(t)
			gh.on(
				[]string{"issue", "view", "42", "--json", "labels", "--repo", "optivem/shop"},
				[]byte(tc.responseJSON),
				nil,
			)
			tr := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh)
			issue := tracker.Issue{ID: "42", URL: "https://github.com/optivem/shop/issues/42"}
			got, err := tr.Subtypes(context.Background(), issue)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fmt.Sprintf("%v", got) != fmt.Sprintf("%v", tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadBody_ReturnsRawBodyVerbatim(t *testing.T) {
	body := "## Description\n\nIntro.\n\n## Acceptance Criteria\n\n- AC1\n"
	bodyJSON, _ := json.Marshal(body)
	gh := newFakeRunner(t)
	gh.on(
		[]string{"issue", "view", "42", "--json", "body", "--repo", "optivem/shop"},
		[]byte(`{"body":`+string(bodyJSON)+`}`),
		nil,
	)
	tr := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh)
	issue := tracker.Issue{ID: "42", URL: "https://github.com/optivem/shop/issues/42"}
	got, err := tr.ReadBody(context.Background(), issue)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != body {
		t.Errorf("ReadBody: got %q, want %q (verbatim)", got, body)
	}
}

// execGh retry / 401-classification (the prevention for the transient
// keyring 401 that crashed a rehearsal at MARK_IN_PROGRESS)
// ---------------------------------------------------------------------------

func TestIs401(t *testing.T) {
	cases := map[string]bool{
		"gh: Requires authentication (HTTP 401)": true,
		"something HTTP 401 something":           true,
		"HTTP 403 forbidden":                     false,
		"GraphQL: Could not resolve to a node":   false,
		"":                                       false,
	}
	for stderr, want := range cases {
		if got := is401(stderr); got != want {
			t.Errorf("is401(%q) = %v, want %v", stderr, got, want)
		}
	}
}

func TestGhWithRetry_Transient401ThenSuccess(t *testing.T) {
	calls := 0
	slept := 0
	out, err := ghWithRetry([]string{"api", "graphql"}, func() { slept++ }, func() ([]byte, string, error) {
		calls++
		if calls == 1 {
			return nil, "gh: Requires authentication (HTTP 401)", errors.New("exit status 1")
		}
		return []byte(`{"ok":true}`), "", nil
	})
	if err != nil {
		t.Fatalf("expected success after retry, got %v", err)
	}
	if string(out) != `{"ok":true}` {
		t.Errorf("out = %q, want the second-attempt payload", out)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2 (one 401 + one retry)", calls)
	}
	if slept != 1 {
		t.Errorf("slept = %d, want exactly one backoff before the retry", slept)
	}
}

func TestGhWithRetry_Persistent401IsActionable(t *testing.T) {
	calls := 0
	_, err := ghWithRetry([]string{"api", "graphql", "-f", "query=..."}, func() {}, func() ([]byte, string, error) {
		calls++
		return nil, "gh: Requires authentication (HTTP 401)", errors.New("exit status 1")
	})
	if err == nil {
		t.Fatal("expected an error when 401 survives the retry")
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2 (initial + one retry, then give up)", calls)
	}
	msg := err.Error()
	// Actionable guidance, not the raw GraphQL argv dump.
	if !strings.Contains(msg, "gh auth refresh") {
		t.Errorf("error should tell the operator how to fix it, got: %s", msg)
	}
	if strings.Contains(msg, "query=...") {
		t.Errorf("error should not dump the raw GraphQL query, got: %s", msg)
	}
}

func TestGhWithRetry_NonAuthErrorIsNotRetried(t *testing.T) {
	calls := 0
	_, err := ghWithRetry([]string{"api", "graphql"}, func() {
		t.Fatal("must not sleep/retry on a non-401 error")
	}, func() ([]byte, string, error) {
		calls++
		return nil, "GraphQL: Could not resolve to a node", errors.New("exit status 1")
	})
	if err == nil {
		t.Fatal("expected the non-401 error to surface")
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (no retry on non-401)", calls)
	}
	if !strings.Contains(err.Error(), "Could not resolve to a node") {
		t.Errorf("non-401 stderr should be preserved verbatim, got: %s", err.Error())
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func mustNew(t *testing.T, projectURL string, gh GhRunner) *Tracker {
	t.Helper()
	tr, err := New(projectURL, gh)
	if err != nil {
		t.Fatalf("New(%q): %v", projectURL, err)
	}
	return tr
}

func TestWriteBody_RunsIssueEditWithBodyFile(t *testing.T) {
	gh := newFakeRunner(t)
	var gotBody string
	gh.fallback = func(args []string) ([]byte, error) {
		if len(args) != 7 || args[0] != "issue" || args[1] != "edit" || args[2] != "42" ||
			args[3] != "--body-file" || args[5] != "--repo" || args[6] != "optivem/shop" {
			t.Fatalf("unexpected argv %v", args)
		}
		b, err := os.ReadFile(args[4])
		if err != nil {
			t.Fatalf("read body file: %v", err)
		}
		gotBody = string(b)
		return nil, nil
	}
	tr := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh)
	issue := tracker.Issue{ID: "42", URL: "https://github.com/optivem/shop/issues/42"}
	body := "## Description\n\nx\n\n## Use Case Criteria\n\n- UC-001.1\n"
	if err := tr.WriteBody(context.Background(), issue, body); err != nil {
		t.Fatalf("WriteBody: %v", err)
	}
	if gotBody != body {
		t.Errorf("body file = %q, want %q", gotBody, body)
	}
}

func TestWriteBody_GhFailureFailsLoudly(t *testing.T) {
	gh := newFakeRunner(t)
	gh.fallback = func([]string) ([]byte, error) { return nil, fmt.Errorf("HTTP 403: Resource not accessible") }
	tr := mustNew(t, "https://github.com/orgs/optivem/projects/20", gh)
	issue := tracker.Issue{ID: "42", URL: "https://github.com/optivem/shop/issues/42"}
	err := tr.WriteBody(context.Background(), issue, "x")
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want the gh failure", err)
	}
}
