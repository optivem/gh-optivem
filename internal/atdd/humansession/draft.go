package humansession

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// The design drafter (optivem/gh-optivem#563): when the design review takes a
// ticket whose note has empty parts, an agent drafts them before the person's
// Claude session opens, so the person reviews a complete draft. It only reads
// the checkout and answers with text; gh optivem puts that text in the note,
// which stays unapproved until the person approves it.

// draftSkill is the drafter's prompt asset.
const draftSkill = "draft-design"

// draftLimit is how long the drafter may take: the person waits for it.
const draftLimit = 5 * time.Minute

// drafterTools are the only tools of the drafter: it changes nothing.
var drafterTools = []string{"Read", "Glob", "Grep"}

// draftDesign returns note with its empty parts drafted, written to the ticket
// too. A complete note is returned as it is. The note is read again once the
// drafter is done, so what a person wrote on the ticket meanwhile stays. A
// drafter that fails or takes longer than draftLimit is reported and the review opens with the parts still empty: the person can write them
// there, and approve refuses an incomplete note.
func (w *RealWork) draftDesign(ctx context.Context, t orchestrate.Ticket, body, note, tests string) (string, error) {
	missing := tracker.MissingDesignParts(note)
	if len(missing) == 0 || w.DraftDesign == nil {
		return note, nil
	}
	prompt, err := renderDraft(t, body, note, tests)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(w.out, "%s: an agent drafts its design note (%s) before you review it.\n", t.Ref(), strings.Join(missing, ", "))
	limit := w.draftLimit
	if limit == 0 {
		limit = draftLimit
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	reply, draftErr := w.DraftDesign(limited, prompt)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if draftErr != nil && limited.Err() != nil {
		draftErr = fmt.Errorf("no draft within %s: %w", limit, draftErr)
	}
	if draftErr != nil {
		fmt.Fprintf(w.out, "%s: warning: the design note was not drafted, write it in the review: %v\n", t.Ref(), draftErr)
	}

	now, err := w.tracker.ReadBody(ctx, issueOf(t))
	if err != nil {
		return "", fmt.Errorf("read the design note of %s again: %w", t.Ref(), err)
	}
	fresh, flagged := tracker.DesignNote(now)
	if tracker.DesignPending(body) && !tracker.DesignPending(now) {
		fmt.Fprintf(w.out, "%s: warning: its design note was approved or removed on the ticket meanwhile; the draft is not written.\n", t.Ref())
		if flagged {
			return fresh, nil
		}
		return note, nil
	}
	if fresh == "" {
		fresh = tracker.NewDesignNote(nil)
	}
	if draftErr != nil {
		return fresh, nil
	}
	drafted := tracker.FillDesignNote(fresh, reply)
	if part := boundaries(fresh); part != "" && part != boundaries(note) {
		drafted = intake.ReplaceSection(drafted, tracker.DesignBoundaries, part)
	}
	if left := tracker.MissingDesignParts(drafted); len(left) > 0 {
		fmt.Fprintf(w.out, "%s: warning: the drafter left %s empty, write it in the review.\n", t.Ref(), strings.Join(left, ", "))
	}
	if drafted == fresh {
		return fresh, nil
	}
	return drafted, w.writeNote(ctx, t, drafted, "")
}

func boundaries(note string) string {
	return intake.ExtractSection(note, tracker.DesignBoundaries).Body
}

// renderDraft returns the drafter's prompt.
func renderDraft(t orchestrate.Ticket, body, note, tests string) (string, error) {
	data, err := fs.ReadFile(assets.FS, skillsDir+"/"+draftSkill+".md")
	if err != nil {
		return "", fmt.Errorf("no prompt %q: %w", draftSkill, err)
	}
	if tests == "" {
		tests = "(none found)"
	}
	text, err := fill(string(data), map[string]string{
		"ticket":     t.Ref(),
		"body":       body,
		"note":       note,
		"reason":     disabledtests.Reason(t.ID),
		"test-names": strings.ReplaceAll(tests, ",", ", "),
	})
	if err != nil {
		return "", fmt.Errorf("prompt %s: %w", draftSkill, err)
	}
	return text, nil
}

// DrafterArgs are the arguments of the drafter's headless `claude` run: as for
// a review (ClaudeArgs), but with read-only tools. The prompt comes on stdin,
// since it holds the whole ticket.
//
// No --allowedTools: a bare Read there would approve reads outside the checkout
// too, and what the drafter reads can end up on the ticket. Under dontAsk only
// the reads that need no approval run, those in the working directory
// (https://code.claude.com/docs/en/permissions).
func DrafterArgs() []string {
	return append([]string{"-p"}, append(clauderun.SettingSourcesArgs(clauderun.SettingSourcesNone),
		"--strict-mcp-config",
		"--permission-mode", "dontAsk",
		"--tools="+strings.Join(drafterTools, ","),
		"--disallowedTools=Bash,Edit,Write,NotebookEdit,WebFetch,WebSearch",
	)...)
}

// ClaudeDrafter is the drafter for RealWork.DraftDesign: a headless `claude`
// run in dir.
func ClaudeDrafter(dir string) func(ctx context.Context, prompt string) (string, error) {
	return func(ctx context.Context, prompt string) (string, error) {
		cmd := exec.CommandContext(ctx, "claude", DrafterArgs()...)
		cmd.Dir, cmd.Env = dir, SessionEnv(os.Environ(), nil)
		cmd.Stdin = strings.NewReader(prompt)
		// Do not wait for a child that keeps the output open after the limit.
		cmd.WaitDelay = 5 * time.Second
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return "", drafterFailed(err, stdout.String(), stderr.String())
		}
		return stdout.String(), nil
	}
}

// drafterFailed is the error of a failed run, with what claude said about it:
// on stderr, or on stdout when stderr is empty.
func drafterFailed(err error, stdout, stderr string) error {
	said := strings.TrimSpace(stderr)
	if said == "" {
		said = strings.TrimSpace(stdout)
	}
	return fmt.Errorf("the design drafter's claude run: %w: %s", err, said)
}
