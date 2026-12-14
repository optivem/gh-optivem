package codereview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/agents"
	"github.com/optivem/gh-optivem/internal/expand"
)

// agentsDir holds the review agent prompts inside the embedded assets, apart
// from the ATDD agents: the review runs outside a ticket, so it carries no
// ticket preamble and no phase scope.
const agentsDir = "runtime/agents/review"

// emptyTree is git's empty tree object: a diff against it shows every file.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// AgentCodeReviewer is the agent that writes the AI first pass.
const AgentCodeReviewer = "code-reviewer"

// RenderFirstPass returns the code-reviewer prompt for base..head (base ""
// is all history up to head) and its model/effort/tools tuning.
func RenderFirstPass(base, head string) (string, agents.Tuning, error) {
	tuning, err := agents.NewAgentSet(agentsDir).LoadTuning(AgentCodeReviewer)
	if err != nil {
		return "", agents.Tuning{}, err
	}
	data, err := fs.ReadFile(assets.FS, agentsDir+"/"+AgentCodeReviewer+".md")
	if err != nil {
		return "", agents.Tuning{}, fmt.Errorf("code-review: no prompt for agent %q", AgentCodeReviewer)
	}
	diff, log := "git diff "+base+" "+head, "git log "+base+".."+head
	if base == "" {
		// No tag yet: the whole tree is the change (diff against the empty tree).
		diff, log = "git diff "+emptyTree+" "+head, "git log "+head
	}
	rendered := expand.Apply(stripFrontmatter(string(data)), map[string]string{
		"review-range":        rangeText(base, head),
		"review-head":         head,
		"review-diff-command": "`" + diff + "`",
		"review-log-command":  "`" + log + "`",
	})
	if unfilled := expand.FindUnfilled(rendered); len(unfilled) > 0 {
		return "", agents.Tuning{}, fmt.Errorf("code-review: agent %s has unfilled placeholders: %s", AgentCodeReviewer, strings.Join(unfilled, ", "))
	}
	return strings.TrimSpace(rendered) + "\n", tuning, nil
}

func stripFrontmatter(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return s
	}
	if i := strings.Index(s[4:], "\n---\n"); i >= 0 {
		return s[4+i+len("\n---\n"):]
	}
	return s
}

// ClaudeReviewer runs the code-reviewer agent headless through the claude
// runner and returns its final answer.
type ClaudeReviewer struct {
	Claude clauderun.ClaudeRunner
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
}

// FirstPass runs the agent; a failed run or an empty answer is an error.
func (r ClaudeReviewer) FirstPass(ctx context.Context, base, head string) (string, error) {
	prompt, tuning, err := RenderFirstPass(base, head)
	if err != nil {
		return "", err
	}
	res, err := r.Claude.Run(ctx, clauderun.RunOpts{
		Prompt:       prompt,
		Headless:     true,
		Model:        tuning.Model,
		Effort:       tuning.Effort,
		AllowedTools: tuning.Tools,
		Dir:          r.Dir,
		Stdin:        strings.NewReader(""),
		Stdout:       r.Stdout,
		Stderr:       r.Stderr,
	})
	if err != nil {
		return "", fmt.Errorf("agent %s: %w", AgentCodeReviewer, err)
	}
	if strings.TrimSpace(res.ResultText) == "" {
		return "", errors.New("agent " + AgentCodeReviewer + " returned no review")
	}
	return res.ResultText, nil
}
