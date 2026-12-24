package kickoff

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// AgentDispatcher runs a kickoff agent by name.
type AgentDispatcher interface {
	Run(ctx context.Context, name string, vars map[string]string) error
}

// ImplementFunc runs the ATDD flow over one created story.
type ImplementFunc func(ctx context.Context, story Created) error

// Options configures one `kickoff` invocation. Every collaborator is a field
// so tests can drive the flow without claude, gh or a terminal.
type Options struct {
	Layout Layout
	Stdin  io.Reader
	Stdout io.Writer
	// Interactive is true when Stdin is a terminal: checkpoints then ask the
	// user to approve, give feedback, or stop.
	Interactive bool
	// Reviewer answers the checkpoints instead of the terminal; nil asks there.
	Reviewer Reviewer
	// MockupsPath asks where the user's own mockups are instead of the
	// terminal; nil asks there.
	MockupsPath func() (MockupsSource, error)
	// StartedOver, when set, is called after AnswerStartOver replaced the
	// mockups.
	StartedOver func()
	// OnPhase, when set, is told which phase the run works on from now on, so
	// what it says and does can be shown there; "" is after the last phase.
	OnPhase func(Phase)

	Redo      Phase  // reopen this approval phase (and invalidate every later one)
	Approve   bool   // approve the pending phase without prompting
	Feedback  string // feedback for the pending phase's agent
	Autopilot bool   // after use case approval, run every story unattended

	Description DescriptionInput
	// Mockups is a folder or .zip file of the user's own mockups (images or
	// HTML), copied to docs/mockups before the first phase; the mockups and use
	// case diagram agents read them. Empty means none given.
	Mockups     string
	MockupsAsIs bool // use Mockups as they are: no agent runs on them
	// FromScratch, with Redo set to the mockups, replaces them instead of
	// improving them; Yes confirms the deletion without a question.
	FromScratch bool
	Yes         bool

	Agents    AgentDispatcher
	Publisher Publisher
	Implement ImplementFunc
	// Confirm asks a yes/no question and gates irreversible actions (creating
	// the stories, deleting mockups). It must not be auto-approvable. Nil
	// (tests) creates the stories, never deletes, and asks nothing about the
	// user's own mockups.
	Confirm func(prompt string) (bool, error)

	// Commits commits each step once the user approved it; nil commits nothing.
	Commits Committer
	// NoCommit records the approvals of this run but leaves the files for the
	// user to commit.
	NoCommit bool

	User string // recorded as the approver
	Now  func() time.Time

	in *bufio.Reader
}

// Run resumes the flow at the next incomplete phase. Each approval phase ends
// at a checkpoint: with a terminal the user answers there, otherwise the
// command stops and says what to review; either way re-running continues.
func Run(ctx context.Context, o Options) error {
	o = withRunDefaults(o)
	if o.NoCommit && o.Autopilot {
		return errors.New("--no-commit can't be used with --autopilot: building the stories commits and pushes every changed file; approve with --no-commit first, commit the files yourself, then run --autopilot")
	}
	if err := checkMockupFlags(o); err != nil {
		return err
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return err
	}
	pendingFeedback := o.Feedback
	approveBudget := o.Approve
	forceRegenerate, stop, err := prepareRun(o, prog)
	if err != nil || stop {
		return err
	}
	askMockups := o.Mockups == "" && !o.FromScratch // starting over has asked already

	probes := Probes{
		StoriesCreated: storiesCreatedProbe(ctx, o),
	}

	described := false // this run wrote the description the user gave it
	for step := 0; step < 64; step++ {
		st, err := Detect(o.Layout, prog, Probes{
			// Stories are only probed once the earlier phases are done, so an
			// unconfigured tracker does not block the early phases.
			StoriesCreated: func() (bool, error) { return false, nil },
		})
		if err != nil {
			return err
		}
		o.at(st.Next)
		done, err := resolveStoriesPhase(probes, &st)
		if err != nil {
			return err
		}
		if done {
			o.at("")
		}
		if done || st.Next == PhaseStories {
			if err := checkUncommitted(o); err != nil {
				return err
			}
		}
		if done {
			return finish(ctx, o, st)
		}
		stop := false
		if st.Next == PhaseDescription {
			described = true
		} else {
			o.at(PhaseDescription)
			stop, err = approveDescription(ctx, o, prog, described, &approveBudget)
			described = false // a later edit is not the text they gave
			if err == nil && !stop {
				o.at(st.Next)
			}
		}
		if err == nil && !stop && askMockups && st.Next == PhaseMockup && !st.Status(PhaseMockup).Generated {
			askMockups = false
			if stop, err = offerOwnMockups(o, prog); err == nil && !stop {
				continue // the answer may have made the mockups ready for approval
			}
		}
		if err == nil && !stop {
			stop, err = runNextPhase(ctx, o, prog, st, &pendingFeedback, &approveBudget, &forceRegenerate, &askMockups)
		}
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
	return errors.New("kickoff did not converge after 64 steps: this is a bug")
}

// at tells OnPhase that the run works on ph from now on.
func (o Options) at(ph Phase) {
	if o.OnPhase != nil {
		o.OnPhase(ph)
	}
}

// withRunDefaults fills in the clock, stdin and the buffered reader Run uses.
func withRunDefaults(o Options) Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Stdin == nil {
		o.Stdin = strings.NewReader("")
	}
	o.in = bufio.NewReader(o.Stdin)
	return o
}

