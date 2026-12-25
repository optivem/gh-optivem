package steps

import (
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
)

// trunkOnlyRuleset is the ruleset's name on GitHub. The Optivem Claude plugin
// looks for the same name, so a repo never gets a second one.
const trunkOnlyRuleset = "optivem: trunk only (no branches besides the default)"

// WriteBranchingStrategy writes the chosen strategy to .claude/optivem.json in
// every scaffolded repo. A value a repo already has is kept.
func WriteBranchingStrategy(cfg *config.Config) {
	log.Info("Writing the branching strategy...")
	for _, t := range repoTargets(cfg) {
		kept, err := pluginsettings.EnsureBranchingStrategy(t.Dir, cfg.BranchingStrategy)
		if err != nil {
			log.Fatalf("Cannot write the branching strategy of %s: %v", t.FullRepo, err)
		}
		if kept != cfg.BranchingStrategy {
			log.Warnf("%s keeps branchingStrategy %s from its .claude/optivem.json (chosen now: %s)", t.FullRepo, kept, cfg.BranchingStrategy)
			continue
		}
		log.Successf("  %s: %s", t.FullRepo, kept)
	}
}

// AddTrunkOnlyRuleset gives every public repo of a trunk-based project the
// ruleset that refuses the creation of any branch except the default one. One
// that is already there is left as it is.
func AddTrunkOnlyRuleset(cfg *config.Config) {
	for _, t := range repoTargets(cfg) {
		strategy, err := repoBranchingStrategy(cfg, t)
		if err != nil {
			log.Fatalf("Cannot tell the branching strategy of %s: %v", t.FullRepo, err)
		}
		if strategy != pluginsettings.TrunkBased {
			log.Infof("No trunk-only ruleset for %s: its branching strategy is %s", t.FullRepo, strategy)
			continue
		}
		public, err := repoIsPublic(t.FullRepo)
		if err != nil {
			log.Fatalf("Cannot add the trunk-only ruleset to %s: %v", t.FullRepo, err)
		}
		if !public {
			log.Warnf("No trunk-only ruleset for %s: the repository is not public, and GitHub's free plan has rulesets only for public repositories", t.FullRepo)
			continue
		}
		if err := ensureTrunkOnlyRuleset(t.FullRepo); err != nil {
			log.Fatalf("%v", err)
		}
	}
}

func ensureTrunkOnlyRuleset(fullRepo string) error {
	state, err := trunkOnlyRulesetState(fullRepo)
	if err != nil {
		return err
	}
	switch state {
	case "":
	case "active":
		log.Successf("Trunk-only ruleset already on %s", fullRepo)
		return nil
	default:
		log.Warnf("The trunk-only ruleset on %s is there but %s, so GitHub does not refuse other branches; left as it is", fullRepo, state)
		return nil
	}
	_, err = shell.RunWithRetry(fmt.Sprintf(
		"gh api repos/%s/rulesets -X POST -f %q -f target=branch -f enforcement=active"+
			" -f conditions[ref_name][include][]=~ALL -f conditions[ref_name][exclude][]=~DEFAULT_BRANCH -f rules[][type]=creation",
		fullRepo, "name="+trunkOnlyRuleset), true, "")
	if err != nil {
		// A lost answer may hide a created ruleset, which a retry then trips over.
		if state, probeErr := trunkOnlyRulesetState(fullRepo); probeErr != nil || state != "active" {
			return fmt.Errorf("cannot create the trunk-only ruleset on %s: %w\n  likely fix: the gh token needs admin rights on the repository", fullRepo, err)
		}
	}
	log.Successf("Trunk-only ruleset added to %s: only the default branch can be created", fullRepo)
	return nil
}

// repoBranchingStrategy is the strategy t's own settings file names, or the
// chosen one when that file names none.
func repoBranchingStrategy(cfg *config.Config, t repoTarget) (string, error) {
	declared, err := pluginsettings.DeclaredBranchingStrategy(t.Dir)
	if err != nil || declared != "" {
		return declared, err
	}
	return cfg.BranchingStrategy, nil
}

func repoIsPublic(fullRepo string) (bool, error) {
	lines, err := ghLines(fmt.Sprintf("gh api repos/%s --jq .visibility", fullRepo))
	if err != nil {
		return false, fmt.Errorf("cannot read whether %s is public: %w", fullRepo, err)
	}
	switch v := strings.Join(lines, " "); v {
	case "public":
		return true, nil
	case "private", "internal":
		return false, nil
	default:
		return false, fmt.Errorf("GitHub reported an unknown visibility %q for %s", v, fullRepo)
	}
}

// trunkOnlyRulesetState is the enforcement of the repo's trunk-only ruleset
// (active, disabled or evaluate), "" when the repo has none.
func trunkOnlyRulesetState(fullRepo string) (string, error) {
	lines, err := ghLines(fmt.Sprintf("gh api repos/%s/rulesets --paginate --jq '.[] | [.name,.enforcement] | @tsv'", fullRepo))
	if err != nil {
		return "", probeError("rulesets of repository", fullRepo, err)
	}
	for _, ln := range lines {
		name, enforcement, ok := strings.Cut(ln, "\t")
		if !ok || enforcement == "" {
			return "", probeError("rulesets of repository", fullRepo, fmt.Errorf("malformed ruleset row %q", ln))
		}
		if name == trunkOnlyRuleset {
			return enforcement, nil
		}
	}
	return "", nil
}

// probeRulesets classifies the ruleset AddTrunkOnlyRuleset would add, read-only.
func probeRulesets(cfg *config.Config) ([]RemoteEntry, error) {
	var out []RemoteEntry
	for _, t := range repoTargets(cfg) {
		strategy, err := repoBranchingStrategy(cfg, t)
		if err != nil {
			return nil, err
		}
		if strategy != pluginsettings.TrunkBased {
			continue
		}
		state := ""
		// A repo that does not exist yet is created public, with no ruleset.
		if cfg.PreExistingRepos[t.FullRepo] {
			public, err := repoIsPublic(t.FullRepo)
			if err != nil {
				return nil, err
			}
			if !public {
				continue
			}
			if state, err = trunkOnlyRulesetState(t.FullRepo); err != nil {
				return nil, err
			}
		}
		out = append(out, RemoteEntry{Kind: "ruleset", Repo: t.FullRepo, Name: trunkOnlyRuleset, Class: classifyPresence(state != "")})
	}
	return out, nil
}
