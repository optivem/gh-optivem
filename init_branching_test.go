package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The flag wins, then the settings file next to the loaded gh-optivem.yaml,
// then trunk-based.
func TestResolveBranchingStrategy(t *testing.T) {
	dir := t.TempDir()
	if _, err := pluginsettings.EnsureBranchingStrategy(dir, pluginsettings.FeatureBranching); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ flag, source, want string }{
		{"", "", pluginsettings.TrunkBased},
		{"", filepath.Join(t.TempDir(), projectconfig.Path), pluginsettings.TrunkBased},
		{"", filepath.Join(dir, projectconfig.Path), pluginsettings.FeatureBranching},
		{pluginsettings.ScaledTrunkBased, filepath.Join(dir, projectconfig.Path), pluginsettings.ScaledTrunkBased},
	} {
		f := &config.RawFlags{BranchingStrategy: tc.flag}
		if err := resolveBranchingStrategy(f, tc.source); err != nil || f.BranchingStrategy != tc.want {
			t.Errorf("%+v: got %q, %v", tc, f.BranchingStrategy, err)
		}
	}
}

func TestBranchingStrategyFlag_UnknownNamesTheAcceptedOnes(t *testing.T) {
	f := monolithMonorepoFlags()
	f.BranchingStrategy = "gitflow"
	path := filepath.Join(t.TempDir(), projectconfig.Path)
	_, _, initErr := loadProjectConfigForInit(path, f)
	_, configInitErr := configinit.Run(f, path, false)
	for _, err := range []error{initErr, configInitErr} {
		if err == nil || !strings.Contains(err.Error(), "--branching-strategy must be one of trunk-based, scaled-trunk-based, feature-branching") {
			t.Errorf("err = %v", err)
		}
	}
}

func TestConfigInit_BranchingStrategyFlagWritesSettings(t *testing.T) {
	stubExistenceChecks(t)
	f := monolithMonorepoFlags()
	f.BranchingStrategy = pluginsettings.FeatureBranching
	dir := t.TempDir()
	if _, err := configinit.Run(f, filepath.Join(dir, projectconfig.Path), false); err != nil {
		t.Fatal(err)
	}
	if got, err := pluginsettings.DeclaredBranchingStrategy(dir); err != nil || got != pluginsettings.FeatureBranching {
		t.Errorf("got %q, %v", got, err)
	}
}

// The strategy is written before the push; the ruleset comes right after it,
// and a failure there stops init.
func TestBuildSteps_BranchingStrategyAndRuleset(t *testing.T) {
	note := ""
	for _, existing := range []map[string]bool{nil, {"acme/shop": true}} {
		all := buildSteps(&config.Config{VerifyLevel: "none", PreExistingRepos: existing}, nil, nil, nil, &note)
		index := func(name string) int {
			return slices.IndexFunc(all, func(s stepDef) bool { return s.name == name })
		}
		write, push, ruleset := index("Write branching strategy"), index("Commit and push"), index("Add trunk-only ruleset")
		if write < 0 || write > push || ruleset != push+1 || !all[ruleset].failHard {
			t.Errorf("existing=%v: write %d, push %d, ruleset %d", existing, write, push, ruleset)
		}
	}
}
