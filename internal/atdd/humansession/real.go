package humansession

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/assets"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// ---------------------------------------------------------------------------
// Tracker
// ---------------------------------------------------------------------------

type realTracker struct {
	orchestrate.Tracker
	t       tracker.Tracker
	comment tracker.Commenter
	person  string
}

// NewTracker adapts a tracker backend to the session: the queues as the
// autonomous session reads them (oldest first, P0 read from the labels), the
// claims written with the person's pick-up.
func NewTracker(t tracker.Tracker, person string) (Tracker, error) {
	ot, err := orchestrate.NewTracker(t)
	if err != nil {
		return nil, err
	}
	c, ok := t.(tracker.Commenter)
	if !ok {
		return nil, errors.New("this tracker cannot comment on a ticket, so the human session cannot write its pick-up")
	}
	return &realTracker{Tracker: ot, t: t, comment: c, person: person}, nil
}

func (r *realTracker) Claim(ctx context.Context, t orchestrate.Ticket, from, to string) error {
	// The pick-up first: a ticket held with no pick-up would be offered to
	// nobody. A pick-up left on a ticket whose claim was lost is harmless:
	// only a held ticket is offered, by its newest pick-up.
	if _, err := r.comment.AddComment(ctx, t.Handle, tracker.PickedUpBy(PickUp(r.person))); err != nil {
		return fmt.Errorf("write the pick-up on %s: %w", t.Ref(), err)
	}
	err := r.t.Claim(ctx, t.Handle, from, to)
	if errors.Is(err, tracker.ErrClaimLost) {
		// Another person's claim won, but this pick-up may be the newest:
		// release it, so the ticket is never offered to this person as theirs.
		// A failed release is returned alone, not as a lost claim, so the
		// session stops on it instead of moving on as if nothing happened.
		if _, rerr := r.comment.AddComment(ctx, t.Handle, releasedByPrefix+PickUp(r.person)); rerr != nil {
			return fmt.Errorf("%s was claimed by someone else, and its pick-up for %s could not be released, so it may be offered to %s as theirs; delete that pick-up comment by hand: %w", t.Ref(), r.person, r.person, rerr)
		}
	}
	return err
}

// SendBack writes the comment first: the agent's queue must never hold a
// ticket that was sent back with no reason.
func (r *realTracker) SendBack(ctx context.Context, t orchestrate.Ticket, from, to, body string) error {
	if err := r.Comment(ctx, t, body); err != nil {
		return fmt.Errorf("write why %s is sent back: %w", t.Ref(), err)
	}
	return r.t.Claim(ctx, t.Handle, from, to)
}

// RouteToDesign implements Tracker.
func (r *realTracker) RouteToDesign(ctx context.Context, t orchestrate.Ticket) (bool, error) {
	return tracker.RouteToDesign(ctx, r.t, issueOf(t))
}

const releasedByPrefix = tracker.ReleasedByPrefix

// PickedUp is the newest pick-up on t that no release withdrew.
func (r *realTracker) PickedUp(ctx context.Context, t orchestrate.Ticket) (string, error) {
	cs, err := r.comment.Comments(ctx, t.Handle)
	if err != nil {
		return "", fmt.Errorf("read the comments of %s: %w", t.Ref(), err)
	}
	return holder(cs), nil
}

// holder reads the pick-ups and releases of comments, in order: a release
// withdraws the newest pick-up with the same text.
func holder(cs []tracker.Comment) string {
	var picks []string
	for _, c := range cs {
		b := strings.TrimSpace(c.Body)
		switch {
		case strings.HasPrefix(b, tracker.PickedUpByPrefix):
			picks = append(picks, strings.TrimSpace(strings.TrimPrefix(b, tracker.PickedUpByPrefix)))
		case strings.HasPrefix(b, releasedByPrefix):
			who := strings.TrimSpace(strings.TrimPrefix(b, releasedByPrefix))
			for i := len(picks) - 1; i >= 0; i-- {
				if picks[i] == who {
					picks = append(picks[:i], picks[i+1:]...)
					break
				}
			}
		}
	}
	if len(picks) == 0 {
		return ""
	}
	return picks[len(picks)-1]
}

