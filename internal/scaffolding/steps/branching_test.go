package steps

import (
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
)

func branchingCfg(t *testing.T, strategy string) *config.Config {
	t.Helper()
	return &config.Config{
		FullRepo: "acme/shop", RepoDir: t.TempDir(), RepoStrategy: "multirepo", Arch: "monolith",
		SystemFullRepo: "acme/shop-system", SystemRepoDir: t.TempDir(),
		BranchingStrategy: strategy,
	}
}

// stubWrites records the gh commands that write, and fails them with err.
func stubWrites(t *testing.T, err error) *[]string {
	t.Helper()
	var calls []string
	t.Cleanup(shell.SetRunFnForTest(func(cmd string, _ bool, _ string) (string, error) {
		calls = append(calls, cmd)
		if err != nil {
			return err.Error(), err
		}
		return "{}", nil
	}))
	return &calls
}

// fatal runs fn and returns the message of the step failure it stops with.
func fatal(t *testing.T, fn func()) (msg string) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			msg = r.(error).Error()
		}
	}()
	fn()
	return ""
}

func TestWriteBranchingStrategy_EveryRepoAndKeepsAValue(t *testing.T) {
	cfg := branchingCfg(t, pluginsettings.TrunkBased)
	if _, err := pluginsettings.EnsureBranchingStrategy(cfg.SystemRepoDir, pluginsettings.FeatureBranching); err != nil {
		t.Fatal(err)
	}
	WriteBranchingStrategy(cfg)
	for dir, want := range map[string]string{cfg.RepoDir: pluginsettings.TrunkBased, cfg.SystemRepoDir: pluginsettings.FeatureBranching} {
		if got, err := pluginsettings.DeclaredBranchingStrategy(dir); err != nil || got != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
}

func TestAddTrunkOnlyRuleset(t *testing.T) {
	const present = trunkOnlyRuleset + "\tactive\n"
	for _, tc := range []struct {
		name, strategy, visibility, rulesets string
		wantWrites                           int
	}{
		{"trunk-based", pluginsettings.TrunkBased, "public\n", "other\tactive\n", 2},
		{"second run", pluginsettings.TrunkBased, "public\n", present, 0},
		{"switched off by hand", pluginsettings.TrunkBased, "public\n", trunkOnlyRuleset + "\tdisabled\n", 0},
		{"private", pluginsettings.TrunkBased, "private\n", "", 0},
		{"scaled-trunk-based", pluginsettings.ScaledTrunkBased, "public\n", "", 0},
		{"feature-branching", pluginsettings.FeatureBranching, "public\n", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installRemoteStub(t, map[string]string{".visibility": tc.visibility, "/rulesets": tc.rulesets}, nil)
			writes := stubWrites(t, nil)
			AddTrunkOnlyRuleset(branchingCfg(t, tc.strategy))
			if len(*writes) != tc.wantWrites {
				t.Fatalf("writes = %v, want %d", *writes, tc.wantWrites)
			}
			for i, repo := range []string{"acme/shop", "acme/shop-system"}[:tc.wantWrites] {
				for _, part := range []string{"repos/" + repo + "/rulesets -X POST", trunkOnlyRuleset, "target=branch", "enforcement=active",
					"[include][]=~ALL", "[exclude][]=~DEFAULT_BRANCH", "rules[][type]=creation"} {
					if !strings.Contains((*writes)[i], part) {
						t.Errorf("%s: %q lacks %q", repo, (*writes)[i], part)
					}
				}
			}
		})
	}
}

func TestAddTrunkOnlyRuleset_FailuresStop(t *testing.T) {
	denied := errors.New("HTTP 403: Resource not accessible")
	for _, tc := range []struct {
		name  string
		resp  map[string]string
		errs  map[string]error
		write error
		want  string
	}{
		{"create fails", map[string]string{".visibility": "public\n", "/rulesets": ""}, nil, denied, "cannot create the trunk-only ruleset on acme/shop"},
		{"visibility unreadable", nil, map[string]error{".visibility": denied}, nil, "cannot read whether acme/shop is public"},
		{"visibility unknown", map[string]string{".visibility": ""}, nil, nil, "unknown visibility"},
		{"rulesets unreadable", map[string]string{".visibility": "public\n"}, map[string]error{"/rulesets": denied}, nil, "rulesets of repository"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installRemoteStub(t, tc.resp, tc.errs)
			stubWrites(t, tc.write)
			if got := fatal(t, func() { AddTrunkOnlyRuleset(branchingCfg(t, pluginsettings.TrunkBased)) }); !strings.Contains(got, tc.want) {
				t.Errorf("failure %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProbeRemote_Ruleset(t *testing.T) {
	for _, tc := range []struct {
		name, visibility, rulesets string
		want                       RemoteClass
	}{
		{"absent", "public\n", "", RemoteCreate},
		{"present", "public\n", trunkOnlyRuleset + "\tactive\n", RemoteReuse},
		{"private", "private\n", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installRemoteStub(t, map[string]string{".visibility": tc.visibility, "/rulesets": tc.rulesets}, nil)
			cfg := branchingCfg(t, pluginsettings.TrunkBased)
			cfg.PreExistingRepos = map[string]bool{"acme/shop": true}
			got, err := probeRulesets(cfg)
			if err != nil {
				t.Fatal(err)
			}
			// The system repo does not exist yet: always a create.
			var classes []RemoteClass
			for _, e := range got {
				classes = append(classes, e.Class)
			}
			want := []RemoteClass{tc.want, RemoteCreate}
			if tc.want == "" {
				want = want[1:]
			}
			if len(classes) != len(want) || classes[0] != want[0] {
				t.Errorf("classes = %v, want %v", classes, want)
			}
		})
	}
}
