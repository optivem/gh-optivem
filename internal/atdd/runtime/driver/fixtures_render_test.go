package driver

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/fixtures"
	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/agents"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/expand"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestFixtures_PromptRenderDryRun renders, for every testdata/ fixture config,
// the prompt of every agent dispatch the process flow can reach, with no LLM
// call and no subprocess. The engine is unrolled from the fixture's own
// channels: / external-systems: exactly as a run does, and every
// config-derived dispatch input (placeholder map, ${system-surface}, scope
// block, language, architecture, inner-loop mode, declared outputs) comes from
// the same driver helpers the dispatcher uses. Ticket-derived inputs
// (acceptance criteria, checklist, failure payloads) are seeded with stand-in
// values: they are not a property of the project config.
//
// A render error or a leftover ${...} placeholder fails the fixture.
//
// The fixer templated from State (fix: ${failure-kind}-fixer) is expanded
// once per failure-kind its fix caller can write, bound into State as the
// dispatcher would see it.
//
// On a config with no external-systems: registry the external-system anchors
// are not unrolled, so the walk reaches their static call-activity with no
// external-system-name. A run never does: validate-external-systems-registered
// runs first and errors on any touched system the registry lacks. Those
// dispatches are skipped (underExternalSystemAnchor).
//
// Two known fixer render bugs are pinned rather than skipped
// (knownFixerRenderBug): each must still reproduce, so fixing one turns this
// test red until its pin is removed.
func TestFixtures_PromptRenderDryRun(t *testing.T) {
	all, err := fixtures.All()
	if err != nil {
		t.Fatal(err)
	}
	set := agents.DefaultAgentSet()
	for _, f := range all {
		t.Run(f.Name, func(t *testing.T) {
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
			if len(sites) == 0 {
				t.Fatal("no agent dispatches found")
			}
			seen := map[string]bool{}
			rendered := map[string]bool{}
			pinHits := map[string]int{}
			for _, site := range sites {
				if len(cfg.ExternalSystems) == 0 && underExternalSystemAnchor(site.Path) {
					continue
				}
				for _, d := range expandSiteAgents(t, site, set.Names()) {
					opts := dryRunDispatchOptions(eng, cfg, set, site, d)
					key := dryRunKey(opts)
					if seen[key] {
						continue
					}
					seen[key] = true
					prompt, err := clauderun.RenderPrompt(opts)
					if err != nil {
						if pin := knownFixerRenderBug(opts, err); pin != "" {
							pinHits[pin]++
							continue
						}
						t.Errorf("agent %s: render: %v\n  call path: %s", d.agent, err, strings.Join(site.Path, " > "))
						continue
					}
					if left := expand.FindUnfilled(prompt); len(left) > 0 {
						t.Errorf("agent %s: unfilled placeholders %v\n  call path: %s", d.agent, left, strings.Join(site.Path, " > "))
						continue
					}
					rendered[d.agent] = true
				}
			}
			for _, pin := range []string{pinScopeDiffAugmentation, pinScopelessFixerOrigin} {
				if pinHits[pin] == 0 {
					t.Errorf("known fixer render bug %q no longer reproduces: remove its pin from knownFixerRenderBug", pin)
				}
			}
			t.Logf("%d distinct dispatches, %d agents rendered", len(seen), len(rendered))
		})
	}
}

// siteAgent is one concrete agent for a dispatch site plus the State values
// bound to resolve a templated agent name.
type siteAgent struct {
	agent string
	state map[string]string
}

var dryRunPlaceholderRE = regexp.MustCompile(`\$\{([a-z0-9-]+)\}`)

// failureKindsByFixCaller is the closed set of failure-kind values each
// process can write before calling `fix` (the fix: ${failure-kind}-fixer
// template): runCommand writes command-failed in execute-command;
// validateOutputsAndScopes writes missing-output or scope-diff in
// execute-agent. The value is only known at run time, so the static walk
// takes it from here.
var failureKindsByFixCaller = map[string][]string{
	"execute-command": {"command-failed"},
	"execute-agent":   {"missing-output", "scope-diff"},
}

