package actions

import (
	"bytes"
	"strings"
	"testing"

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