// prepareRun applies --mockups, --redo and --from-scratch before the first
// phase. It returns the phase --redo reopened, and stop=true when the user
// decided against starting over.
func prepareRun(o Options, prog *Progress) (force Phase, stop bool, err error) {
	if o.FromScratch {
		stop, err = startOver(o, prog)
		return "", stop, err
	}
	placed, err := captureMockups(o.Layout, o.Mockups)
	if err != nil {
		return "", false, err
	}
	if placed {
		err = recordPlaced(o.Layout, prog, o.MockupsAsIs)
	} else {
		err = useAsIs(o.Layout, prog, o.MockupsAsIs)
	}
	if err != nil {
		return "", false, err
	}
	force, err = reopenPhase(o, prog)
	return force, false, err
}

// reopenPhase applies --redo: it invalidates the phase (and every later one)
// and returns the phase whose output must be regenerated.
func reopenPhase(o Options, prog *Progress) (Phase, error) {
	if o.Redo == "" {
		return "", nil
	}
	o.at(o.Redo)
	prog.Invalidate(o.Redo)
	if err := prog.Save(o.Layout); err != nil {
		return "", err
	}
	fmt.Fprintf(o.Stdout, "Reopened %s; later approvals need to be given again.\n", o.Redo)
	return o.Redo, nil
}

func storiesCreatedProbe(ctx context.Context, o Options) func() (bool, error) {
	return func() (bool, error) {
		if o.Publisher == nil {
			return false, errors.New("no tracker configured to check created stories")
		}
		existing, err := o.Publisher.Existing(ctx)
		return len(existing) > 0, err
	}
}

// resolveStoriesPhase probes the tracker once every earlier phase is done. It
// returns done=true (and marks the stories phase done) when the stories exist;
// otherwise it points st at the stories phase.
func resolveStoriesPhase(probes Probes, st *State) (bool, error) {
	if st.Next != "" && st.Next != PhaseStories {
		return false, nil
	}
	created, err := probes.StoriesCreated()
	if err != nil {
		return false, err
	}
	if created {
		st.Statuses[len(st.Statuses)-1].Done = true
		return true, nil
	}
	st.Next = PhaseStories
	return false, nil
}

// runNextPhase runs st.Next. It returns stop=true when the command should end
// for the user to review.
func runNextPhase(ctx context.Context, o Options, prog *Progress, st State, feedback *string, approveBudget *bool, force *Phase, askMockups *bool) (bool, error) {
	switch st.Next {
	case PhaseDescription:
		return false, runDescription(o)
	case PhaseMockup, PhaseDiagram, PhaseUseCases:
		return runApprovalPhase(ctx, o, prog, st, feedback, approveBudget, force, askMockups)
	case PhaseStories:
		return false, runStories(ctx, o)
	}
	return false, nil
}

