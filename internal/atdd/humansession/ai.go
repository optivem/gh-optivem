package humansession

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
)

// AIReviewerName is written after the person's name in every pick-up, approve
// and not-finished comment of a session run by the AI reviewer, so the tracker
// never shows an AI verdict as a person's (optivem/gh-optivem#571).
const AIReviewerName = "AI reviewer"

// AIReviewerPerson is the name the session writes for the AI reviewer that
// stands in for person.
func AIReviewerPerson(person string) string {
	return person + " (" + AIReviewerName + ")"
}

// The AI reviewer's own prompt parts: its instructions, which lead the prompt,
// the verdict lines, which end it, and the one follow-up when the verdict line
// is missing. Between the first two stands the review skill worded for it,
// <skill>.ai.md (optivem/gh-optivem#579).
const (
	aiReviewerLead       = "ai-reviewer"
	aiReviewerVerdict    = "ai-reviewer-verdict"
	aiReviewerAskVerdict = "ai-reviewer-ask-verdict"
	aiSkillSuffix        = ".ai"
)

// RenderAISkill returns the review skill's prompt for the AI reviewer.
func RenderAISkill(r Review, job *orchestrate.Job, person string) (string, error) {
	return renderPrompt(r, job, person, aiReviewerLead, r.Skill+aiSkillSuffix, aiReviewerVerdict)
}

// verdictLine is the AI reviewer's last line.
var verdictLine = regexp.MustCompile(`(?im)^\s*VERDICT:\s*(approve|not finished)\b[:\s-]*(.*)$`)

// ParseVerdict reads the AI reviewer's verdict from its reply: the last
// VERDICT line. A reply with none is an error, never an approve.
func ParseVerdict(reply string) (approve bool, note string, err error) {
	ms := verdictLine.FindAllStringSubmatch(reply, -1)
	if len(ms) == 0 {
		return false, "", fmt.Errorf("the AI reviewer's reply has no VERDICT line, so nothing is approved")
	}
	m := ms[len(ms)-1]
	return strings.EqualFold(m[1], "approve"), strings.TrimSpace(m[2]), nil
}

// AIReviewer stands in for the person: as the Launcher it runs the review
// skill headless (`claude -p`, the same tools as a person's session), as the
// Prompter it answers the session's questions from the verdict. A check that
// fails after its approve sends the review back to it once with the failure
// (MaxReopens), then the ticket is not finished. A reply with no verdict gets
// one follow-up that asks only for it, then the review fails.
type AIReviewer struct {
	Dir    string
	Env    []string
	Person string
	// Binary is the claude CLI ("claude" when empty).
	Binary string
	// LogDir keeps each review's prompt and reply; none kept when empty.
	LogDir string
	// MaxReopens is how often a review whose approve failed a check is run
	// again with the failure (1 when 0).
	MaxReopens int
	Out        io.Writer
	// run runs claude and returns its stdout; runClaude when nil.
	run func(ctx context.Context, dir string, env, args []string) (string, error)

	ticket   string
	approve  bool
	note     string
	approved bool
	reopens  int
}

func (a *AIReviewer) Open(ctx context.Context, r Review, job *orchestrate.Job) error {
	if job.Ticket.ID != a.ticket {
		a.ticket, a.reopens = job.Ticket.ID, 0
	}
	a.approved = false
	prompt, err := RenderAISkill(r, job, a.Person)
	if err != nil {
		return err
	}
	bin := a.Binary
	if bin == "" {
		bin = "claude"
	}
	out := a.out()
	fmt.Fprintf(out, "%s: the AI reviewer runs %s.\n", job.Ticket.Ref(), r.Skill)
	// Its own conversation id, so the follow-up resumes this review and no
	// other claude session of the checkout.
	session := uuid.NewString()
	reply, err := a.claude(ctx, r, job, "", prompt, bin, "-p", "--session-id", session)
	if err != nil {
		return err
	}
	approve, note, err := ParseVerdict(reply)
	if err != nil {
		fmt.Fprintf(out, "%s: %v; asking it once for its verdict.\n", job.Ticket.Ref(), err)
		ask, readErr := readSkill(aiReviewerAskVerdict)
		if readErr != nil {
			return readErr
		}
		if reply, err = a.claude(ctx, r, job, "-verdict", ask, bin, "-p", "--resume", session); err != nil {
			return err
		}
		if approve, note, err = ParseVerdict(reply); err != nil {
			return err
		}
	}
	a.approve, a.note = approve, note
	if approve {
		fmt.Fprintf(out, "%s: the AI reviewer approves.\n", job.Ticket.Ref())
	} else {
		fmt.Fprintf(out, "%s: the AI reviewer says not finished: %s\n", job.Ticket.Ref(), note)
	}
	return nil
}