// expandSiteAgents resolves a site's agent to concrete agent names. A plain
// name is returned as is. The only templated agent is the fixer, expanded
// once per failure-kind its fix caller can write.
func expandSiteAgents(t *testing.T, site process.AgentDispatchSite, names []string) []siteAgent {
	t.Helper()
	if !strings.Contains(site.Agent, "${") {
		return []siteAgent{{agent: site.Agent, state: map[string]string{}}}
	}
	caller := ""
	for i := len(site.Path) - 1; i > 0; i-- {
		if strings.HasPrefix(site.Path[i], "fix@") {
			caller, _, _ = strings.Cut(site.Path[i-1], "@")
			break
		}
	}
	kinds, ok := failureKindsByFixCaller[caller]
	if !ok {
		t.Errorf("templated agent %q: no failure-kind set for fix caller %q\n  call path: %s", site.Agent, caller, strings.Join(site.Path, " > "))
		return nil
	}
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	var out []siteAgent
	for _, kind := range kinds {
		state := map[string]string{"failure-kind": kind}
		agent := expandWithState(site.Agent, state)
		if !known[agent] {
			t.Errorf("templated agent %q with failure-kind %s resolves to %q, which has no prompt", site.Agent, kind, agent)
			continue
		}
		out = append(out, siteAgent{agent: agent, state: state})
	}
	return out
}

// expandWithState resolves a param value's State pass-throughs: bound values
// first, a stand-in naming the key otherwise (the static walk has no State).
func expandWithState(v string, state map[string]string) string {
	return dryRunPlaceholderRE.ReplaceAllStringFunc(v, func(m string) string {
		k := m[2 : len(m)-1]
		if s, ok := state[k]; ok {
			return s
		}
		return "<" + k + ">"
	})
}

// dryRunDispatchOptions builds the clauderun.Options a live dispatch of d at
// site would get, minus the subprocess and logging fields.
func dryRunDispatchOptions(eng *statemachine.Engine, cfg *projectconfig.Config, set *agents.AgentSet, site process.AgentDispatchSite, d siteAgent) clauderun.Options {
	ctx := statemachine.NewContext()
	for k, v := range d.state {
		ctx.Set(k, v)
	}
	for k, v := range site.Params {
		ctx.Params[k] = expandWithState(v, d.state)
	}
	nodeParams := make(map[string]string, len(ctx.Params)+len(site.NodeParams))
	for k, v := range ctx.Params {
		nodeParams[k] = v
	}
	for k, v := range site.NodeParams {
		nodeParams[k] = expandWithState(v, d.state)
	}
	channel := nodeParams["channel"]
	scopeKey := dispatchScopeKey(ctx, d.agent)
	read, write, rationale := lookupDispatchScope(eng, ctx, scopeKey)
	_, expected, _ := wireOutputChannel(eng, ctx, scopeKey, "")
	attemptMax := innermostMaxVisits(eng, site.Path)
	attemptNumber := 0
	if attemptMax > 0 {
		attemptNumber = 1
	}
	return clauderun.Options{
		Agent:               d.agent,
		AgentSet:            set,
		NodeDescription:     "dry-run",
		IssueNum:            1,
		IssueTitle:          "Dry-run ticket",
		TicketID:            "T-1",
		Architecture:        cfg.System.Architecture,
		Subtype:             "feature",
		Language:            primaryLanguage(cfg),
		ScopeRead:           read,
		ScopeWrite:          write,
		ScopeRationale:      rationale,
		SystemSurfacePaths:  dispatchSystemSurfacePaths(cfg, channel),
		Checklist:           "- [ ] stand-in checklist item",
		AcceptanceCriteria:  "Scenario: stand-in\n  Given x\n  When y\n  Then z",
		ScenarioCriteria:    "UC-001.1",
		ReviewFindings:      "stand-in review finding",
		RefinementFeedback:  "stand-in refinement feedback",
		Feedback:            "stand-in operator feedback",
		ParsedConcepts:      "stand-in concept",
		VerifyFailureOutput: "stand-in verify output",
		ChangedFiles:        "stand-in/changed-file",
		CommandLine:         "stand-in command",
		CommandExitCode:     1,
		CommandStderrTail:   "stand-in stderr",
		FailingTaskName:     scopeKey,
		MissingOutputs:      "stand-in-key: string",
		ViolatingPaths:      "stand-in/violating-path",
		NodeParams:          nodeParams,
		Placeholders:        buildDispatchPlaceholders(cfg, channel),
		InnerLoopMode:       dispatchInnerLoopMode(cfg, channel),
		ExpectedOutputs:     expected,
		AttemptNumber:       attemptNumber,
		AttemptMax:          attemptMax,
		Headless:            nodeParams["category"] != "human",
	}
}