func finish(ctx context.Context, o Options, st State) error {
	fmt.Fprint(o.Stdout, st.Describe())
	if !o.Autopilot {
		fmt.Fprintln(o.Stdout, "All kickoff phases are done. Build the stories one at a time with `gh optivem implement <issue>` (attended), or re-run with --autopilot.")
		return nil
	}
	return RunAutopilot(ctx, o)
}

func runDescription(o Options) error {
	in := o.Description
	if in.Text == "" && in.File == "" && in.Prompt == nil && o.Interactive {
		in.Prompt = func() (string, error) { return PromptDescription(o.Stdin, o.Stdout) }
	}
	if err := CaptureDescription(o.Layout, in); err != nil {
		return err
	}
	fmt.Fprintf(o.Stdout, "Wrote %s.\n", ProductFile)
	return nil
}

func agentFor(ph Phase) string {
	switch ph {
	case PhaseMockup:
		return AgentPrototyper
	case PhaseDiagram:
		return AgentDiagramWriter
	}
	return AgentUseCaseWriter
}

func agentVars(l Layout, feedback string) map[string]string {
	if strings.TrimSpace(feedback) == "" {
		feedback = noFeedback
	}
	return map[string]string{
		"description-path":   ProductFile,
		"diagram-path":       l.DiagramFile(),
		"use-cases-dir":      l.UseCasesRel(),
		"stories-dir":        StoriesDraft,
		"mockups-dir":        mockupsVar(l),
		"mockups-output-dir": MockupsDir,
		"replies-path":       MockupReplies,
		"feedback":           feedback,
		"use-cases-to-write": "Write one file per use case in the diagram.",
		"use-cases-rule":     "The set of use cases is exactly the set in the approved diagram: do not add, drop or rename one.",
		"stories-scope":      "Cover every use case in the folder.",
	}
}

func reviewHint(l Layout, ph Phase) string {
	switch ph {
	case PhaseDescription:
		return "Review your description in " + ProductFile + "."
	case PhaseMockup:
		if _, err := os.Stat(l.Abs(MockupsDir + "/index.html")); err != nil { // the user's own need not have one
			return "Review the mockups in " + MockupsDir + "/."
		}
		return "Open " + MockupsDir + "/index.html in a browser and click through the mockups."
	case PhaseDiagram:
		return "Review " + l.DiagramFile() + ": the screen-to-use-case table, the use case diagram and the external systems."
	}
	return "Review the narratives in " + l.UseCasesRel() + "/ and their UC-NNN.M criteria."
}