// claude runs the command with the review's arguments and prompt, keeps both
// sides of it (suffix tells the follow-up from the review) and returns the
// reply.
func (a *AIReviewer) claude(ctx context.Context, r Review, job *orchestrate.Job, suffix, prompt string, command ...string) (string, error) {
	run := a.run
	if run == nil {
		run = runClaude
	}
	reply, runErr := run(ctx, a.Dir, SessionEnv(os.Environ(), a.Env), append(command, ClaudeArgs(prompt)...))
	if log := a.keep(r, job, suffix, prompt, reply); log != "" {
		fmt.Fprintf(a.out(), "%s: the AI reviewer's reply is in %s\n", job.Ticket.Ref(), log)
	}
	if runErr != nil {
		return "", fmt.Errorf("the AI reviewer's claude run: %w", runErr)
	}
	return reply, nil
}

// Ask answers the session's questions from the last verdict. A question it
// does not know is an error, never a guess.
func (a *AIReviewer) Ask(question string) (string, error) {
	switch {
	case strings.HasSuffix(question, QuestionTake):
		return "y", nil
	case strings.HasSuffix(question, QuestionApprove):
		if !a.approve {
			return "n", nil
		}
		if !a.approved {
			a.approved = true
			return "a", nil
		}
		// Its approve failed a check: run the review again with the failure,
		// at most MaxReopens times.
		max := a.MaxReopens
		if max == 0 {
			max = 1
		}
		if a.reopens < max {
			a.reopens++
			return "r", nil
		}
		a.approve, a.note = false, fmt.Sprintf("the checks still failed after %d fix(es) by the AI reviewer", a.reopens)
		return "n", nil
	case strings.HasSuffix(question, QuestionComment):
		if a.note == "" {
			return AIReviewerName + ": not finished.", nil
		}
		return AIReviewerName + ": " + a.note, nil
	}
	return "", fmt.Errorf("the AI reviewer has no answer to %q", question)
}

func (a *AIReviewer) out() io.Writer {
	if a.Out == nil {
		return io.Discard
	}
	return a.Out
}

// keep writes the review's prompt and reply to LogDir and returns the reply's
// path, "" when nothing was kept.
func (a *AIReviewer) keep(r Review, job *orchestrate.Job, suffix, prompt, reply string) string {
	if a.LogDir == "" {
		return ""
	}
	if err := os.MkdirAll(a.LogDir, 0o755); err != nil {
		fmt.Fprintf(a.out(), "warning: keep the AI reviewer's log in %s: %v\n", a.LogDir, err)
		return ""
	}
	base := filepath.Join(a.LogDir, fmt.Sprintf("%s-%s-%d%s", job.Ticket.ID, r.Skill, a.reopens, suffix))
	if err := os.WriteFile(base+".prompt.md", []byte(prompt), 0o644); err != nil {
		fmt.Fprintf(a.out(), "warning: keep the AI reviewer's prompt: %v\n", err)
	}
	if err := os.WriteFile(base+".reply.md", []byte(reply), 0o644); err != nil {
		fmt.Fprintf(a.out(), "warning: keep the AI reviewer's reply: %v\n", err)
		return ""
	}
	return base + ".reply.md"
}

// runClaude runs args[0] with the rest in dir and returns its stdout; stderr
// is part of the error. The last argument is the prompt (promptFileArgs).
func runClaude(ctx context.Context, dir string, env, args []string) (string, error) {
	args, cleanup, err := promptFileArgs(dir, args)
	if err != nil {
		return "", err
	}
	defer cleanup()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
