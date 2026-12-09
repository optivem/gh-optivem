package driver

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
	"github.com/optivem/gh-optivem/internal/atdd/fixtures"
	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/agents"
)

// processFlowFile is the process definition no ATDD runtime agent may ever
// edit. A scope exception is one-off for its run (the scope-exception
// envelope), never a permanent widening of the flow's declared scopes.
const processFlowFile = "process-flow.yaml"

// TestFixerScope_NeverContainsProcessFlow guards that no fix-* recovery
// dispatch, on any fixture config, is handed process-flow.yaml: neither as a
// read/write scope key, nor as a resolved scope path, nor anywhere in its
// rendered prompt.
func TestFixerScope_NeverContainsProcessFlow(t *testing.T) {
	all, err := fixtures.All()
	if err != nil {
		t.Fatal(err)
	}
	set := agents.DefaultAgentSet()
	for _, f := range all {
		t.Run(f.Name, func(t *testing.T) {
			checkFixerScopeFixture(t, f, set)
		})
	}
}

func checkFixerScopeFixture(t *testing.T, f fixtures.Fixture, set *agents.AgentSet) {
	t.Helper()
	cfg, err := f.Load()
	if err != nil {
		t.Fatalf("config load/validate: %v", err)
	}
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("load process engine: %v", err)
	}
	if err := unrollProjectTopology(eng, cfg); err != nil {
		t.Fatal(err)
	}
	sites, _, err := process.AgentDispatchSites(eng)
	if err != nil {
		t.Fatal(err)
	}
	fixers := 0
	for _, site := range sites {
		if len(cfg.ExternalSystems) == 0 && underExternalSystemAnchor(site.Path) {
			continue
		}
		for _, d := range expandSiteAgents(t, site, set.Names()) {
			if d.state["failure-kind"] == "" {
				continue
			}
			fixers++
			opts := dryRunDispatchOptions(eng, cfg, set, site, d)
			checkFixerDispatch(t, d, opts, strings.Join(site.Path, " > "))
		}
	}
	if fixers == 0 {
		t.Fatal("no fix-* dispatches found")
	}
}

func checkFixerDispatch(t *testing.T, d siteAgent, opts clauderun.Options, path string) {
	t.Helper()
	for _, k := range append(append([]string{}, opts.ScopeRead...), opts.ScopeWrite...) {
		if strings.Contains(k, processFlowFile) {
			t.Errorf("agent %s: scope key %q names %s\n  call path: %s", d.agent, k, processFlowFile, path)
		}
	}
	for _, k := range opts.ScopeWrite {
		if p := opts.Placeholders[k]; strings.Contains(p, processFlowFile) {
			t.Errorf("agent %s: write scope key %q resolves to %q\n  call path: %s", d.agent, k, p, path)
		}
	}
	prompt, err := clauderun.RenderPrompt(opts)
	if err != nil {
		t.Errorf("agent %s: render: %v\n  call path: %s", d.agent, err, path)
		return
	}
	if strings.Contains(prompt, processFlowFile) {
		t.Errorf("agent %s: rendered prompt mentions %s\n  call path: %s", d.agent, processFlowFile, path)
	}
}

// TestRuntimeAssets_NeverMentionProcessFlow guards that no runtime prompt
// asset (agent prompts and the shared chunks concatenated with them) names
// process-flow.yaml at all. The flow is embedded in the binary — the file
// does not exist in consumer projects — and no runtime agent may edit it, so
// the simplest robust rule is that runtime prompts never mention it.
func TestRuntimeAssets_NeverMentionProcessFlow(t *testing.T) {
	checked := 0
	err := fs.WalkDir(assets.FS, "runtime", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets.FS, p)
		if err != nil {
			return err
		}
		checked++
		if strings.Contains(string(b), processFlowFile) {
			t.Errorf("%s mentions %s: runtime prompts must not reference the process definition", p, processFlowFile)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no runtime assets found")
	}
}
