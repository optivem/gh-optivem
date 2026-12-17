package orchestrate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestAgentOptions_OnlyTheStepsCommandsAndNoSettingsFile(t *testing.T) {
	r := &Real{Cfg: shopConfig(t), Dir: t.TempDir(), LogDir: t.TempDir(), Tracker: &boardStub{}}
	for _, s := range Settings() {
		opts, err := r.agentOptions(context.Background(), Job{Setting: s, Ticket: Ticket{ID: "7"}, Attempt: 1, Attempts: 1, Values: map[string]string{}})
		if err != nil {
			t.Fatal(err)
		}
		if opts.SettingSources != clauderun.SettingSourcesNone {
			t.Errorf("%s: setting sources = %q", s.Agent, opts.SettingSources)
		}
		for _, tool := range opts.AllowedTools {
			if strings.HasPrefix(tool, "Bash(") && !slices.Contains([]string{"Bash(gh optivem system-test compile*)", "Bash(gh optivem system-test run *)", "Bash(gh optivem system start*)", "Bash(gh optivem output write *)"}, tool) {
				t.Errorf("%s may run %s", s.Agent, tool)
			}
		}
		if slices.Contains(opts.AllowedTools, "Bash(gh optivem *)") {
			t.Errorf("%s may run any gh optivem command", s.Agent)
		}
	}
}

func TestHideSystemCode_TheTestsWritersCheckoutHasNoSystemCode(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	r.Cfg = &projectconfig.Config{}
	r.Cfg.System.Path = "system"
	write(t, r.Dir, "system/App.java", "code")
	write(t, r.Dir, "tests/AT.java", "test")
	_, _ = r.git(ctx, "add", ".")
	_, _ = r.git(ctx, "commit", "-q", "-m", "x")
	restore, err := r.hideSystemCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "system", "App.java")); err == nil {
		t.Error("the system's code is still in the checkout")
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "tests", "AT.java")); err != nil {
		t.Errorf("the tests stay: %v", err)
	}
	if files, _ := r.dirty(ctx); len(files) != 0 {
		t.Errorf("hiding changes nothing git reports: %v", files)
	}
	// A crash leaves it sparse: the next Ready puts the code back.
	if err := r.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "system", "App.java")); err != nil {
		t.Errorf("the system's code is back: %v", err)
	}
	if err := restore(ctx); err != nil {
		t.Errorf("restoring twice is fine: %v", err)
	}
}
