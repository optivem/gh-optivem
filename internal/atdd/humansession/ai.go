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

// aiReviewerBrief is added to the review skill: no person is present, so the
// AI does the review itself and ends with its verdict.
const aiReviewerBrief = `

## No person is present: you are the AI reviewer

gh optivem runs this review with an AI reviewer standing in for the person (--ai-reviewer). Wherever the steps above say to ask or agree with the person, decide yourself, as a careful reviewer would, and make the changes within the same rules and paths. Do not wait for anyone.

End your reply with exactly one last line, one of:

    VERDICT: approve
    VERDICT: not finished: <what is left, in one sentence>

Approve only when you would sign the work off yourself. gh optivem then runs the same checks as for a person's approve.
`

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
// (MaxReopens), then the ticket is not finished.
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
	prompt, err := RenderSkill(r, job, a.Person)
	if err != nil {
		return err
	}
	prompt += aiReviewerBrief
	bin := a.Binary
	if bin == "" {
		bin = "claude"
	}
	run := a.run
	if run == nil {
		run = runClaude
	}
	out := a.out()
	fmt.Fprintf(out, "%s: the AI reviewer runs %s.\n", job.Ticket.Ref(), r.Skill)
	reply, runErr := run(ctx, a.Dir, SessionEnv(os.Environ(), a.Env), append([]string{bin, "-p"}, ClaudeArgs(prompt)...))
	if log := a.keep(r, job, prompt, reply); log != "" {
		fmt.Fprintf(out, "%s: the AI reviewer's reply is in %s\n", job.Ticket.Ref(), log)
	}
	if runErr != nil {
		return fmt.Errorf("the AI reviewer's claude run: %w", runErr)
	}
	approve, note, err := ParseVerdict(reply)
	if err != nil {
		return err
	}
	a.approve, a.note = approve, note
	if approve {
		fmt.Fprintf(out, "%s: the AI reviewer approves.\n", job.Ticket.Ref())
	} else {
		fmt.Fprintf(out, "%s: the AI reviewer says not finished: %s\n", job.Ticket.Ref(), note)
	}
	return nil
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
func (a *AIReviewer) keep(r Review, job *orchestrate.Job, prompt, reply string) string {
	if a.LogDir == "" {
		return ""
	}
	if err := os.MkdirAll(a.LogDir, 0o755); err != nil {
		fmt.Fprintf(a.out(), "warning: keep the AI reviewer's log in %s: %v\n", a.LogDir, err)
		return ""
	}
	base := filepath.Join(a.LogDir, fmt.Sprintf("%s-%s-%d", job.Ticket.ID, r.Skill, a.reopens))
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
// is part of the error.
func runClaude(ctx context.Context, dir string, env, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
