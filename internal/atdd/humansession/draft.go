package humansession

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// The design drafter (optivem/gh-optivem#563): when the design review takes a
// ticket whose note has empty parts, an agent drafts them before the person's
// Claude session opens, so the person reviews a complete draft. It only reads
// the checkout and answers with text; gh optivem puts that text in the note,
// which stays unapproved until the person approves it.

// draftSkill is the drafter's prompt asset.
const draftSkill = "draft-design"

// drafterTools are the only tools of the drafter: it changes nothing.
var drafterTools = []string{"Read", "Glob", "Grep"}

// draftDesign returns note with its empty parts drafted, written to the ticket
// too. A complete note is returned as it is. A drafter that fails is reported
// and the review opens with the parts still empty: the person can write them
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
	reply, err := w.DraftDesign(ctx, prompt)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		fmt.Fprintf(w.out, "%s: warning: the design note was not drafted, write it in the review: %v\n", t.Ref(), err)
		return note, nil
	}
	drafted := tracker.FillDesignNote(note, reply)
	if left := tracker.MissingDesignParts(drafted); len(left) > 0 {
		fmt.Fprintf(w.out, "%s: warning: the drafter left %s empty, write it in the review.\n", t.Ref(), strings.Join(left, ", "))
	}
	if drafted == note {
		return note, nil
	}
	return drafted, w.writeNote(ctx, t, drafted, "")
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
func DrafterArgs() []string {
	return append([]string{"-p"}, append(clauderun.SettingSourcesArgs(clauderun.SettingSourcesNone),
		"--strict-mcp-config",
		"--permission-mode", "dontAsk",
		"--allowedTools="+strings.Join(drafterTools, ","),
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
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("the design drafter's claude run: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return stdout.String(), nil
	}
}