// innermostMaxVisits returns the max-visits cap of the innermost node on the
// call path that declares one: the engine stamps that node's visit context
// onto State for everything dispatched beneath it. 0 when none does.
func innermostMaxVisits(eng *statemachine.Engine, path []string) int {
	for i := len(path) - 1; i >= 0; i-- {
		proc, node, ok := strings.Cut(path[i], "@")
		if !ok {
			continue
		}
		if p := eng.Processes[proc]; p != nil {
			if n, ok := p.Nodes[node]; ok && n.Raw.MaxVisits > 0 {
				return n.Raw.MaxVisits
			}
		}
	}
	return 0
}

// dryRunKey identifies a render by everything that can change its output, so
// call paths that differ only in unrelated params render once.
func dryRunKey(o clauderun.Options) string {
	params := make([]string, 0, len(o.NodeParams))
	for k, v := range o.NodeParams {
		params = append(params, k+"="+v)
	}
	sort.Strings(params)
	return fmt.Sprintf("%s|%v|%v|%v|%d|%s|%v", o.Agent, o.ScopeRead, o.ScopeWrite, o.SystemSurfacePaths, o.AttemptMax, o.InnerLoopMode, params)
}

// underExternalSystemAnchor reports whether path runs through one of the
// external-system unroll anchors (statemachine.UnrollExternalSystems) left
// static because the config declares no external-systems: registry.
func underExternalSystemAnchor(path []string) bool {
	for _, p := range path {
		if p == "implement-external-drivers-if-needed@IMPLEMENT_AND_VERIFY_EXTERNAL_DRIVER_ADAPTERS" ||
			p == "redesign-external-system-structure@REDESIGN_EXTERNAL_SYSTEM" {
			return true
		}
	}
	return false
}

// Known fixer render bugs, pinned until fixed (both fail every dispatch they
// match, on every config, so a live run halts with a render error instead of
// running the fixer):
//
//   - pinScopeDiffAugmentation: fixScopeAugmentation adds the literal path
//     internal/atdd/process/process-flow.yaml to the scope-diff-fixer's scope
//     keys; renderScopeBlock resolves keys through the placeholder map only,
//     so the key never resolves. (In a consumer project that path does not
//     exist either: the flow is embedded.)
//   - pinScopelessFixerOrigin: a fixer dispatched for an originating task that
//     declares no scope (a scope: none writer, or a command MID outside any
//     scoped writer) gets no ${scope-block}, but every fixer prompt
//     references it.
const (
	pinScopeDiffAugmentation = "scope-diff-fixer scope augmentation key does not resolve"
	pinScopelessFixerOrigin  = "fixer for a scope-less originating task has no ${scope-block}"
)

func knownFixerRenderBug(o clauderun.Options, err error) string {
	msg := err.Error()
	switch {
	case o.Agent == "scope-diff-fixer" && strings.Contains(msg, "resolve to no path: internal/atdd/process/process-flow.yaml"):
		return pinScopeDiffAugmentation
	case strings.HasSuffix(o.Agent, "-fixer") && len(o.ScopeRead) == 0 && len(o.ScopeWrite) == 0 &&
		strings.Contains(msg, "unresolved placeholder ${scope-block}"):
		return pinScopelessFixerOrigin
	}
	return ""
}
