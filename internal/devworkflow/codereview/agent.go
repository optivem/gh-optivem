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

// firstPassAttempts caps the agent runs FirstPass makes to get a final
// review: a run can end on an interim message (e.g. "the reviewers are still
// running") when the agent hands its work to background tasks it never waits
// for, and that message must never be posted as the review.
const firstPassAttempts = 3

// reviewSections are the headings the code-reviewer's output contract
// requires; an answer missing one is not the final review.
var reviewSections = []string{"### Test-gaming check", "### Findings"}

// isFinalReview reports whether text carries every section of the review.
func isFinalReview(text string) bool {
	for _, h := range reviewSections {
		if !strings.Contains(text, h) {
			return false
		}
	}
	return true
}

// FirstPass runs the agent until it returns the final review (every section
// of its output contract), at most firstPassAttempts times. A failed run, an
// empty answer, or only interim answers is an error naming the last answer.
func (r ClaudeReviewer) FirstPass(ctx context.Context, base, head string) (string, error) {
	prompt, tuning, err := RenderFirstPass(base, head)
	if err != nil {
		return "", err
	}
	last := ""
	for attempt := 1; attempt <= firstPassAttempts; attempt++ {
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
		last = strings.TrimSpace(res.ResultText)
		if last == "" {
			return "", errors.New("agent " + AgentCodeReviewer + " returned no review")
		}
		if isFinalReview(last) {
			return res.ResultText, nil
		}
		if r.Stderr != nil {
			fmt.Fprintf(r.Stderr, "code-review: attempt %d/%d of agent %s ended without the review (no %s sections); running it again\n",
				attempt, firstPassAttempts, AgentCodeReviewer, strings.Join(reviewSections, " and "))
		}
	}
	return "", fmt.Errorf("agent %s returned no final review in %d runs (each answer lacked the %s sections); last answer: %q",
		AgentCodeReviewer, firstPassAttempts, strings.Join(reviewSections, " and "), last)
}
