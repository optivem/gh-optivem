// doctor_commands.go wires the `gh optivem doctor` command. It verifies
// local state invariants the rest of the binary depends on:
//
//   - global git config keys docs/tbd.md requires for trunk-based development
//     (the original scope; --fix sets them).
//   - orphan claude.exe subprocesses left behind by crashed `gh optivem
//     implement` runs, surfaced via --orphans and recovered from the
//     per-dispatch PID markers internal/userstate owns. See
//     doctor_orphans.go for the recovery logic.
//   - the repo contract (docs/repo-contract.md): the config files, use cases
//     and board the ATDD and runner commands read, each missing item
//     reported as "missing X, add it like this: Y". See doctor_contract.go.
//
// It also reports the active project's kind: — the top-level discriminator
// that decides which verbs apply — because "why did `gh optivem system start`
// refuse?" is exactly the question doctor exists to answer, and the answer is
// usually "this project is kind: component". Every check doctor runs is
// kind-agnostic (git config is a machine-level invariant; orphan claude
// subprocesses are a runtime artifact), so there is no system-tier check to
// skip for a component project — the kind line is informational.
//
// Broader repo-health checks belong in their own command; this one stays
// focused on "the things gh-optivem itself needs in order to work."
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
)

type doctorOptions struct {
	Fix     bool
	Orphans bool
}

// requiredGitConfig is the canonical list of global git config keys
// docs/tbd.md mandates. Order is the order they're reported in.
var requiredGitConfig = []struct {
	Key  string
	Want string
}{
	{"pull.rebase", "true"},
	{"rebase.autoStash", "true"},
	{"rerere.enabled", "true"},
}

func newDoctorCmd() *cobra.Command {
	opts := doctorOptions{}
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Verify local state invariants (git config, repo contract; --orphans for crashed-run cleanup)",
		Long: `Verify local state invariants gh-optivem itself depends on:

  - the three global git config keys docs/tbd.md requires for trunk-
    based development (pull.rebase, rebase.autoStash, rerere.enabled).
  - the repo contract (docs/repo-contract.md), when a gh-optivem.yaml is
    in scope: gh-optivem.yaml (schema-version, project.provider), the
    systems.yaml and compose file system.config names, the tests.yaml
    system-test.config names, the spec: section and the use cases (optional),
    and the board (project.url, its Status options, the subtype:*
    labels). Each missing item is reported as "missing X, add it like
    this: Y". Doctor exits 1 when a required item is missing (✗) or an
    item could not be checked (e.g. gh unreachable); a missing optional
    item is a warning and leaves the exit code at 0.
  - the old .github/workflows/pr-side.yml of a repo scaffolded before
    1.8.0: it calls the removed 'gh optivem pr check-side', so doctor
    exits 1 and points at 'gh optivem migrate push-side'.
  - ANTHROPIC_API_KEY: when it is set, warns that 'implement' steps will
    bill the Anthropic API instead of your Claude subscription.
  - orphan claude subprocesses left behind by crashed 'implement' runs
    (Ctrl+C in the parent terminal, terminal closed, kernel kill, panic).
    Run with --orphans to scan, classify, and interactively kill them.

Without flags, runs the read-only git-config and repo-contract checks.
--fix only sets git config keys; it never changes the repo. With --fix, sets any
missing or wrong git config keys at the global level. With --orphans,
runs the orphan-recovery sweep INSTEAD of the git-config check: lists
orphan claude subprocesses tracked by per-dispatch PID markers under the
user-level state dir, classifies each as stale (child already dead —
silently cleaned), live (parent still running — left alone), or orphan
(child alive, parent dead — prompts y/n to kill). To run both sweeps,
invoke the command twice.`,
		Example: `  gh optivem doctor
  gh optivem doctor --fix
  gh optivem doctor --orphans`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if opts.Orphans {
				exitOnError(runDoctorOrphans(cmd.InOrStdin(), cmd.OutOrStdout()))
				return
			}
			exitOnError(runDoctor(opts))
		},
	}
	cmd.Flags().BoolVar(&opts.Fix, "fix", false, "Set missing or wrong keys to the required values (global git config)")
	cmd.Flags().BoolVar(&opts.Orphans, "orphans", false, "Scan the user-level state dir for orphan claude subprocesses from crashed 'implement' runs and prompt to kill them")
	return cmd
}