// runApprovalPhase generates the phase output when needed, then reaches the
// checkpoint. It returns stop=true when the command should end for the user
// to review. Starting the mockups again there sets askMockups to false: the
// user was asked about their own mockups already.
func runApprovalPhase(ctx context.Context, o Options, prog *Progress, st State, feedback *string, approveBudget *bool, force *Phase, askMockups *bool) (bool, error) {
	ph := st.Next
	if err := generatePhase(ctx, o, prog, ph, st.Status(ph), feedback, force); err != nil {
		return false, err
	}
	if err := refuseMissingMockups(o, prog, st.Status(ph)); err != nil {
		return false, err
	}

	problem := "" // why the last answer did nothing
	for {
		fmt.Fprintf(o.Stdout, "\n%s\n", reviewHint(o.Layout, ph))
		shown, err := showFilesToApprove(o, ph)
		if err != nil {
			return false, err
		}
		if err := sayCommentsGo(o, ph); err != nil {
			return false, err
		}
		fmt.Fprintln(o.Stdout)
		switch {
		case *approveBudget:
			*approveBudget = false
			return false, approve(o, prog, ph)
		case !o.canAsk():
			fmt.Fprintf(o.Stdout, "Review it, then run `gh optivem kickoff --approve` to approve %s, or `gh optivem kickoff --feedback \"...\"` to change it.\n", ph)
			return true, checkpointYield(o, ph)
		}
		var unfinished []string
		if o.Reviewer != nil && o.commitsOnApproval() {
			if unfinished, err = unfinishedFiles(o, ph); err != nil {
				return false, err
			}
		}
		reply, err := askReview(ctx, o, Review{Phase: ph, Files: shown, Unfinished: unfinished, Problem: problem})
		if err != nil {
			return false, err
		}
		problem = ""
		switch reply.Answer {
		case AnswerCommitAndStop:
			if problem = commitUnfinished(o, ph, unfinished); problem == "" {
				return true, checkpointYield(o, ph)
			}
			continue
		case AnswerStop:
			fmt.Fprintln(o.Stdout, "Stopped. Re-run `gh optivem kickoff` to continue.")
			return true, checkpointYield(o, ph)
		case AnswerApprove:
			if ok, err := stillListed(o, ph, shown); err != nil {
				return false, err
			} else if ok {
				return false, approve(o, prog, ph)
			}
			continue
		case AnswerStartOver:
			if done, err := startOverHere(o, prog); err != nil {
				return false, err
			} else if done {
				*askMockups = false
				return false, nil
			}
			o.at(ph) // back from the mockups
			continue
		}
		sayAgentRuns(o, agentFor(ph), reply.Feedback)
		if err := runPhaseAgent(ctx, o, prog, ph, reply.Feedback); err != nil {
			return false, err
		}
	}
}

// refuseMissingMockups stops at approved mockups that are no longer there:
// there is nothing to review or approve.
func refuseMissingMockups(o Options, prog *Progress, status PhaseStatus) error {
	if _, approved := prog.Approvals[string(PhaseMockup)]; status.Phase != PhaseMockup || !approved {
		return nil
	}
	has, err := HasMockups(o.Layout)
	if err != nil || has {
		return err
	}
	return errors.New(status.Detail)
}

// sayCommentsGo says before the approval of the mockups that it removes the
// comments on them, also where they are not shown (without --ui).
func sayCommentsGo(o Options, ph Phase) error {
	if ph != PhaseMockup {
		return nil
	}
	exists, err := fileExists(o.Layout.Abs(MockupComments))
	if err == nil && exists {
		fmt.Fprintf(o.Stdout, "Approving also removes the comments on the mockups (%s).\n", MockupComments)
	}
	return err
}

// checkpointYield is what a stop at a checkpoint returns: nothing for an
// attended run, but under --autopilot nobody is there to approve, so the run
// ends needs-approval (the headless result contract) instead of looking done.
func checkpointYield(o Options, ph Phase) error {
	if !o.Autopilot {
		return nil
	}
	next := " Then run `gh optivem kickoff --approve`, or give `--feedback`."
	if ph == PhaseDescription { // no agent writes it, so there is no feedback to give
		next = " Edit it if needed, then run `gh optivem kickoff --approve`."
	}
	return &NeedsApprovalError{Gate: string(ph), Question: reviewHint(o.Layout, ph) + next}
}

// generatePhase runs the phase agent when the output is missing, was reopened,
// or has pending feedback; otherwise it reports the phase's status detail.
func generatePhase(ctx context.Context, o Options, prog *Progress, ph Phase, status PhaseStatus, feedback *string, force *Phase) error {
	regenerate := !status.Generated || *force == ph || *feedback != ""
	if !regenerate {
		if status.Detail != "" {
			fmt.Fprintf(o.Stdout, "%s: %s\n", ph, status.Detail)
		}
		return nil
	}
	if ph == PhaseUseCases {
		if err := prepareSampleUseCases(o.Layout); err != nil {
			return err
		}
	}
	run := runPhaseAgent
	if slices.Contains(prog.Outdated, ph) {
		run = regenerateOutdated
	}
	sayAgentRuns(o, agentFor(ph), *feedback)
	if err := run(ctx, o, prog, ph, *feedback); err != nil {
		return err
	}
	*feedback = ""
	*force = ""
	return nil
}

