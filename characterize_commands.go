// characterize_commands.go wires the top-level `gh optivem characterize`
// command: the one-off legacy baseline (plan 20261110-1130). It walks the
// `characterize` process of the ATDD flow with no ticket, writing tests that
// pin the system's current behaviour, use case by use case, without changing
// the system code.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// newCharacterizeCmd implements `gh optivem characterize`. It shares the
// driver flags of `implement` and enters driver.CharacterizeProcessName,
// whose preset State sets `characterize: true` and the ticket-less commit
// message fields.
func newCharacterizeCmd() *cobra.Command {
	var f driverRunFlags
	var answer driver.CheckpointAnswer
	cmd := &cobra.Command{
		Use:   "characterize",
		Short: "Write characterization tests for an existing (legacy) system, use case by use case",
		Long: `Write a baseline of acceptance tests that pin how an existing system behaves
today, without changing the system code. No ticket is needed.

It starts from the use cases you approved. For each use case, by priority,
approve its final narrative first:

  gh optivem kickoff --existing-system   # the use cases, with their priorities
  gh optivem use-case UC-NNN             # one use case, up to its final narrative

The run reads the use case diagram, the narratives and the acceptance tests
tagged with their UC-NNN.M criteria, and prints what is covered. Then it takes
one use case: the approved one with the highest priority that has no tests yet.
A use case it depends on goes first, and one without a usable priority goes
after the others. It never writes the diagram or a narrative.

A use case without an approved final narrative is refused, with the command to
run first, and so is one that depends on it. The run goes on with the next
approved use case. With only refused ones left it fails, before it starts the
system. When every use case has tests, the run says so and exits 0.

A use case is also refused when its review branch, from a run that did not
finish, has tests from an earlier version of the narrative. The message names
the branch: close its pull request, delete it here and on origin, and run the
command again.

For its use case the run writes the acceptance tests (external systems,
acceptance tests, DSL, drivers) until they pass against the running system, and
deletes the acceptance criteria from the narrative: the tagged tests are the
specification ('gh optivem spec generate' renders them readable). It opens one
pull request with both and stops there. The merge is the approval, there is no
terminal prompt. Merge it and run the command again for the next use case.

  - Behaviour that the narrative lists as suspicious is still pinned by the
    tests. Each one gets a ticket labelled human ("keep it, or file a Bug?"),
    linked from the PR.
  - The use case has a ticket, an issue titled "Characterize <UC>" (labelled
    characterize; opened by the first run on it, reused while open), linked
    from the PR. Its status follows the run: Tests In Progress while an agent
    works, Tests In Review while the PR waits, Done (and closed) once it is
    merged.
  - Close the PR unmerged to hand the use case to a person (its ticket is
    labelled human). To have its work done again, close the PR, delete its
    branch and run again.

Every step commits, with messages like
"#characterize Characterize legacy system - ACCEPTANCE TESTS (UC-001)".

One retry per gate: a fix loop (tests that will not pass, agent output or a
command that fails) retries once. When the retry fails too, the use case's
ticket is labelled human with a comment (the gate, the failure, what a
person must decide), the unfinished work is parked on a branch, and the run
ends with exit 0; the next run skips that use case until the label is
removed.

Safety gate: after every commit the run checks that no system code changed
since the run started and that no test assertion was removed; either one
halts the run. Stubs and simulators of external systems may change; the
run restarts only those (system start --restart --external-only).

Resume: run the same command again on the same branch. Merged PRs are
brought in and their steps skipped, an open PR keeps the run waiting, and a
run stopped mid-way picks up its review branch and the layers already
committed on it (their commit trailers).

Answering a checkpoint without the terminal prompt: --approve approves the
checkpoint the run is waiting at; --feedback "<text>" rejects it and redoes
the step with that feedback (only at a checkpoint that asks what should
change). Both answer the first checkpoint the run reaches; each is used
once, and the next checkpoint prompts again, or ends a headless run with
needs-approval. With both, the feedback is used first and --approve answers
the checkpoint after the redo. --feedback fails the run at a checkpoint that
does not ask for changes, and when the run finishes without using it.

Headless result (--headless, for a caller with no human at the terminal, such
as the optivem plugin): the run ends with one JSON object on the LAST line of
stdout, and the exit code tells the outcome:

  exit 0  "result":"done"            the run's use case is characterized, or every
                                     use case already has tests (or waits for a
                                     person)
  exit 0  "result":"handed-to-human" a gate failed its one retry: "ticket" was
                                     labelled human, "gate" names the gate,
                                     "branch" holds the unfinished work
  exit 1  "result":"failed"          "failed_step" (when a step can be named) and
                                     "error"; also setup failures (preflight, config),
                                     and no use case left that is approved
  exit 2  "result":"needs-approval"  an approval gate needs a human: "gate" (and its
                                     "question") name it; re-run to resume

It is the same contract as 'gh optivem implement --headless' (there is no
"issue"); see docs/cli-reference.md, "Headless result".

Monolith and multitier projects only.`,
		Example: `  gh optivem characterize
  gh optivem characterize --log-file characterize.log
  gh optivem characterize --workspace /abs/path/to/workspace
  gh optivem -c ./myrepo-multitier.yaml characterize
  gh optivem characterize --headless          # run each agent as claude -p
  gh optivem characterize --headless --approve   # approve the checkpoint the run is waiting at`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem characterize", "it writes acceptance tests against a running system, and a component project has no system")
			exitOnError(f.validate())
			answer.Feedback = strings.TrimSpace(answer.Feedback)
			configPath, _ := projectconfig.ResolvePath(projectConfigPath)
			cwd, _ := os.Getwd()
			if err := requireSystemTestProject(configPath, f.workspace, cwd); err != nil {
				if f.headless {
					_ = driver.NewFailedReport(0, "preflight", err).Write(cmd.OutOrStdout())
				}
				exitOnError(err)
			}
			runDriverCommand(cmd, &f, driver.Options{ProcessName: driver.CharacterizeProcessName, Checkpoint: &answer}, nil)
		},
	}
	f.register(cmd)
	cmd.Flags().StringVar(&answer.Feedback, "feedback", "", "Feedback for the checkpoint the run is waiting at, in plain language: the step is redone with it")
	cmd.Flags().BoolVar(&answer.Approve, "approve", false, "Approve the checkpoint the run is waiting at without prompting")
	return cmd
}

