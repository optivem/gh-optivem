package actions

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

func behaviourCtx(t *testing.T, a actions) *statemachine.Context {
	t.Helper()
	ctx := statemachine.NewContext()
	if out := a.recordBehaviourBase(ctx); out.Err != nil {
		t.Fatalf("record-behaviour-base: %v", out.Err)
	}
	return ctx
}

func TestRecordBehaviourBase_ResumeKeepsBase(t *testing.T) {
	repo := gitRepo(t, baseRepoFiles)
	a := newActions(Deps{Config: characterizeConfig(), RepoPath: repo, Stdout: &bytes.Buffer{}})
	ctx := behaviourCtx(t, a)
	head := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	if got := ctx.GetString(CtxKeyBehaviourBaseCommit); got != head {
		t.Fatalf("behaviour-base-commit = %q, want %s", got, head)
	}
	writeRepoFile(t, repo, "system-test/driver/system/Api.java", "class Api {}\n")
	commitAll(t, repo, "later")
	if out := a.recordBehaviourBase(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyBehaviourBaseCommit); got != head {
		t.Errorf("resumed base = %q, want the original %s", got, head)
	}
}

func TestCheckBehaviourUnchanged(t *testing.T) {
	cases := []struct {
		name      string
		change    func(t *testing.T, repo string)
		wantFiles string // "" = unchanged
	}{
		{"nothing changed", func(*testing.T, string) {}, ""},
		{"driver adapter committed", func(t *testing.T, repo string) {
			writeRepoFile(t, repo, "system-test/driver/system/Api.java", "class Api {}\n")
			commitAll(t, repo, "adapter")
		}, ""},
		{"acceptance test committed", func(t *testing.T, repo string) {
			writeRepoFile(t, repo, "system-test/at/OrderTest.java", "class OrderTest {}\n")
			commitAll(t, repo, "at")
		}, "system-test/at/OrderTest.java"},
		{"DSL port untracked", func(t *testing.T, repo string) {
			writeRepoFile(t, repo, "system-test/dsl/port/New.java", "interface New {}\n")
		}, "system-test/dsl/port/New.java"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := gitRepo(t, baseRepoFiles)
			a := newActions(Deps{Config: characterizeConfig(), RepoPath: repo, Stdout: &bytes.Buffer{}})
			ctx := behaviourCtx(t, a)
			c.change(t, repo)
			if out := a.checkBehaviourUnchanged(ctx); out.Err != nil {
				t.Fatal(out.Err)
			}
			unchanged, _ := ctx.State[CtxKeyBehaviourUnchanged].(bool)
			if unchanged != (c.wantFiles == "") {
				t.Fatalf("behaviour-unchanged = %v, want %v", unchanged, c.wantFiles == "")
			}
			if got := ctx.GetString(CtxKeyBehaviourChangedFiles); got != c.wantFiles {
				t.Errorf("behaviour-changed-files = %q, want %q", got, c.wantFiles)
			}
			// A pass clears the base so the next cycle records its own; a
			// halt keeps it for the re-run.
			if kept := ctx.GetString(CtxKeyBehaviourBaseCommit) != ""; kept == unchanged {
				t.Errorf("base kept = %v after behaviour-unchanged = %v", kept, unchanged)
			}
		})
	}
}

func TestCheckBehaviourUnchanged_NotRecordedIsHardError(t *testing.T) {
	a := newActions(Deps{Config: characterizeConfig(), Stdout: &bytes.Buffer{}})
	if out := a.checkBehaviourUnchanged(statemachine.NewContext()); out.Err == nil || !strings.Contains(out.Err.Error(), "record-behaviour-base") {
		t.Fatalf("Err = %v, want the record-behaviour-base wiring error", out.Err)
	}
}

// optivem/gh-optivem#345: the opt-in (call-site param plus the stamped
// label) allows an acceptance-test change; the label alone does not.
func TestCheckBehaviourUnchanged_TidyOptIn(t *testing.T) {
	for _, c := range []struct {
		name   string
		params map[string]string
		want   bool
	}{
		{"opted in", map[string]string{ParamTidyOptIn: "true"}, true},
		{"label without the call site", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo := gitRepo(t, baseRepoFiles)
			a := newActions(Deps{Config: characterizeConfig(), RepoPath: repo, Stdout: &bytes.Buffer{}})
			ctx := behaviourCtx(t, a)
			ctx.Set(CtxKeyTidyAcceptanceTests, true)
			ctx.Params = c.params
			writeRepoFile(t, repo, "system-test/at/OrderTest.java", "class OrderTest {}\n")
			if out := a.checkBehaviourUnchanged(ctx); out.Err != nil {
				t.Fatal(out.Err)
			}
			if got, _ := ctx.State[CtxKeyBehaviourUnchanged].(bool); got != c.want {
				t.Errorf("behaviour-unchanged = %v, want %v", got, c.want)
			}
		})
	}
}

// labelTracker is a fakeTracker with labels (tracker.LabelReader).
type labelTracker struct {
	fakeTracker
	labels   []string
	subtypes []string
}

func (l *labelTracker) Labels(context.Context, tracker.Issue) ([]string, error) { return l.labels, nil }
func (l *labelTracker) Subtypes(context.Context, tracker.Issue) ([]string, error) {
	return l.subtypes, nil
}

func TestParseTicket_StampsTidyAcceptanceTests(t *testing.T) {
	const body = "## Checklist\n\n- [ ] Rename the order tests\n"
	cases := []struct {
		name string
		tk   tracker.Tracker
		want bool
	}{
		{"test-refactor with the label", &labelTracker{fakeTracker: fakeTracker{body: body}, labels: []string{"subtype:test-refactor", TidyAcceptanceTestsLabel}, subtypes: []string{"test-refactor"}}, true},
		{"system-refactor with the label", &labelTracker{fakeTracker: fakeTracker{body: body}, labels: []string{"subtype:system-refactor", TidyAcceptanceTestsLabel}, subtypes: []string{"system-refactor"}}, false},
		{"test-refactor without the label", &labelTracker{fakeTracker: fakeTracker{body: body}, labels: []string{"subtype:test-refactor"}, subtypes: []string{"test-refactor"}}, false},
		{"tracker without labels", &fakeTracker{body: body}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newActions(Deps{Tracker: c.tk})
			ctx := statemachine.NewContext()
			seedIssue(ctx)
			if out := a.parseTicket(ctx); out.Err != nil {
				t.Fatal(out.Err)
			}
			got, ok := ctx.State[CtxKeyTidyAcceptanceTests].(bool)
			if !ok || got != c.want {
				t.Errorf("tidy-acceptance-tests = %v (set %v), want %v", got, ok, c.want)
			}
		})
	}
}