// ---------------------------------------------------------------------------
// Work: the autonomous session's checks and actions, run on approve
// ---------------------------------------------------------------------------

// The job values the session adds.
const (
	valueBase         = "base"
	valuePendingPush  = "human-pending-push"
	valueTicketStatus = "human-status"
)

// RealWork runs the reviews' checks and actions in the checkout: the same
// steps the autonomous session runs (orchestrate.Real), called by name.
type RealWork struct {
	cfg     *projectconfig.Config
	dir     string
	tracker tracker.Tracker
	exec    orchestrate.Exec
	deps    orchestrate.Deps
	out     io.Writer
	// DraftDesign runs the design drafter's prompt and returns its reply; nil:
	// the design review opens with the note as it is on the ticket.
	DraftDesign func(ctx context.Context, prompt string) (string, error)
	// draftLimit replaces the constant draftLimit in a test; 0: the constant.
	draftLimit time.Duration
}

// NewWork wires the session's work to the autonomous session's checks and
// actions in o's checkout.
func NewWork(o *orchestrate.Real) (*RealWork, error) {
	d, err := o.Deps()
	if err != nil {
		return nil, err
	}
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	return &RealWork{cfg: o.Cfg, dir: o.Dir, tracker: o.Tracker, exec: o.Exec, deps: d, out: out}, nil
}

func (w *RealWork) Ready(ctx context.Context) error { return w.deps.Workspace.Ready(ctx) }

// Enter implements Work.
func (w *RealWork) Enter(ctx context.Context, r Review, t orchestrate.Ticket) error {
	return w.run(ctx, w.deps.Checks, r.EntryChecks, &orchestrate.Job{Ticket: t, Attempt: 1, Attempts: 1, Values: map[string]string{}, Outputs: map[string][]string{}})
}

