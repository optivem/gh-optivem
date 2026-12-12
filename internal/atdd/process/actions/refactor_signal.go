package actions

import (
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// Story refactor step (optivem/gh-optivem#347, decision 12 of #301). A story
// refactors system code only when a static signal fires: the findings the
// repo's own tooling (refactor-signal.command in gh-optivem.yaml) reports on
// the story's changed system files, over the refactor-signal.max-findings
// threshold. Deterministic: no agent, no menu, no prompt. The refactor then
// runs on the code PR branch before the code PR opens, so the person reviews
// one code PR and the acceptance tests check the refactor too.

const (
	// ActionCheckRefactorSignal is the CHECK_REFACTOR_SIGNAL service task.
	ActionCheckRefactorSignal = "check-refactor-signal"
	// CtxKeyRefactorSignal is the bool GATE_REFACTOR_SIGNAL routes on.
	CtxKeyRefactorSignal = "refactor-signal"
	// CtxKeyRefactorSignalFindings holds the findings (one per line) when
	// the signal fired.
	CtxKeyRefactorSignalFindings = "refactor-signal-findings"
	// filesPlaceholder in refactor-signal.command is replaced by the files.
	filesPlaceholder = "{files}"
)

// checkRefactorSignal is the CHECK_REFACTOR_SIGNAL service task. It stamps
// CtxKeyRefactorSignal and prints which signal fired, or that none did. When
// it fires, the findings become the refactorer's checklist (a story has no
// checklist of its own).
func (a actions) checkRefactorSignal(ctx *statemachine.Context) statemachine.Outcome {
	cfg := a.deps.Config
	if cfg == nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: gh-optivem.yaml not loaded (wiring bug)", ActionCheckRefactorSignal)}
	}
	sig := cfg.RefactorSignal
	if strings.TrimSpace(sig.Command) == "" {
		ctx.Set(CtxKeyRefactorSignal, false)
		fmt.Fprintln(a.deps.Out.Phase, "Refactor step skipped: no static signal is configured (refactor-signal.command in gh-optivem.yaml).")
		return statemachine.Outcome{}
	}
	repos, err := systemRepoPaths(cfg)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckRefactorSignal, err)}
	}
	var changed, findings []string
	for _, r := range repos {
		dir, err := a.repoDir(cfg, r.Repo)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckRefactorSignal, err)}
		}
		files, err := a.storyChangedFiles(dir, r.Paths)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckRefactorSignal, err)}
		}
		if len(files) == 0 {
			continue
		}
		label := repoLabel(cfg, r.Repo)
		for _, f := range files {
			changed = append(changed, label+f)
		}
		found, err := a.runRefactorSignal(dir, sig.Command, files)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckRefactorSignal, err)}
		}
		for _, f := range found {
			findings = append(findings, label+f)
		}
	}
	if len(changed) == 0 {
		ctx.Set(CtxKeyRefactorSignal, false)
		fmt.Fprintln(a.deps.Out.Phase, "Refactor step skipped: the story changed no system files, so no static signal fired.")
		return statemachine.Outcome{}
	}
	if len(findings) <= sig.MaxFindings {
		ctx.Set(CtxKeyRefactorSignal, false)
		fmt.Fprintf(a.deps.Out.Phase, "Refactor step skipped: no static signal fired (%d findings on %d changed system files, threshold %d).\n", len(findings), len(changed), sig.MaxFindings)
		return statemachine.Outcome{}
	}
	ctx.Set(CtxKeyRefactorSignal, true)
	ctx.Set(CtxKeyRefactorSignalFindings, strings.Join(findings, "\n"))
	ctx.Set("checklist", refactorSignalChecklist(changed, findings))
	fmt.Fprintf(a.deps.Out.Phase, "Static refactor signal fired: %d findings on %d changed system files (threshold %d); refactoring the system code before the code PR opens.\n", len(findings), len(changed), sig.MaxFindings)
	for _, f := range findings {
		fmt.Fprintf(a.deps.Out.Phase, "  %s\n", f)
	}
	return statemachine.Outcome{}
}

// storyChangedFiles returns the files under paths that exist and differ from
// where the story branch left origin's default branch (deleted files cannot
// be checked).
func (a actions) storyChangedFiles(dir string, paths []string) ([]string, error) {
	out, err := a.gitIn(dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return nil, fmt.Errorf("read origin's default branch: %w", err)
	}
	def := strings.TrimSpace(string(out))
	if def == "" {
		return nil, fmt.Errorf("read origin's default branch: empty")
	}
	out, err = a.gitIn(dir, "merge-base", "HEAD", def)
	if err != nil {
		return nil, fmt.Errorf("find where the story branch left %s: %w", def, err)
	}
	base := strings.TrimSpace(string(out))
	diff, err := a.gitIn(dir, append([]string{"diff", "--name-only", "--no-renames", "--diff-filter=d", base, "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	return splitNonEmptyLines(string(diff)), nil
}

// runRefactorSignal runs the configured command in dir over files and returns
// its findings: the non-empty stdout lines. Exit 0 (clean) and exit 1 (the
// linter convention for "found something") are results; any other exit, or a
// command that did not start, is an error, even when it printed something,
// so a crashed tool's output is never read as findings.
func (a actions) runRefactorSignal(dir, command string, files []string) ([]string, error) {
	quoted := make([]string, len(files))
	for i, f := range files {
		quoted[i] = shellEscape(f)
	}
	list := strings.Join(quoted, " ")
	cmd := command
	if strings.Contains(cmd, filesPlaceholder) {
		cmd = strings.ReplaceAll(cmd, filesPlaceholder, list)
	} else {
		cmd += " " + list
	}
	if dir != "" {
		cmd = "cd " + shellEscape(dir) + " && " + cmd
	}
	res, err := a.runShell(cmd)
	findings := splitNonEmptyLines(string(res.Stdout))
	if err != nil && res.ExitCode != 1 {
		return nil, fmt.Errorf("refactor-signal.command failed (exit %d): %w", res.ExitCode, err)
	}
	return findings, nil
}

// refactorSignalChecklist is the refactorer's checklist when the signal fired.
func refactorSignalChecklist(changed, findings []string) string {
	var b strings.Builder
	b.WriteString("Refactor the story's changed system files to resolve these findings of the repo's own tooling, without changing behaviour. Stay inside these files:\n")
	for _, f := range changed {
		fmt.Fprintf(&b, "- %s\n", f)
	}
	b.WriteString("\nFindings:\n")
	for _, f := range findings {
		fmt.Fprintf(&b, "- [ ] %s\n", f)
	}
	return b.String()
}
