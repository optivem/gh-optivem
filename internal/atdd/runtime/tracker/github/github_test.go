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

// TestSetStatus_EveryStatus checks the GitHub mapping of every canonical
// status (optivem/gh-optivem#389): the native status over REST, the status's
// `status:` label added and every other `status:` label removed, other labels
// left alone.
func TestSetStatus_EveryStatus(t *testing.T) {
	want := map[string][2]string{
		tracker.StatusBacklog:                      {"Backlog", ""},
		tracker.StatusSelectionInReview:            {"In review", "status:selection-in-review"},
		tracker.StatusSelected:                     {"Todo", "status:selected"},
		tracker.StatusBusinessNeedsInPreparation:   {"In progress", "status:business-needs-in-preparation"},
		tracker.StatusBusinessNeedsPrepared:        {"In review", "status:business-needs-prepared"},
		tracker.StatusBusinessNeedsInDiscovery:     {"In review", "status:business-needs-in-discovery"},
		tracker.StatusBusinessNeedsDiscovered:      {"Todo", "status:business-needs-discovered"},
		tracker.StatusAcceptanceCriteriaInProgress: {"In progress", "status:acceptance-criteria-in-progress"},
		tracker.StatusAcceptanceCriteriaDrafted:    {"In review", "status:acceptance-criteria-drafted"},
		tracker.StatusAcceptanceCriteriaInReview:   {"In review", "status:acceptance-criteria-in-review"},
		tracker.StatusAcceptanceCriteriaApproved:   {"Todo", "status:acceptance-criteria-approved"},
		tracker.StatusAcceptanceTestsInProgress:    {"In progress", "status:acceptance-tests-in-progress"},
		tracker.StatusAcceptanceTestsDrafted:       {"In review", "status:acceptance-tests-drafted"},
		tracker.StatusAcceptanceTestsInReview:      {"In review", "status:acceptance-tests-in-review"},
		tracker.StatusAcceptanceTestsBlocked:       {"Todo", "status:acceptance-tests-blocked"},
		tracker.StatusAcceptanceTestsFixInProgress: {"In progress", "status:acceptance-tests-fix-in-progress"},
		tracker.StatusAcceptanceTestsApproved:      {"Todo", "status:acceptance-tests-approved"},
		tracker.StatusDesignDrafted:                {"In review", "status:design-drafted"},
		tracker.StatusDesignInReview:               {"In review", "status:design-in-review"},
		tracker.StatusDesignApproved:               {"Todo", "status:design-approved"},
		tracker.StatusCodeInProgress:               {"In progress", "status:code-in-progress"},
		tracker.StatusCodeBlocked:                  {"Todo", "status:code-blocked"},
		tracker.StatusCodeFixInProgress:            {"In progress", "status:code-fix-in-progress"},
		tracker.StatusDevelopmentDone:              {"In progress", "status:development-done"},
		tracker.StatusInAcceptanceStage:            {"In progress", "status:in-acceptance-stage"},
		tracker.StatusAcceptanceStagePassed:        {"In progress", "status:acceptance-stage-passed"},
		tracker.StatusInQAStage:                    {"In progress", "status:in-qa-stage"},
		tracker.StatusQAStagePassed:                {"In progress", "status:qa-stage-passed"},
		tracker.StatusInProductionStage:            {"In progress", "status:in-production-stage"},
		tracker.StatusDone:                         {"Done", ""},
	}
	if len(want) != len(tracker.Statuses) {
		t.Fatalf("test covers %d statuses, tracker has %d", len(want), len(tracker.Statuses))
	}
	for _, status := range tracker.Statuses {
		native, label := want[status][0], want[status][1]
		t.Run(status, func(t *testing.T) {
			gh := newFakeRunner(t)
			// The issue carries a stale status label, a foreign label and,
			// for a labelled status, not yet its own.
			gh.on(patchStatusArgs(native), issueJSON(42, "status:stale", "P1"), nil)
			var calls [][]string
			if label != "" {
				calls = append(calls, addLabelArgs(label))
			}
			calls = append(calls, removeLabelArgs("status:stale"))
			for _, c := range calls {
				gh.on(c, []byte(`{}`), nil)
			}
			if err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", strings.ToLower(status)); err != nil {
				t.Fatalf("SetStatus(%q): %v", status, err)
			}
			want := append([][]string{patchStatusArgs(native)}, calls...)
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

// TestSetStatus_LabelAlreadySet: a status whose label is already on the issue
// sets only the native status.
func TestSetStatus_LabelAlreadySet(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(patchStatusArgs("In review"), issueJSON(42, "status:acceptance-tests-in-review"), nil)
	if err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", tracker.StatusTestsInReview); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 1 {
		t.Errorf("calls = %v, want only the PATCH", gh.calls)
	}
}

// TestSetStatus_RejectsUnknownStatus: the retired names are rejected with an
// error naming the canonical statuses, before any gh call.
func TestSetStatus_RejectsUnknownStatus(t *testing.T) {
	gh := newFakeRunner(t)
	tr := mustNew(t, repoURL, gh)
	for _, s := range []string{"Todo", "In progress", "In review", "In review (tests)", "In review (code)", "Shipped", ""} {
		err := tr.SetStatus(context.Background(), "optivem/shop#42", s)
		if !errors.Is(err, ErrUnknownStatus) || !errors.Is(err, tracker.ErrUnknownStatus) {
			t.Errorf("SetStatus(%q): want ErrUnknownStatus, got %v", s, err)
			continue
		}
		for _, c := range tracker.Statuses {
			if !strings.Contains(err.Error(), `"`+c+`"`) {
				t.Errorf("SetStatus(%q) error %q does not name %q", s, err, c)
			}
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("calls = %v, want none", gh.calls)
	}
}

func TestSetStatus_RejectsMalformedHandle(t *testing.T) {
	tr := mustNew(t, repoURL, newFakeRunner(t))
	for _, h := range []string{"", "optivem/shop", "#42", "shop#42", "optivem/shop#x", "optivem/shop#0", "PVT_x:PVTI_y"} {
		if err := tr.SetStatus(context.Background(), h, tracker.StatusReady); err == nil {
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
	gh.on(addLabelArgs("status:acceptance-tests-in-review"), nil, errors.New("gh: boom"))
	err := mustNew(t, repoURL, gh).SetStatus(context.Background(), "optivem/shop#42", tracker.StatusTestsInReview)
	if err == nil || !strings.Contains(err.Error(), `add label "status:acceptance-tests-in-review"`) {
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

// ---------------------------------------------------------------------------
// Classify / ReadBody
// The autonomous session passes only the handle (optivem/gh-optivem#471).
func TestReadBody_AddressesByHandleWithoutURL(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(
		[]string{"issue", "view", "72", "--json", "body", "--repo", "optivem/shop"},
		[]byte(`{"body":"## Description\n"}`),
		nil,
	)
	tr := mustNew(t, "https://github.com/optivem/shop", gh)
	got, err := tr.ReadBody(context.Background(), tracker.Issue{ID: "72", Handle: "optivem/shop#72"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "## Description\n" {
		t.Errorf("ReadBody: got %q", got)
	}
}

func TestReadBody_NoURLNoHandleFails(t *testing.T) {
	tr := mustNew(t, "https://github.com/optivem/shop", newFakeRunner(t))
	if _, err := tr.ReadBody(context.Background(), tracker.Issue{ID: "72"}); err == nil {
		t.Fatal("want an error with neither URL nor handle")
	}
}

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

// ---------------------------------------------------------------------------
// Claim (optivem/gh-optivem#390)
// ---------------------------------------------------------------------------

// claimRunner answers the issue reads of a claim in turn (reads[0] before
// the move, reads[1] the re-read after it) and the move's PATCH and label
// calls from canned responses.
func claimRunner(t *testing.T, reads ...[]byte) *fakeRunner {
	gh := newFakeRunner(t)
	n := 0
	get := joinArgs(getIssueArgs("optivem/shop", 42))
	gh.fallback = func(args []string) ([]byte, error) {
		if joinArgs(args) != get {
			t.Fatalf("gh: unexpected invocation %v", args)
		}
		if n >= len(reads) {
			t.Fatalf("gh: issue read %d, only %d expected", n+1, len(reads))
		}
		n++
		return reads[n-1], nil
	}
	return gh
}

func nativeIssueJSON(native string) []byte {
	return []byte(fmt.Sprintf(`{"number":42,"title":"t","html_url":"https://github.com/optivem/shop/issues/42","labels":[],"status":{"name":%q}}`, native))
}

// A ticket at from is read, moved (status and label) and read again at to.
func TestClaim_MovesATicketAtFrom(t *testing.T) {
	gh := claimRunner(t, issueJSON(42, "status:acceptance-criteria-approved", "P1"), issueJSON(42, "status:acceptance-tests-in-progress", "P1"))
	gh.on(patchStatusArgs("In progress"), issueJSON(42, "status:acceptance-criteria-approved", "P1"), nil)
	gh.on(addLabelArgs("status:acceptance-tests-in-progress"), []byte(`{}`), nil)
	gh.on(removeLabelArgs("status:acceptance-criteria-approved"), []byte(`{}`), nil)
	if err := mustNew(t, repoURL, gh).Claim(context.Background(), "optivem/shop#42", tracker.StatusReady, tracker.StatusTestsInProgress); err != nil {
		t.Fatal(err)
	}
	want := [][]string{getIssueArgs("optivem/shop", 42), patchStatusArgs("In progress"), addLabelArgs("status:acceptance-tests-in-progress"), removeLabelArgs("status:acceptance-criteria-approved"), getIssueArgs("optivem/shop", 42)}
	if len(gh.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", gh.calls, want)
	}
	for i := range want {
		if joinArgs(gh.calls[i]) != joinArgs(want[i]) {
			t.Errorf("call %d = %v, want %v", i, gh.calls[i], want[i])
		}
	}
}

// Backlog carries no label: a claim from Backlog reads the native status.
func TestClaim_FromBacklogReadsTheNativeStatus(t *testing.T) {
	gh := claimRunner(t, nativeIssueJSON("Backlog"), issueJSON(42, "status:acceptance-criteria-in-progress"))
	gh.on(patchStatusArgs("In progress"), nativeIssueJSON("Backlog"), nil)
	gh.on(addLabelArgs("status:acceptance-criteria-in-progress"), []byte(`{}`), nil)
	if err := mustNew(t, repoURL, gh).Claim(context.Background(), "optivem/shop#42", tracker.StatusBacklog, tracker.StatusAcceptanceCriteriaInProgress); err != nil {
		t.Fatal(err)
	}
}

// A ticket not at from is not moved: the error names the ticket, the status
// found and the status expected.
func TestClaim_WrongStatusFailsWithoutMoving(t *testing.T) {
	gh := claimRunner(t, issueJSON(42, "status:acceptance-tests-in-progress"))
	err := mustNew(t, repoURL, gh).Claim(context.Background(), "optivem/shop#42", tracker.StatusReady, tracker.StatusTestsInProgress)
	if !errors.Is(err, tracker.ErrClaimLost) || !strings.Contains(err.Error(), "optivem/shop#42 is Acceptance Tests In Progress, expected Acceptance Criteria Approved: another run may have claimed it") {
		t.Fatalf("err = %v, want the lost claim", err)
	}
	if len(gh.calls) != 1 {
		t.Errorf("calls = %v, want only the read", gh.calls)
	}
}

// Another run moved the ticket between the check and the move: the re-read
// finds it not at to and the claim fails loudly.
func TestClaim_RaceCaughtOnTheReRead(t *testing.T) {
	gh := claimRunner(t, issueJSON(42, "status:acceptance-tests-approved"), issueJSON(42, "status:development-done"))
	gh.on(patchStatusArgs("In progress"), issueJSON(42, "status:acceptance-tests-approved"), nil)
	gh.on(addLabelArgs("status:code-in-progress"), []byte(`{}`), nil)
	gh.on(removeLabelArgs("status:acceptance-tests-approved"), []byte(`{}`), nil)
	err := mustNew(t, repoURL, gh).Claim(context.Background(), "optivem/shop#42", tracker.StatusTestsApproved, tracker.StatusCodeInProgress)
	if !errors.Is(err, tracker.ErrClaimLost) || !strings.Contains(err.Error(), "optivem/shop#42 is Development Done, expected Code In Progress") {
		t.Fatalf("err = %v, want the race caught on the re-read", err)
	}
}

// A status that cannot be told (two status labels, a native status needing a
// label it lacks) fails the claim, never guesses.
func TestClaim_UntellableStatusFails(t *testing.T) {
	for _, read := range [][]byte{issueJSON(42, "status:acceptance-criteria-approved", "status:acceptance-tests-in-review"), nativeIssueJSON("In progress")} {
		gh := claimRunner(t, read)
		if err := mustNew(t, repoURL, gh).Claim(context.Background(), "optivem/shop#42", tracker.StatusReady, tracker.StatusTestsInProgress); err == nil || errors.Is(err, tracker.ErrClaimLost) {
			t.Errorf("read %s: err = %v, want a status-cannot-be-told error", read, err)
		}
	}
}

// Closed reads the issue state, whatever its status labels say.
func TestClosed_ReadsTheIssueState(t *testing.T) {
	for state, want := range map[string]bool{"closed": true, "open": false} {
		read := []byte(fmt.Sprintf(`{"number":42,"state":%q,"labels":[{"name":"status:code-in-progress"}]}`, state))
		got, err := mustNew(t, repoURL, claimRunner(t, read)).Closed(context.Background(), "optivem/shop#42")
		if err != nil || got != want {
			t.Errorf("state %s: got %v, %v; want %v", state, got, err, want)
		}
	}
}