func (w *RealWork) git(ctx context.Context, args ...string) (string, error) {
	out, err := w.exec(ctx, w.dir, "git", args...)
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (w *RealWork) testDirs() []string {
	var dirs []string
	for _, p := range atdd.TestSidePaths(w.cfg) {
		dirs = append(dirs, filepath.Join(w.dir, filepath.FromSlash(p)))
	}
	return dirs
}

func setting(agent string) (orchestrate.Setting, error) {
	for _, s := range orchestrate.Settings() {
		if s.Agent == agent {
			return s, nil
		}
	}
	return orchestrate.Setting{}, fmt.Errorf("no agent %q in the autonomous session", agent)
}

// Prepare builds the job. For the blocked code fix the story's tests are
// enabled (those still disabled with its number; else those named in its
// Story tests comment), as for the code writer; for the tests the job names
// the tests disabled with the ticket number.
func (w *RealWork) Prepare(ctx context.Context, r Review, t orchestrate.Ticket) (*orchestrate.Job, error) {
	if r.Agent == orchestrate.DesignReview {
		return w.prepareDesign(ctx, r, t)
	}
	s, err := setting(r.Agent)
	if err != nil {
		return nil, err
	}
	paths, err := w.deps.Workspace.Paths(s.MayChange)
	if err != nil {
		return nil, err
	}
	head, err := w.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	job := &orchestrate.Job{Setting: s, Ticket: t, Attempt: 1, Attempts: 1, MayChange: paths,
		Outputs: map[string][]string{}, Values: map[string]string{valueBase: strings.TrimSpace(head), valueTicketStatus: r.Held}}
	reason := disabledtests.Reason(t.ID)
	if r.Agent != orchestrate.CodeWriter {
		found, err := disabledtests.FindInDirs(w.testDirs(), reason)
		if err != nil {
			return nil, err
		}
		job.Values[orchestrate.OutputTestNames] = strings.Join(disabledtests.Names(found), ",")
		return job, nil
	}
	found, err := disabledtests.EnableInDirs(w.testDirs(), reason)
	if err != nil {
		return nil, err
	}
	names := disabledtests.Names(found)
	if len(names) == 0 {
		if names, err = w.recordedTests(ctx, t); err != nil {
			return nil, err
		}
	}
	job.Values[orchestrate.OutputTestNames] = strings.Join(names, ",")
	var files []string
	for _, f := range found {
		rel := f.File
		if filepath.IsAbs(rel) {
			if rel, err = filepath.Rel(w.dir, f.File); err != nil {
				return nil, err
			}
		}
		if rel = filepath.ToSlash(rel); !slices.Contains(files, rel) {
			files = append(files, rel)
		}
	}
	job.Values[orchestrate.ValueEnabledFiles] = strings.Join(files, "\n")
	return job, nil
}

// recordedTests are the names in the ticket's Story tests comment.
func (w *RealWork) recordedTests(ctx context.Context, t orchestrate.Ticket) ([]string, error) {
	c, ok := w.tracker.(tracker.Commenter)
	if !ok {
		return nil, nil
	}
	cs, err := c.Comments(ctx, t.Handle)
	if err != nil {
		return nil, fmt.Errorf("read the comments of %s: %w", t.Ref(), err)
	}
	st, ok := tracker.FindStoryTests(cs)
	if !ok {
		return nil, nil
	}
	names, _ := tracker.ParseStoryTests(st.Body)
	return names, nil
}

// changed are the files changed in the checkout since its last commit.
func (w *RealWork) changed(ctx context.Context) ([]string, error) {
	return w.deps.Workspace.Changed(ctx, orchestrate.Snapshot{})
}

// Approve checks the person changed only the review's paths, runs its checks
// and then its success actions. The tests are checked enabled and committed
// disabled with the ticket number; a review that changed nothing commits
// nothing.
func (w *RealWork) Approve(ctx context.Context, r Review, job *orchestrate.Job) error {
	changed, err := w.changed(ctx)
	if err != nil {
		return err
	}
	allowed := append([]string{}, job.MayChange...)
	if r.Agent == orchestrate.CodeWriter && job.Values[orchestrate.ValueEnabledFiles] == "" {
		// A ticket a previous session left held has its tests enabled
		// already: the changed test files are the enabled ones, and the
		// approved-tests check makes sure enabling is all that changed.
		if tests := inside(changed, atdd.TestSidePaths(w.cfg)); len(tests) > 0 {
			job.Values[orchestrate.ValueEnabledFiles] = strings.Join(tests, "\n")
		}
	}
	if v := job.Values[orchestrate.ValueEnabledFiles]; v != "" {
		allowed = append(allowed, strings.Split(v, "\n")...)
	}
	if out := outside(changed, allowed); len(out) > 0 {
		return orchestrate.Fail(CheckChangedFiles, "files outside the "+r.Name+"'s paths changed: "+strings.Join(out, ", "))
	}
	if r.Agent == orchestrate.DesignReview {
		return w.approveDesign(ctx, r, job)
	}
	if r.Agent == orchestrate.CodeWriter {
		if err := w.run(ctx, w.deps.Checks, r.Checks, job); err != nil {
			return err
		}
		return w.succeed(ctx, r, job)
	}
	if err := w.checkTests(ctx, r, job); err != nil {
		return err
	}
	if changed, err = w.changed(ctx); err != nil {
		return err
	}
	if len(changed) == 0 && job.Values[valuePendingPush] == "" {
		return nil
	}
	return w.succeed(ctx, r, job)
}

// checkTests enables the tests disabled with the ticket number, runs the
// checks, and puts the files back as they were: disabled.
func (w *RealWork) checkTests(ctx context.Context, r Review, job *orchestrate.Job) (err error) {
	reason := disabledtests.Reason(job.Ticket.ID)
	found, err := disabledtests.FindInDirs(w.testDirs(), reason)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return orchestrate.Fail(CheckDisabledWithIssue, fmt.Sprintf("no test is disabled with %q: the story's tests must be on this checkout, disabled with its number until the code is written", reason))
	}
	saved := map[string][]byte{}
	for _, f := range found {
		p := f.File
		if !filepath.IsAbs(p) {
			p = filepath.Join(w.dir, filepath.FromSlash(p))
		}
		if _, ok := saved[p]; ok {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		saved[p] = b
	}
	defer func() {
		// The tests must be disabled again before anything is committed: a
		// file not put back fails the approve, so nothing is committed or
		// moved.
		var bad []error
		for p, b := range saved {
			if werr := writeFile(p, b, 0o644); werr != nil {
				bad = append(bad, werr)
			}
		}
		if len(bad) > 0 {
			err = errors.Join(append([]error{err, fmt.Errorf("put the story's tests back to disabled with %q (fix the files by hand before approving again)", reason)}, bad...)...)
		}
	}()
	if _, err := disabledtests.EnableInDirs(w.testDirs(), reason); err != nil {
		return err
	}
	job.Values[orchestrate.OutputTestNames] = strings.Join(disabledtests.Names(found), ",")
	job.Outputs[orchestrate.OutputTestNames] = disabledtests.Names(found)
	return w.run(ctx, w.deps.Checks, r.Checks, job)
}

// succeed runs the success actions; a commit that was made but not pushed
// (a push that failed) is not made again.
func (w *RealWork) succeed(ctx context.Context, r Review, job *orchestrate.Job) error {
	for _, name := range r.SuccessAction {
		if name == orchestrate.ActionCommit && job.Values[valuePendingPush] != "" {
			continue
		}
		if err := w.run(ctx, w.deps.Actions, []string{name}, job); err != nil {
			return err
		}
		switch name {
		case orchestrate.ActionCommit:
			job.Values[valuePendingPush] = "yes"
		case orchestrate.ActionPush:
			delete(job.Values, valuePendingPush)
		}
	}
	return nil
}

func (w *RealWork) run(ctx context.Context, steps map[string]orchestrate.Step, names []string, job *orchestrate.Job) error {
	for _, n := range names {
		step, ok := steps[n]
		if !ok {
			return fmt.Errorf("no check or action %q in the autonomous session", n)
		}
		if err := step(ctx, job); err != nil {
			return err
		}
	}
	return nil
}

// Keep pushes the unfinished work to the ticket's blocked/<number> branch
// (the autonomous session's park) and returns where it is.
func (w *RealWork) Keep(ctx context.Context, r Review, job *orchestrate.Job) (string, error) {
	if r.Agent == orchestrate.DesignReview {
		return w.keepDesign(ctx, job)
	}
	return w.park(ctx, job)
}

// park pushes what changed to the ticket's blocked/<number> branch.
func (w *RealWork) park(ctx context.Context, job *orchestrate.Job) (string, error) {
	changed, err := w.changed(ctx)
	if err != nil || len(changed) == 0 {
		return "", err
	}
	park, ok := w.deps.Actions[orchestrate.ActionPark]
	if !ok {
		return "", errors.New("no park action in the autonomous session")
	}
	delete(job.Values, orchestrate.ValueParked)
	if err := park(ctx, job); err != nil {
		return "", err
	}
	return job.Values[orchestrate.ValueParked], nil
}

// under tells whether the file is one of the paths or under one.
func under(file string, paths []string) bool {
	for _, p := range paths {
		p = strings.TrimSuffix(filepath.ToSlash(p), "/")
		if p != "" && (file == p || strings.HasPrefix(file, p+"/")) {
			return true
		}
	}
	return false
}

// outside returns the changed files under none of the allowed paths.
func outside(changed, allowed []string) []string {
	var out []string
	for _, c := range changed {
		if !under(c, allowed) {
			out = append(out, c)
		}
	}
	return out
}

// inside returns the changed files under one of the paths.
func inside(changed, paths []string) []string {
	var out []string
	for _, c := range changed {
		if under(c, paths) {
			out = append(out, c)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Launcher: the interactive Claude session
// ---------------------------------------------------------------------------

// writeFile writes a test file back; a variable, so a test can make it fail.
var writeFile = os.WriteFile

// skillsDir holds the review skills' prompts.
const skillsDir = "runtime/agents/session"

// AllowedTools are the only tools a review session may use (with
// --permission-mode dontAsk, anything else is refused without asking): its
// file work, the test and system commands of the step, the read-only git and
// the ticket's view. Never a status, the tracker, a commit or a push: gh
// optivem sets the status itself after the person approves, and commits and
// pushes after its checks (#456: the review skill has no way to set a
// status).
var AllowedTools = []string{
	"Read", "Glob", "Grep", "Edit", "Write",
	"Bash(gh optivem system-test compile*)",
	"Bash(gh optivem system-test run *)",
	"Bash(gh optivem system start*)",
	"Bash(gh optivem compile*)",
	"Bash(git diff*)",
	"Bash(git log*)",
	"Bash(git status*)",
	"Bash(git show *)",
	"Bash(git fetch origin blocked/*)",
	"Bash(git checkout FETCH_HEAD -- *)",
	"Bash(gh issue view *)",
}

// DeniedTools are denied on top of the allowlist: every command that sets a
// ticket's status or edits the tracker, and git commit and push.
var DeniedTools = []string{
	"Bash(gh optivem tickets *)",
	"Bash(gh optivem migrate *)",
	"Bash(gh-optivem *)",
	"Bash(gh optivem session *)",
	"Bash(gh optivem orchestrate *)",
	"Bash(gh optivem orchestrate)",
	"Bash(gh optivem implement *)",
	"Bash(gh optivem implement)",
	"Bash(gh project *)",
	"Bash(gh issue edit *)",
	"Bash(gh issue close *)",
	"Bash(gh issue reopen *)",
	"Bash(gh api *)",
	"Bash(git commit *)",
	"Bash(git push *)",
	"Bash(git push)",
	"Bash(git -C *)",
	"Bash(git -c *)",
}

// droppedEnv are the tokens the review session never gets, so no script it
// runs can write to the tracker with them.
var droppedEnv = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}

// SessionEnv is environ without the tracker tokens, with extra added.
func SessionEnv(environ, extra []string) []string {
	var out []string
	for _, kv := range append(append([]string{}, environ...), extra...) {
		name, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(droppedEnv, func(d string) bool { return strings.EqualFold(d, name) }) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// placeholder is a ${name} of a review skill.
var placeholder = regexp.MustCompile(`\$\{([A-Za-z0-9_-]+)\}`)

// fill substitutes the template's placeholders in one pass, so a value
// holding ${...} (a check's output, a test name) is never expanded again; a
// placeholder with no value is an error.
func fill(template string, params map[string]string) (string, error) {
	var missing []string
	text := placeholder.ReplaceAllStringFunc(template, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		v, ok := params[name]
		if !ok {
			if !slices.Contains(missing, name) {
				missing = append(missing, name)
			}
			return m
		}
		return v
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("unfilled placeholders: %s", strings.Join(missing, ", "))
	}
	return text, nil
}

// RenderSkill returns the review skill's prompt for the job.
func RenderSkill(r Review, job *orchestrate.Job, person string) (string, error) {
	return renderPrompt(r, job, person, r.Skill)
}

// readSkill returns the prompt asset name of skillsDir.
func readSkill(name string) (string, error) {
	data, err := fs.ReadFile(assets.FS, skillsDir+"/"+name+".md")
	if err != nil {
		return "", fmt.Errorf("no review skill %q: %w", name, err)
	}
	return string(data), nil
}

// renderPrompt joins the named prompt assets and fills in the job.
func renderPrompt(r Review, job *orchestrate.Job, person string, parts ...string) (string, error) {
	var template strings.Builder
	for _, name := range parts {
		part, err := readSkill(name)
		if err != nil {
			return "", err
		}
		template.WriteString(part)
	}
	names := job.Values[orchestrate.OutputTestNames]
	if names == "" {
		names = "(none found)"
	}
	failure := ""
	if job.Failure != "" {
		failure = "- The last check gh optivem ran on approve failed:\n\n```\n" + job.Failure + "\n```\n"
	}
	status := job.Values[valueTicketStatus]
	if status == "" {
		status = r.Held
	}
	text, err := fill(template.String(), map[string]string{
		"person":         person,
		"ticket":         job.Ticket.Ref(),
		"status":         status,
		"reason":         disabledtests.Reason(job.Ticket.ID),
		"test-names":     strings.ReplaceAll(names, ",", ", "),
		"may-change":     strings.Join(job.MayChange, ", "),
		"blocked-branch": orchestrate.BlockedBranch(job.Ticket.ID),
		"failure":        failure,
	})
	if err != nil {
		return "", fmt.Errorf("review skill %s: %w", r.Skill, err)
	}
	return text, nil
}

// ClaudeArgs are the arguments of the interactive `claude` run of a review:
// no settings file, no MCP server (none of the person's tracker
// tools), only the allowed tools (anything else refused without asking), the
// status moves denied on top, the prompt last. With no settings file, neither
// the person's own settings nor the repo's .claude/settings.json can widen the
// explicit allowlist or let a status move through (optivem/gh-optivem#477).
func ClaudeArgs(prompt string) []string {
	return append(clauderun.SettingSourcesArgs(clauderun.SettingSourcesNone),
		"--strict-mcp-config",
		"--permission-mode", "dontAsk",
		"--allowedTools="+strings.Join(AllowedTools, ","),
		"--disallowedTools="+strings.Join(DeniedTools, ","),
		prompt,
	)
}

// promptFileArgs returns ClaudeArgs's args as `claude` can take them on every
// platform: a prompt (the last argument) of several lines goes to a file in dir
// and the argument only points to it, since Windows' claude.cmd cuts the
// arguments at the first newline (optivem/gh-optivem#598). cleanup removes the
// file once claude is done.
func promptFileArgs(dir string, args []string) (out []string, cleanup func(), err error) {
	last := len(args) - 1
	arg, cleanup, err := clauderun.MaterializePrompt(dir, args[last])
	if err != nil {
		return nil, cleanup, err
	}
	return append(slices.Clone(args[:last]), arg), cleanup, nil
}

// ClaudeLauncher opens an interactive `claude` session in Dir on the
// terminal.
type ClaudeLauncher struct {
	Dir    string
	Env    []string
	Person string
	// Binary is the claude CLI ("claude" when empty).
	Binary string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

func (l *ClaudeLauncher) Open(_ context.Context, r Review, job *orchestrate.Job) error {
	prompt, err := RenderSkill(r, job, l.Person)
	if err != nil {
		return err
	}
	bin := l.Binary
	if bin == "" {
		bin = "claude"
	}
	// Not bound to ctx: an interrupt meant for Claude must not kill it; the
	// person ends the session by exiting Claude.
	args, cleanup, err := promptFileArgs(l.Dir, ClaudeArgs(prompt))
	if err != nil {
		return err
	}
	defer cleanup()
	cmd := exec.Command(bin, args...)
	cmd.Dir = l.Dir
	cmd.Env = SessionEnv(os.Environ(), l.Env)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = l.Stdin, l.Stdout, l.Stderr
	return cmd.Run()
}

// ---------------------------------------------------------------------------
// Prompter: the terminal
// ---------------------------------------------------------------------------

// TerminalPrompter asks on Out and reads one line of In.
type TerminalPrompter struct {
	in  *bufio.Reader
	out io.Writer
}

// NewTerminalPrompter reads answers from in and writes questions to out.
func NewTerminalPrompter(in io.Reader, out io.Writer) *TerminalPrompter {
	return &TerminalPrompter{in: bufio.NewReader(in), out: out}
}

func (p *TerminalPrompter) Ask(question string) (string, error) {
	fmt.Fprintf(p.out, "%s: ", question)
	line, err := p.in.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", fmt.Errorf("read the answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}