// requireSystemTestProject stops characterize before anything runs when the
// repository has no system test project: characterize writes into one and
// never creates it, so it names the command that does
// (optivem/gh-optivem#304). The project is present when gh-optivem.yaml
// exists and declares system-test (a path or a repo), and, for a system test
// project with a path, that path exists on disk under the system-test repo's
// local clone, resolved as the preflight resolves it (repolocator, from
// --workspace and the working directory; the directory of gh-optivem.yaml
// when system-test.repo is empty). A config file that does not load, or a
// repo that does not resolve to a clone, is left to the preflight, which
// reports it as before.
func requireSystemTestProject(configPath, workspace, cwd string) error {
	missing := func(why string) error {
		return fmt.Errorf("characterize: no system test project (%s); run `gh optivem init` to create it, then run `gh optivem characterize` again", why)
	}
	if _, err := os.Stat(configPath); errors.Is(err, fs.ErrNotExist) {
		return missing(fmt.Sprintf("no %s", configPath))
	}
	cfg, err := projectconfig.LoadFromPath(configPath)
	if err != nil {
		return nil
	}
	st := cfg.SystemTest
	if st.Path == "" && st.Repo == "" {
		return missing(fmt.Sprintf("%s declares no system-test", configPath))
	}
	if st.Path == "" {
		return nil
	}
	root := filepath.Dir(configPath)
	if st.Repo != "" {
		res, err := repolocator.Resolve(cfg, workspace, cwd)
		if err != nil || res.Local[st.Repo] == "" {
			return nil
		}
		root = res.Local[st.Repo]
	}
	dir := st.Path
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return missing(fmt.Sprintf("system-test.path %s does not exist", dir))
	}
	return nil
}
