package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

const storyTestsJava = `package acceptance;

import org.junit.jupiter.api.Disabled;
import org.junit.jupiter.api.Test;

class GiftWrapTest {
    @Test
    void shouldA() {
    }

    @Test
    void shouldB() {
    }

    @Test
    @Disabled("#7")
    void shouldOther() {
    }
}
`

// storyTestsActions wires a config whose at-test path holds GiftWrapTest.java
// and returns the actions and that file's path.
func storyTestsActions(t *testing.T) (actions, string) {
	t.Helper()
	repo := t.TempDir()
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Lang = projectconfig.LangJava
	cfg.SystemTest.Paths = map[string]string{"at-test": "system-test/acceptance"}
	file := filepath.Join(repo, "system-test", "acceptance", "GiftWrapTest.java")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(storyTestsJava), 0o644); err != nil {
		t.Fatal(err)
	}
	return actions{deps: Deps{Config: cfg, RepoPath: repo, Stdout: &bytes.Buffer{}}.withDefaults()}, file
}

func storyTestsCtx(names, issue string) *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Set("test-names", names)
	ctx.Set("issue-num", issue)
	return ctx
}

func TestDisableStoryTests(t *testing.T) {
	a, file := storyTestsActions(t)
	if out := a.disableStoryTests(storyTestsCtx("shouldA, shouldB", "42")); out.Err != nil {
		t.Fatal(out.Err)
	}
	got, _ := os.ReadFile(file)
	for _, want := range []string{"    @Test\n    @Disabled(\"#42\")\n    void shouldA()", "    @Test\n    @Disabled(\"#42\")\n    void shouldB()", "    @Disabled(\"#7\")\n    void shouldOther()"} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	// Run again: nothing changes.
	if out := a.disableStoryTests(storyTestsCtx("shouldA", "#42")); out.Err != nil {
		t.Fatal(out.Err)
	}
	if again, _ := os.ReadFile(file); string(again) != string(got) {
		t.Fatalf("second run changed the file:\n%s", again)
	}
	// The test-names the code side re-derives are found by the exact reason.
	names, err := a.storyDisabledTestNames("42")
	if err != nil || strings.Join(names, ",") != "shouldA,shouldB" {
		t.Fatalf("storyDisabledTestNames = %v, %v", names, err)
	}

	// Enabling removes exactly the story's annotations; #7's test stays
	// disabled, and a second run changes nothing.
	for i := 0; i < 2; i++ {
		if out := a.enableStoryTests(storyTestsCtx("", "42")); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	if enabled, _ := os.ReadFile(file); string(enabled) != storyTestsJava {
		t.Fatalf("enable did not restore the file:\n%s", enabled)
	}
	if out := a.enableStoryTests(storyTestsCtx("", "")); out.Err == nil {
		t.Fatal("want error on empty issue-num")
	}

	for _, c := range []struct{ names, issue, want string }{
		{"", "42", "test-names is empty"},
		{"shouldA", "", "issue-num is empty"},
		{"shouldMissing", "42", "shouldMissing"},
		{"shouldOther", "42", `already disabled for "#7"`},
	} {
		if out := a.disableStoryTests(storyTestsCtx(c.names, c.issue)); out.Err == nil || !strings.Contains(out.Err.Error(), c.want) {
			t.Errorf("%+v: err = %v", c, out.Err)
		}
	}
}
