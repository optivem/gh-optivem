// push_commands.go wires the `gh optivem push <verb>` subtree: checks a CI
// workflow runs on each push to trunk.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/spf13/cobra"
)

// newPushCmd builds the `gh optivem push` parent. The parent has no Run, so
// invoking it without a subcommand prints help.
func newPushCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "push",
		Short: "Checks of a push to trunk",
	}
	cmd.AddCommand(newPushCheckSideCmd())
	return cmd
}

// newPushCheckSideCmd builds `gh optivem push check-side`
// (optivem/gh-optivem#292, #397), the check the scaffolded push-side workflow
// runs on every push to trunk: a story's test-side push changes only the test
// side and the use cases folder; its code-side push changes no test-side file
// except by deleting its story's disable annotation lines. The rules are
// atdd.CheckPushSide; the test-side paths come from the repo's gh-optivem.yaml.
func newPushCheckSideCmd() *cobra.Command {
	var before, after, dir string
	cmd := &cobra.Command{
		Use:   "check-side",
		Short: "Fail a story's push that leaves its side (tests or code)",
		Long: `Reads the push's commits (--before..--after, GitHub's github.event.before / github.event.after) in the git repo at --dir and the test-side paths from the project config (system-test.path, system-test.paths:, the external systems' stub and simulator folders): the file --config / $GH_OPTIVEM_CONFIG names, else the gh-optivem.yaml in --dir. A repo with several configs (one per variant) runs the check once per config.

The push's story is the #N its commit messages name whose disable annotation is in the test side's history (a story's tests go to trunk disabled). A push changing only the test side and the use cases folder is the story's test side and passes. Any other push is its code side: every test-side file it changes must be the old file with exactly the story's disable annotation lines removed.

A push naming no story passes with nothing to check; a push naming several stories fails, naming them. A --before of all zeros (a new branch) is compared to the empty tree. Needs the full history (actions/checkout with fetch-depth: 0).`,
		Example: `  gh optivem push check-side --before "${{ github.event.before }}" --after "${{ github.event.after }}"
  gh optivem push check-side -c gh-optivem-monolith-java.yaml --before "$BEFORE_SHA" --after "$AFTER_SHA"`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			configPath, explicit := projectconfig.ResolvePath(projectConfigPath)
			if !explicit {
				configPath = ""
			}
			exitOnError(runPushCheckSide(os.Stdout, dir, configPath, before, after))
		},
	}
	cmd.Flags().StringVar(&before, "before", "", "The commit trunk was at before the push (all zeros for a new branch)")
	cmd.Flags().StringVar(&after, "after", "", "The commit the push moved trunk to")
	cmd.Flags().StringVar(&dir, "dir", ".", "The repo folder (a git clone); its gh-optivem.yaml is the config when --config / $GH_OPTIVEM_CONFIG names none")
	_ = cmd.MarkFlagRequired("before")
	_ = cmd.MarkFlagRequired("after")
	return cmd
}

// runPushCheckSide checks the push before..after in the repo at dir,
// printing the verdict to out; a violation is an error naming every offending
// file. configPath is the explicit config file (--config / $GH_OPTIVEM_CONFIG,
// a missing one an error); empty, the config is dir's gh-optivem.yaml.
func runPushCheckSide(out io.Writer, dir, configPath, before, after string) error {
	var cfg *projectconfig.Config
	var err error
	if configPath != "" {
		cfg, err = projectconfig.LoadFromPath(configPath)
	} else {
		cfg, err = projectconfig.Load(dir)
	}
	if err != nil {
		return fmt.Errorf("push check-side: %w", err)
	}
	if cfg == nil {
		return fmt.Errorf("push check-side: no %s in %s (a repo with per-variant configs names one with --config / $GH_OPTIVEM_CONFIG)", projectconfig.Path, dir)
	}
	git := func(args ...string) ([]byte, error) {
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		var stderr strings.Builder
		c.Stderr = &stderr
		b, err := c.Output()
		if err != nil {
			return []byte(stderr.String()), err
		}
		return b, nil
	}
	res, err := atdd.CheckPushSide(cfg, git, before, after)
	if err != nil {
		return fmt.Errorf("push check-side: %w", err)
	}
	switch res.Story {
	case "":
		fmt.Fprintf(out, "Push side check: the push's commits name no story; nothing to check (%d changed file(s)).\n", res.Changed)
	default:
		fmt.Fprintf(out, "Push side check: story %s's %s-side push, %d changed file(s), stays on its side.\n", res.Story, res.Side, res.Changed)
	}
	return nil
}
