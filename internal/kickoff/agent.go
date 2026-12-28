package kickoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/agents"
	"github.com/optivem/gh-optivem/internal/expand"
)

// agentsDir holds the kickoff agent prompts inside the embedded assets. They
// are kept apart from the ATDD agents: they run outside a ticket, so they
// carry no ticket preamble and no phase scope.
const agentsDir = "runtime/agents/kickoff"

// Agent names, matching the prompt files under agentsDir.
const (
	AgentDescriber     = "description-drafter" // only for an existing system
	AgentContextWriter = "system-context-writer"
	AgentPrototyper    = "ux-prototyper"
	AgentRecognizer    = "use-case-recognizer"
	AgentDiagramWriter = "use-case-diagram-writer"
	AgentShortWriter   = "short-narrative-writer"
	AgentUseCaseWriter = "use-case-writer"
	AgentStoryWriter   = "story-writer"
)

// AgentNames lists every agent of kickoff and `gh optivem use-case`.
var AgentNames = []string{AgentDescriber, AgentContextWriter, AgentPrototyper, AgentRecognizer, AgentDiagramWriter, AgentShortWriter, AgentUseCaseWriter, AgentStoryWriter}

// agentWriteScope is where each agent of kickoff may write, as repo-relative slash-form
// paths: a folder ends in "/", anything else is that one file. A run that
// changes anything else fails: the prompt states the scope, and this check
// enforces it. The agents of one use case have useCaseWriteScope.
func agentWriteScope(l Layout) map[string][]string {
	return map[string][]string{
		AgentDescriber:     {DescriptionDraft},
		AgentContextWriter: {l.ContextFile(), AgentReplies},
		AgentPrototyper:    {PrototypeDir + "/", AgentReplies},
		AgentRecognizer:    {RoutesFile},
		AgentDiagramWriter: {l.DiagramFile(), AgentReplies},
	}
}

// RenderAgent returns the prompt for the named agent with vars substituted,
// plus its model/effort tuning. A placeholder of the prompt that vars does not
// fill is an error. The values are put in as they are: a ${name} in the user's
// feedback stays text.
func RenderAgent(name string, vars map[string]string) (string, agents.Tuning, error) {
	set := agents.NewAgentSet(agentsDir)
	tuning, err := set.LoadTuning(name)
	if err != nil {
		return "", agents.Tuning{}, err
	}
	data, err := fs.ReadFile(assets.FS, agentsDir+"/"+name+".md")
	if err != nil {
		return "", agents.Tuning{}, fmt.Errorf("kickoff: no prompt for agent %q", name)
	}
	body := stripFrontmatter(string(data))
	merged := map[string]string{}
	for k, v := range vars {
		merged[k] = v
	}
	var unfilled []string
	if name == AgentStoryWriter {
		for key, asset := range map[string]string{"ac-format": "runtime/shared/ac-format.md", "escc-format": "runtime/shared/escc-format.md"} {
			chunk, err := fs.ReadFile(assets.FS, asset)
			if err != nil {
				return "", agents.Tuning{}, fmt.Errorf("kickoff: read %s: %w", asset, err)
			}
			merged[key] = strings.TrimRight(string(chunk), "\n")
			unfilled = append(unfilled, expand.FindUnfilled(merged[key])...)
		}
	}
	var pairs []string
	for k, v := range merged {
		pairs = append(pairs, "${"+k+"}", v)
	}
	for _, p := range expand.FindUnfilled(body) {
		if _, ok := merged[strings.Trim(p, "${}")]; !ok {
			unfilled = append(unfilled, p)
		}
	}
	if len(unfilled) > 0 {
		return "", agents.Tuning{}, fmt.Errorf("kickoff: agent %s has unfilled placeholders: %s", name, strings.Join(unfilled, ", "))
	}
	// One pass, so no value is ever expanded again.
	rendered := strings.NewReplacer(pairs...).Replace(body)
	return strings.TrimRight(rendered, "\n") + "\n", tuning, nil
}

func stripFrontmatter(s string) string {
	if !strings.HasPrefix(s, "---\n") && !strings.HasPrefix(s, "---\r\n") {
		return s
	}
	rest := s[strings.Index(s, "\n")+1:]
	for _, marker := range []string{"\n---\n", "\n---\r\n"} {
		if i := strings.Index("\n"+rest, marker); i >= 0 {
			return ("\n" + rest)[i+len(marker):]
		}
	}
	return s
}

// AgentRunner runs kickoff agents headless through the claude CLI and
// enforces each agent's write scope.
type AgentRunner struct {
	Layout Layout
	Claude clauderun.ClaudeRunner
	Stdout io.Writer
	Stderr io.Writer
	// Snapshot overrides the working-tree snapshot used for the scope check
	// (tests only).
	Snapshot func(root string) (map[string]string, error)
}

