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

// The dispatch's own Env (a per-ticket checkout's GH_OPTIVEM_CONFIG) reaches
// the agent, with outputs declared or not, and wins over an inherited value.
func TestSubprocessEnv_TheDispatchsEnvIsAlwaysAdded(t *testing.T) {
	t.Setenv("GH_OPTIVEM_CONFIG", "main/gh-optivem.yaml")
	for _, opts := range []RunOpts{
		{Env: []string{"GH_OPTIVEM_CONFIG=story-7/gh-optivem.yaml"}},
		{Env: []string{"GH_OPTIVEM_CONFIG=story-7/gh-optivem.yaml"}, OutputFilePath: "out.jsonl", OutputKeysSpec: "failure:string"},
	} {
		env := subprocessEnv(opts)
		last := ""
		for _, kv := range env {
			if len(kv) > len("GH_OPTIVEM_CONFIG=") && kv[:len("GH_OPTIVEM_CONFIG=")] == "GH_OPTIVEM_CONFIG=" {
				last = kv
			}
		}
		if last != "GH_OPTIVEM_CONFIG=story-7/gh-optivem.yaml" {
			t.Errorf("opts %+v: last GH_OPTIVEM_CONFIG = %q", opts.Env, last)
		}
	}
}
