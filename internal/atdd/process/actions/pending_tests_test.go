package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func pendingActions(t *testing.T) (actions, string) {
	t.Helper()
	repo := t.TempDir()
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Lang = projectconfig.LangJava
	return actions{deps: Deps{Config: cfg, RepoPath: repo, Stdout: &bytes.Buffer{}}.withDefaults()}, filepath.Join(repo, "system-test", "pending-tests.txt")
}

func pendingCtx(names, issue string) *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Set("test-names", names)
	ctx.Set("issue-num", issue)
	return ctx
}

func TestListPendingTests(t *testing.T) {
	prev := pendingNow
	pendingNow = func() time.Time { return time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { pendingNow = prev })
	a, list := pendingActions(t)

	if out := a.listPendingTests(pendingCtx("shouldA, shouldB", "42")); out.Err != nil {
		t.Fatal(out.Err)
	}
	got, _ := os.ReadFile(list)
	for _, want := range []string{"shouldA #42 2026-12-12\n", "shouldB #42 2026-12-12\n"} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("pending list misses %q:\n%s", want, got)
		}
	}

	// Re-listing keeps the existing entry and adds only the new one.
	pendingNow = func() time.Time { return time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC) }
	if out := a.listPendingTests(pendingCtx("shouldA, shouldC", "43")); out.Err != nil {
		t.Fatal(out.Err)
	}
	got, _ = os.ReadFile(list)
	if strings.Count(string(got), "shouldA ") != 1 || !strings.Contains(string(got), "shouldA #42 2026-12-12") || !strings.Contains(string(got), "shouldC #43 2026-12-13") {
		t.Fatalf("re-list:\n%s", got)
	}

	if out := a.listPendingTests(pendingCtx("", "42")); out.Err == nil {
		t.Fatal("want error on empty test-names")
	}
	if out := a.listPendingTests(pendingCtx("shouldA", "")); out.Err == nil {
		t.Fatal("want error on empty issue-num")
	}
}

func TestRemovePendingTests(t *testing.T) {
	a, list := pendingActions(t)
	if err := os.MkdirAll(filepath.Dir(list), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "shouldA #42 2026-12-12\nshouldStray #42 2026-12-12\nshouldOther #7 2026-12-10\n"
	if err := os.WriteFile(list, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	if out := a.removePendingTests(pendingCtx("shouldA", "42")); out.Err != nil {
		t.Fatal(out.Err)
	}
	got, _ := os.ReadFile(list)
	if strings.Contains(string(got), "shouldA") || strings.Contains(string(got), "shouldStray") || !strings.Contains(string(got), "shouldOther #7") {
		t.Fatalf("want only the other story's entry left:\n%s", got)
	}

	// The last entry gone removes the file.
	if out := a.removePendingTests(pendingCtx("shouldOther", "7")); out.Err != nil {
		t.Fatal(out.Err)
	}
	if _, err := os.Stat(list); !os.IsNotExist(err) {
		t.Fatalf("want the empty list removed, stat err = %v", err)
	}

	// Nothing listed: a no-op, not an error.
	if out := a.removePendingTests(pendingCtx("shouldA", "42")); out.Err != nil {
		t.Fatal(out.Err)
	}
}
