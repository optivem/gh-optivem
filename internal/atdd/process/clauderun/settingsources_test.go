package clauderun

import (
	"slices"
	"testing"
)

func TestClaudeTuningArgs_SettingSources(t *testing.T) {
	args := claudeTuningArgs(RunOpts{SettingSources: "project,local"})
	i := slices.Index(args, "--setting-sources")
	if i < 0 || i+1 >= len(args) || args[i+1] != "project,local" {
		t.Errorf("args = %v", args)
	}
	if slices.Contains(claudeTuningArgs(RunOpts{}), "--setting-sources") {
		t.Error("no setting sources: no flag")
	}
}