func runDoctor(opts doctorOptions) error {
	fmt.Println(separator)
	fmt.Println("  Doctor — git config for trunk-based development")
	fmt.Println(separator)
	fmt.Println()
	printProjectKind()

	failed := 0
	for _, kv := range requiredGitConfig {
		actual := readGlobalGitConfig(kv.Key)
		if actual == kv.Want {
			fmt.Printf("  ✓ %s = %s\n", kv.Key, kv.Want)
			continue
		}
		if opts.Fix {
			if err := setGlobalGitConfig(kv.Key, kv.Want); err != nil {
				fmt.Printf("  ✗ %s: failed to set: %v\n", kv.Key, err)
				failed++
				continue
			}
			fmt.Printf("  ✓ %s = %s (fixed)\n", kv.Key, kv.Want)
			continue
		}
		if actual == "" {
			fmt.Printf("  ✗ %s is unset (want %s)\n", kv.Key, kv.Want)
		} else {
			fmt.Printf("  ✗ %s = %s (want %s)\n", kv.Key, actual, kv.Want)
		}
		failed++
	}

	contractMissing := runRepoContract(doctorContractRemote)
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	line, bad := sideWorkflowFinding(cwd)
	if line != "" {
		fmt.Println(line)
	}
	if bad {
		contractMissing++
	}
	warnAPIKeyBilling(os.Stdout, os.Getenv)

	fmt.Println()
	fmt.Println(separator)
	if failed > 0 {
		if !opts.Fix {
			fmt.Printf("  %d setting(s) wrong. Re-run with --fix to set them.\n", failed)
		} else {
			fmt.Printf("  %d setting(s) could not be fixed.\n", failed)
		}
		fmt.Println(separator)
		return fmt.Errorf("doctor: %d required git config setting(s) wrong", failed)
	}
	if contractMissing > 0 {
		fmt.Printf("  %d repo-contract item(s) missing or not checked; see docs/repo-contract.md.\n", contractMissing)
		fmt.Println(separator)
		return fmt.Errorf("doctor: %d required repo-contract item(s) missing or not checked", contractMissing)
	}
	fmt.Println("  All required git config keys are set.")
	fmt.Println(separator)
	return nil
}

// sideWorkflowFinding reports a repo still on the old pr-side.yml
// (optivem/gh-optivem#402): it calls the removed `gh optivem pr check-side`,
// so doctor fails and points at `gh optivem migrate push-side`. A repo
// without it prints nothing; a read error is a failure, never "absent".
func sideWorkflowFinding(repoDir string) (line string, bad bool) {
	has, err := templates.HasLegacyPRSideWorkflow(repoDir)
	if err != nil {
		return fmt.Sprintf("  ✗ could not check .github/workflows/%s: %v", templates.LegacyPRSideWorkflowFile, err), true
	}
	if !has {
		return "", false
	}
	return fmt.Sprintf("  ✗ .github/workflows/%s calls the removed `gh optivem pr check-side`, so its checks go red; swap it for %s like this: `gh optivem migrate push-side`", templates.LegacyPRSideWorkflowFile, templates.PushSideWorkflowFile), true
}

// doctorContractRemote is the GitHub reader the repo-contract check uses.
// Tests swap it for a fake.
var doctorContractRemote = defaultContractRemote

// readGlobalGitConfig returns the trimmed value of a global git config key,
// or "" when unset. An error from `git config --get` (typically exit 1 for
// "key not present") is treated as unset — the doctor either reports "unset"
// or, with --fix, sets the canonical value.
func readGlobalGitConfig(key string) string {
	out, err := exec.Command("git", "config", "--global", "--get", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func setGlobalGitConfig(key, val string) error {
	cmd := exec.Command("git", "config", "--global", key, val)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// printProjectKind reports the active project's kind, or says nothing when
// there is no readable gh-optivem.yaml in scope. Doctor is usable outside a
// consumer repo (its git-config check is machine-level), so an unreadable
// config is not an error here — it just means there is no kind to report.
//
// The line names the consequence, not just the value: an operator who ran
// doctor because a system verb refused needs to connect "kind: component" to
// "that verb needs a system".
func printProjectKind() {
	path, _ := projectconfig.ResolvePath(projectConfigPath)
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil || cfg == nil {
		return
	}
	fmt.Printf("  Project kind: %s (%s)\n", cfg.KindOrDefault(), kindConsequence(cfg))
	fmt.Println()
}

// kindConsequence is the one-clause explanation appended to the kind line.
func kindConsequence(cfg *projectconfig.Config) string {
	if cfg.IsComponent() {
		return "one component, no system under test — the system and system-test verbs, `init`, and `implement` do not apply"
	}
	return "a whole system under test — every verb applies"
}