// regenerateOutdated runs the phase's agent again on the mockups that replaced
// the ones its output was made from, and names every file it left as it was.
func regenerateOutdated(ctx context.Context, o Options, prog *Progress, ph Phase, feedback string) error {
	before, err := outputContents(o.Layout, ph)
	if err != nil {
		return err
	}
	name, _ := phaseSubject(ph)
	fmt.Fprintf(o.Stdout, "It writes %s again, because the mockups were replaced.\n", name)
	note := "The mockups were replaced. The existing " + strings.TrimPrefix(name, "the ") + " came from the old mockups: write all of it again from the current ones and keep nothing that only the old mockups showed."
	if ph == PhaseUseCases {
		note += " Delete each UC-NNN-<slug>.md file of a use case that is no longer in the diagram."
	}
	if err := runPhaseAgent(ctx, o, prog, ph, strings.TrimSpace(note+"\n\n"+feedback)); err != nil {
		return err
	}
	after, err := outputContents(o.Layout, ph)
	if err != nil {
		return err
	}
	var kept []string
	for f, text := range before {
		if now, ok := after[f]; ok && now == text {
			kept = append(kept, f)
		}
	}
	if len(kept) > 0 {
		slices.Sort(kept)
		fmt.Fprintf(o.Stdout, "Still as they were with the old mockups, check that they fit the new ones: %s\n", strings.Join(kept, ", "))
	}
	prog.Outdated = slices.DeleteFunc(prog.Outdated, func(p Phase) bool { return p == ph })
	return prog.Save(o.Layout)
}

// outputContents reads the files the diagram or use cases phase wrote, by
// repo-relative path.
func outputContents(l Layout, ph Phase) (map[string]string, error) {
	files := []string{l.Abs(l.DiagramFile())}
	if ph == PhaseUseCases {
		var err error
		if files, err = narrativeFiles(l); err != nil {
			return nil, err
		}
	}
	out := map[string]string{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(l.Root, f)
		if err != nil {
			return nil, err
		}
		out[filepath.ToSlash(rel)] = string(data)
	}
	return out, nil
}

// runPhaseAgent runs the phase's agent with feedback and, for use cases,
// validates the narratives it wrote.
func runPhaseAgent(ctx context.Context, o Options, prog *Progress, ph Phase, feedback string) error {
	if err := o.Agents.Run(withNotices(ctx, o.Stdout), agentFor(ph), agentVars(o.Layout, feedback)); err != nil {
		return err
	}
	if ph == PhaseMockup && !prog.MockupGenerated {
		prog.MockupGenerated = true
		if err := prog.Save(o.Layout); err != nil {
			return err
		}
	}
	if ph == PhaseUseCases {
		return ValidateNarratives(o.Layout)
	}
	return nil
}

// sayAgentRuns says which agent starts, with the feedback it gets.
func sayAgentRuns(o Options, agent, feedback string) {
	if feedback == "" {
		fmt.Fprintf(o.Stdout, "Running the %s agent ...\n", agent)
		return
	}
	fmt.Fprintf(o.Stdout, "Running the %s agent with your feedback: %s\n", agent, feedback)
}

// readAnswer reads one trimmed line from the user.
func readAnswer(o Options) (string, error) {
	line, err := o.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}

var errNoApprover = errors.New("cannot record an approval: no approver identity (set git config user.name)")

func approve(o Options, prog *Progress, ph Phase) error {
	if o.User == "" {
		return errNoApprover
	}
	if o.commitsOnApproval() {
		if err := refuseIgnored(o, ph); err != nil {
			return fmt.Errorf("%s is not approved: %w", ph, err)
		}
	}
	if err := prog.Approve(o.Layout, ph, o.User, o.Now()); err != nil {
		return err
	}
	undo := func() error { return nil }
	if ph == PhaseMockup {
		var err error
		if undo, err = removeApprovedComments(o.Layout); err != nil {
			return err
		}
	}
	if err := prog.Save(o.Layout); err != nil {
		return errors.Join(err, undo())
	}
	fmt.Fprintf(o.Stdout, "Approved %s (recorded in %s).\n", ph, ProgressFile)
	return commitPhase(o, ph)
}