// Run renders the agent, runs it, and fails when it changed files outside its
// write scope. A round of feedback on the prototype continues the session of the
// round before (runPrototypeRound).
func (r AgentRunner) Run(ctx context.Context, name string, vars map[string]string) error {
	prompt, tuning, err := RenderAgent(name, vars)
	if err != nil {
		return err
	}
	snapshot := r.Snapshot
	if snapshot == nil {
		snapshot = snapshotTree
	}
	read := func() (map[string]string, error) {
		snap, err := snapshot(r.Layout.Root)
		if err != nil {
			return nil, err
		}
		// The agent only reads the other repos with code of the system.
		for _, dir := range otherClones(ctx) {
			there, err := snapshot(dir)
			if err != nil {
				return nil, err
			}
			for p, sum := range there {
				snap[filepath.ToSlash(dir)+"/"+p] = sum
			}
		}
		return addRunData(r.Layout.Root, snap)
	}
	before, err := read()
	if err != nil {
		return fmt.Errorf("snapshot before %s: %w", name, err)
	}
	guard, err := guardChat(ctx, r.Layout)
	if err != nil {
		return fmt.Errorf("snapshot before %s: %w", name, err)
	}
	scope := agentWriteScope(r.Layout)[name]
	if id := vars[useCaseVar]; id != "" {
		scope = useCaseWriteScope(r.Layout, name, id)
	}
	// The PreToolUse path hook refuses an Edit/Write outside the agent's
	// write scope as it happens (optivem/gh-optivem#338); the snapshot check
	// below stays for edits made through Bash.
	hookSettings, err := clauderun.WriteGuardHookSettings(r.Layout.Root, scope)
	if err != nil {
		return fmt.Errorf("agent %s: %w", name, err)
	}
	opts := clauderun.RunOpts{
		Prompt:       prompt,
		Headless:     true,
		Model:        tuning.Model,
		Effort:       tuning.Effort,
		HookSettings: hookSettings,
		Input:        InputOf(ctx),
		ReadDirs:     otherClones(ctx),
		Dir:          r.Layout.Root,
		Stdin:        os.Stdin,
		Stdout:       r.Stdout,
		Stderr:       r.Stderr,
	}
	session := ""
	if name == AgentPrototyper {
		session, err = r.runPrototypeRound(ctx, opts, vars["feedback"], vars[useCaseVar])
	} else {
		_, err = r.Claude.Run(ctx, opts)
	}
	// Also after a failed run: the messages are the user's.
	touched, guardErr := guard()
	chat := ChatFile + " (your messages were put back; what it wrote, if anything, is in " + ChatAside + ")"
	if err != nil {
		err = fmt.Errorf("agent %s failed: %w", name, err)
		if touched {
			err = fmt.Errorf("%w; it also changed %s", err, chat)
		}
		return errors.Join(err, guardErr)
	}
	if guardErr != nil {
		return fmt.Errorf("agent %s: %w", name, guardErr)
	}
	after, err := read()
	if err != nil {
		return fmt.Errorf("snapshot after %s: %w", name, err)
	}
	if _, ok := after[PrototypeSession]; !ok {
		delete(before, PrototypeSession) // runPrototypeRound drops it for a new session
	}
	if touched { // kickoff's own
		delete(before, ChatAside)
		delete(after, ChatAside)
	}
	out := outOfScope(before, after, scope)
	if touched {
		out = append(out, chat)
	}
	if len(out) > 0 {
		return fmt.Errorf("agent %s changed files outside its scope (%s): %s", name, strings.Join(scope, ", "), strings.Join(out, ", "))
	}
	if name == AgentPrototyper {
		if _, err := ReadRoutes(r.Layout); err != nil {
			return fmt.Errorf("agent %s left no list of use cases: %w", name, err)
		}
	}
	if session != "" {
		r.keepPrototypeSession(ctx, session, vars[useCaseVar])
	}
	return nil
}

// outOfScope returns the paths that differ between two snapshots and sit
// outside every allowed folder, file or pattern.
func outOfScope(before, after map[string]string, allowed []string) []string {
	var bad []string
	seen := map[string]bool{}
	check := func(p string) {
		if seen[p] || before[p] == after[p] {
			return
		}
		seen[p] = true
		for _, a := range allowed {
			if p == a || (strings.HasSuffix(a, "/") && strings.HasPrefix(p, a)) {
				return
			}
			if ok, err := path.Match(a, p); err == nil && ok && strings.Contains(a, "*") {
				return
			}
		}
		bad = append(bad, p)
	}
	for p := range before {
		check(p)
	}
	for p := range after {
		check(p)
	}
	sort.Strings(bad)
	return bad
}

// snapshotTree maps every dirty or untracked path in the git working tree to a
// hash of its content ("" for a deleted file), so an agent editing an already
// dirty file is still detected.
func snapshotTree(root string) (map[string]string, error) {
	cmd := exec.Command("git", "-C", root, "status", "--porcelain", "-z", "-uall")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	snap := map[string]string{}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		status, path := e[:2], e[3:]
		if status[0] == 'R' || status[0] == 'C' {
			i++ // the original path follows as its own entry
		}
		if isChatFile(path) {
			continue // the review page writes it during a run; see guardChat
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			snap[path] = ""
			continue
		}
		sum := sha256.Sum256(data)
		snap[path] = fmt.Sprintf("%x", sum)
	}
	return snap, nil
}