func runStories(ctx context.Context, o Options) error {
	if o.Publisher == nil {
		return errors.New("no tracker configured: cannot create stories")
	}
	drafts, err := LoadStoryDrafts(o.Layout)
	if err != nil {
		var noDrafts = strings.HasPrefix(err.Error(), "no story drafts")
		if !noDrafts {
			return &StoryDraftsError{err}
		}
		fmt.Fprintf(o.Stdout, "Running the %s agent ...\n", AgentStoryWriter)
		if err := o.Agents.Run(ctx, AgentStoryWriter, agentVars(o.Layout, "")); err != nil {
			return err
		}
		drafts, err = LoadStoryDrafts(o.Layout)
		if err != nil {
			return &StoryDraftsError{err}
		}
	}
	fmt.Fprintf(o.Stdout, "\n%d stories ready to create, in build order:\n", len(drafts))
	for i, d := range drafts {
		fmt.Fprintf(o.Stdout, "  %d. %s (covers %s)\n", i+1, d.Title, strings.Join(d.Covers, ", "))
	}
	if o.Confirm != nil {
		ok, err := o.Confirm(CreateStoriesQuestion)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("story creation declined; the drafts stay in " + StoriesDraft + " and `gh optivem kickoff` resumes here")
		}
	}
	created, err := o.Publisher.Publish(ctx, drafts)
	for _, c := range created {
		fmt.Fprintf(o.Stdout, "Created %s %s\n", c.ID, c.Title)
	}
	if err != nil {
		return err
	}
	return os.RemoveAll(o.Layout.Abs(StoriesDraft))
}

// RunAutopilot runs the ATDD flow over every open kickoff story in build
// order, stopping at the first failure.
func RunAutopilot(ctx context.Context, o Options) error {
	if o.Implement == nil || o.Publisher == nil {
		return errors.New("autopilot needs a tracker and the implement runner")
	}
	open, err := o.Publisher.Open(ctx)
	if err != nil {
		return err
	}
	if len(open) == 0 {
		fmt.Fprintln(o.Stdout, "Autopilot: every kickoff story is already done.")
		return nil
	}
	for i, s := range open {
		fmt.Fprintf(o.Stdout, "\nAutopilot %d/%d: %s %s\n", i+1, len(open), s.ID, s.Title)
		if err := o.Implement(ctx, s); err != nil {
			return fmt.Errorf("autopilot stopped at story %s (%s): %w; fix it, then re-run `gh optivem kickoff --autopilot` to continue with the remaining stories", s.ID, s.Title, err)
		}
	}
	fmt.Fprintln(o.Stdout, "\nAutopilot finished: every kickoff story ran.")
	return nil
}

// RunPhase runs exactly one phase, with no checkpoint loop and no approval. It
// backs the hidden `kickoff phase <name>` subcommands used by tests and for
// debugging; users go through Run.
func RunPhase(ctx context.Context, o Options, ph Phase) error {
	if o.Stdin == nil {
		o.Stdin = strings.NewReader("")
	}
	if err := CaptureMockups(o.Layout, o.Mockups); err != nil {
		return err
	}
	switch ph {
	case PhaseDescription:
		return runDescription(o)
	case PhaseMockup, PhaseDiagram, PhaseUseCases:
		if ph == PhaseUseCases {
			if err := prepareSampleUseCases(o.Layout); err != nil {
				return err
			}
		}
		if err := o.Agents.Run(ctx, agentFor(ph), agentVars(o.Layout, o.Feedback)); err != nil {
			return err
		}
		if ph == PhaseUseCases {
			return ValidateNarratives(o.Layout)
		}
		return nil
	case PhaseStories:
		return runStories(ctx, o)
	}
	return fmt.Errorf("unknown phase %q", ph)
}
