package kickoff

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// AgentDispatcher runs a kickoff agent by name.
type AgentDispatcher interface {
	Run(ctx context.Context, name string, vars map[string]string) error
}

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
	// AskExisting asks StartQuestion instead of the terminal: whether the system
	// exists already, or the user stops; nil asks there.
	AskExisting func() (existing, stop bool, err error)
	// CompleteDraft asks for what the code of an existing system can't tell about
	// it, instead of the terminal, and returns the whole description; nil asks
	// there.
	CompleteDraft func(draft Description) (_ Description, stop bool, err error)
	// StartedOver, when set, is called after AnswerStartOver replaced the
	// prototype.
	StartedOver func()
	// Finished, when set, is asked when every step is approved, instead of
	// ending the run: AnswerStop ends it, and AnswerReopen, AnswerStartOver and
	// AnswerRedoEverything go back.
	Finished func(ctx context.Context) (Reply, error)
	// UseCasePage, when set, runs the steps of a use case on the review page
	// instead of in the terminal, and reports whether all are approved.
	UseCasePage func(ctx context.Context, o Options, run UseCaseRun) (bool, error)
	// OnPhase, when set, is told which phase the run works on from now on, so
	// what it says and does can be shown there; "" is after the last phase.
	OnPhase func(Phase)

	Redo     Phase  // reopen this approval phase (and invalidate every later one)
	Approve  bool   // approve the pending phase without prompting
	Feedback string // feedback for the pending phase's agent

	// ExistingSystem answers StartQuestion without asking it; nil asks.
	ExistingSystem *bool
	// Code is where the code of an existing system is.
	Code []CodeFolder

	Description DescriptionInput
	// ProductName is what the question about the product name is filled in with.
	ProductName string
	// Mockups is a folder or .zip file of the user's own mockups (images or
	// HTML), copied to docs/prototype before the first phase; giving them chooses the full prototype. Empty means none given.
	Mockups     string
	MockupsAsIs bool // use Mockups as they are: no agent runs on them
	// MockupsAsked says that the user was asked about their own mockups already.
	MockupsAsked bool
	// FromScratch, with Redo set to the prototype, replaces them instead of
	// improving them; Yes confirms the deletion without a question.
	FromScratch bool
	Yes         bool

	Agents AgentDispatcher
	// Publisher is the project's tracker, for the stories of a use case.
	// Kickoff itself creates none.
	Publisher Publisher
	// NextVersion starts the next version of the use case with its new stories.
	NextVersion bool
	// FileURL is the web address of a file of the project, by its repo-relative
	// path; the epic of a version links to its use case with it.
	FileURL func(rel string) (string, error)
	// Ticket shows the progress on a ticket; nil shows it nowhere.
	Ticket *ProgressTicket
	// Confirm asks a yes/no question and gates irreversible actions (creating
	// the stories of a use case, deleting prototype). It must not be
	// auto-approvable. Nil (tests) creates the stories, never deletes, and asks
	// nothing about the user's own mockups.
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
	if err := checkMockupFlags(o); err != nil {
		return err
	}
	if err := putBackLeftOver(o); err != nil {
		return err
	}
	if err := putBackUseCases(o); err != nil {
		return err
	}
	prog, err := loadUseCaseProgress(o)
	if err != nil {
		return err
	}
	pendingFeedback := stepFeedback{o.Feedback, o.Redo}
	approveBudget := o.Approve
	if stop, err := chooseStart(o, prog); err != nil || stop {
		return err
	}
	o = o.readingCode(prog)
	forceRegenerate, stop, err := prepareRun(o, prog)
	if err != nil || stop {
		return err
	}
	askMockups := o.Mockups == "" && !o.FromScratch && !o.MockupsAsked // starting over has asked already

	closeDoneVersions(ctx, o)
	described := false // this run wrote the description the user gave it
	for step := 0; step < 64; step++ {
		st, err := Detect(o.Layout, prog)
		if err != nil {
			return err
		}
		o.at(st.Next)
		stop := false
		reopened := prog.DescriptionReopened && st.Status(PhaseDescription).Generated
		if st.Next == PhaseDescription && !reopened {
			described = true
		} else {
			o.at(PhaseDescription)
			stop, err = approveDescription(ctx, o, prog, described, &approveBudget)
			described = false // a later edit is not the text they gave
			if err == nil && !stop {
				if reopened { // approved now, so another step is next
					continue
				}
				o.at(st.Next)
			}
		}
		// Without somebody to ask, kickoff is complete without a full prototype:
		// decided before the ticket is shown, so it isn't reopened for a question
		// nobody gets.
		ask := st.Next == PhasePrototype && prog.FullPrototype == nil
		if ask && (!o.canAsk() || o.Confirm == nil) {
			st.Next, ask = "", false
		}
		if err == nil && !stop && st.Next != "" {
			o.showProgress(ctx, prog, st.Next, st.Status(st.Next).Generated)
		}
		if err == nil && !stop && ask {
			if err = askFullPrototype(o, prog); err == nil {
				continue
			}
		}
		if err == nil && !stop && askMockups && st.Next == PhasePrototype && !st.Status(PhasePrototype).Generated {
			askMockups = false
			if stop, err = offerOwnMockups(o, prog); err == nil && !stop {
				continue // the mockups are there now
			}
		}
		if err == nil && !stop {
			switch st.Next {
			case "":
				if pendingFeedback.text != "" {
					return errors.New("kickoff is done, so no step takes the --feedback: use `gh optivem kickoff --redo use-case-diagram --feedback \"...\"` for the diagram, or `gh optivem use-case narrative UC-NNN --feedback \"...\"` for a use case")
				}
				o.showProgress(ctx, prog, "", false)
				if err = finish(o, prog, st); err != nil || o.Finished == nil {
					return err
				}
				step = 0 // the user answered, so this is no endless loop
				stop, err = askFinished(ctx, o, prog, &pendingFeedback, &forceRegenerate, &askMockups)
			case PhaseDescription:
				stop, err = runDescription(ctx, o, prog)
			default:
				stop, err = runApprovalPhase(ctx, o, prog, st, &pendingFeedback, &approveBudget, &forceRegenerate, &askMockups)
			}
		}
		if err != nil {
			return err
		}
		if stop {
			if f := pendingFeedback; f.phase != "" && f.text != "" {
				fmt.Fprintf(o.Stdout, "Your feedback on the %s was not used, because an earlier step needs approval first. Give it again after that: %s\n", f.phase, f.text)
			}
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

// FullPrototypeQuestion comes after the approval of the use case diagram.
const FullPrototypeQuestion = "Make a full prototype of every screen? It is optional, for example to show a client the whole product early."

// askFullPrototype asks whether to make the prototype, and records the answer.
func askFullPrototype(o Options, prog *Progress) error {
	yes, err := o.Confirm(FullPrototypeQuestion)
	if err != nil {
		return err
	}
	if err := prog.chooseFullPrototype(o.Layout, yes); err != nil || yes {
		return err
	}
	fmt.Fprintf(o.Stdout, "The full prototype is left out. %s\n", addPrototype)
	return commitLeftOut(o)
}

const addPrototype = "To make one later: `gh optivem kickoff --redo prototype`."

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
	if o.Mockups != "" { // giving them is choosing a prototype
		if err := prog.chooseFullPrototype(o.Layout, true); err != nil {
			return "", false, err
		}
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
	if o.Redo == PhasePrototype {
		full := true
		prog.FullPrototype = &full
		if err := prog.markOldPrototype(o.Layout); err != nil {
			return "", err
		}
	}
	if err := prog.Save(o.Layout); err != nil {
		return "", err
	}
	later := ""
	if len(laterApprovalPhases(o.Redo)) > 0 {
		later = "; later approvals need to be given again"
	}
	fmt.Fprintf(o.Stdout, "Reopened %s%s.\n", o.Redo, later)
	return o.Redo, nil
}

// finish ends the flow: it names what is left to commit and the use case to go
// on with.
func finish(o Options, prog *Progress, st State) error {
	if err := sayUncommitted(o, prog); err != nil {
		return err
	}
	next, err := NextStep(o.Layout, prog)
	if err != nil {
		return err
	}
	optional := ""
	if prog.FullPrototype == nil {
		optional = "A full prototype is optional. " + addPrototype + "\n"
	}
	fmt.Fprintf(o.Stdout, "%s%sKickoff is done. %s\n    %s\n", st.Describe(), optional, next.Text, next.Command)
	return nil
}

func runDescription(ctx context.Context, o Options, prog *Progress) (stop bool, err error) {
	in := o.Description
	if prog.existing() && in.Text == "" && in.File == "" {
		if _, there, err := readDescription(o.Layout); err != nil {
			return false, err
		} else if !there {
			if stop, err := draftDescription(ctx, o); err != nil || stop {
				return stop, err
			}
			return false, descriptionWritten(o)
		}
	}
	if in.Text == "" && in.File == "" && in.Prompt == nil && o.Interactive {
		in.Prompt = func() (string, error) { return PromptDescription(o.in, o.Stdout, o.ProductName) }
	}
	if err := CaptureDescription(o.Layout, in); err != nil {
		return false, err
	}
	return false, descriptionWritten(o)
}

// descriptionWritten says so, and removes a draft of it.
func descriptionWritten(o Options) error {
	fmt.Fprintf(o.Stdout, "Wrote %s.\n", ProductFile)
	return removeFile(o.Layout, DescriptionDraft)
}

func agentFor(ph Phase) string {
	switch ph {
	case PhaseContext:
		return AgentContextWriter
	case PhasePrototype:
		return AgentPrototyper
	}
	return AgentDiagramWriter
}

func agentVars(l Layout, feedback string) map[string]string {
	if strings.TrimSpace(feedback) == "" {
		feedback = noFeedback
	}
	return map[string]string{
		"description-path":     ProductFile,
		"context-path":         l.ContextFile(),
		"diagram-path":         l.DiagramFile(),
		"use-cases-dir":        l.UseCasesRel(),
		"prototype-dir":        prototypeVar(l),
		"prototype-output-dir": PrototypeDir,
		"prototype-scope":      wholePrototype,
		"replies-path":         AgentReplies,
		"draft-path":           DescriptionDraft,
		fromCodeVar:            "",
		"feedback":             feedback,
	}
}

func reviewHint(l Layout, ph Phase) string {
	switch ph {
	case PhaseDescription:
		return "Review your description in " + ProductFile + "."
	case PhaseContext:
		return "Review " + l.ContextFile() + ": the users, the external systems and the diagram of them around the system. The next steps use only these."
	case PhasePrototype:
		if _, err := os.Stat(l.Abs(PrototypeDir + "/index.html")); err != nil { // the user's own need not have one
			return "Review the prototype in " + PrototypeDir + "/."
		}
		return "Open " + PrototypeDir + "/index.html in a browser and click through the prototype. It is a throwaway prototype to agree on the screens, not the start of the product."
	}
	return "Review " + l.DiagramFile() + ": the list of use cases, and the diagram of each area drawn from it."
}

// runApprovalPhase generates the phase output when needed, then reaches the
// checkpoint. It returns stop=true when the command should end for the user
// to review. Starting the prototype again there sets askMockups to false: the
// user was asked about their own mockups already.
func runApprovalPhase(ctx context.Context, o Options, prog *Progress, st State, feedback *stepFeedback, approveBudget *bool, force *Phase, askMockups *bool) (bool, error) {
	ph := st.Next
	if err := restoreRoutes(ctx, o, prog, st.Status(ph), feedback.of(ph) != "" || *force == ph, *approveBudget); err != nil {
		return false, err
	}
	if err := generatePhase(ctx, o, prog, ph, st.Status(ph), feedback, force); err != nil {
		return false, err
	}
	if err := refuseMissingPrototype(o, prog, st.Status(ph)); err != nil {
		return false, err
	}
	if err := recognizeFirst(ctx, o, prog, ph); err != nil {
		return false, err
	}

	problem := "" // why the last answer did nothing, or what changed the files
	for {
		note, err := drawFromLists(o, ph)
		if err != nil {
			return false, err
		}
		if problem == "" {
			problem = note
		}
		o.showProgress(ctx, prog, ph, true)
		fmt.Fprintf(o.Stdout, "\n%s\n", reviewHint(o.Layout, ph))
		if err := sayWrittenUseCases(o, ph); err != nil {
			return false, err
		}
		sayExistingUseCases(o, prog, ph)
		if err := sayRouteProblems(o, ph); err != nil {
			return false, err
		}
		if err := sayContextCheck(o, ph); err != nil {
			return false, err
		}
		shown, err := showFilesToApprove(o, ph)
		if err != nil {
			return false, err
		}
		if err := sayChatGoes(o, ph); err != nil {
			return false, err
		}
		fmt.Fprintln(o.Stdout)
		switch {
		case *approveBudget:
			*approveBudget = false
			return false, approve(o, prog, ph)
		case !o.canAsk():
			fmt.Fprintf(o.Stdout, "Review it, then run `gh optivem kickoff --approve` to approve %s, or `gh optivem kickoff --feedback \"...\"` to change it.\n", ph)
			return true, nil
		}
		var unfinished []string
		if o.Reviewer != nil && o.commitsOnApproval() {
			if unfinished, err = unfinishedFiles(o, ph); err != nil {
				return false, err
			}
		}
		again := false
		if ph == PhasePrototype {
			if again, err = CanRecognize(o.Layout); err != nil {
				return false, err
			}
		}
		reply, err := askReview(ctx, o, Review{Phase: ph, Files: shown, Unfinished: unfinished, Recognize: again, Problem: problem})
		if err != nil {
			return false, err
		}
		problem = ""
		switch reply.Answer {
		case AnswerCommitAndStop:
			if problem = commitUnfinished(o, ph, unfinished); problem == "" {
				return true, nil
			}
			continue
		case AnswerStop:
			fmt.Fprintln(o.Stdout, "Stopped. Re-run `gh optivem kickoff` to continue.")
			return true, nil
		case AnswerApprove:
			if _, err := drawFromLists(o, ph); err != nil {
				return false, err
			}
			if blocks, err := contextBlocks(o.Layout, ph); err != nil {
				return false, err
			} else if blocks != "" {
				problem = "Nothing is approved yet: " + blocks
				fmt.Fprintln(o.Stdout, problem)
				continue
			}
			if ok, err := stillListed(o, ph, shown); err != nil {
				return false, err
			} else if ok {
				return false, approve(o, prog, ph)
			}
			continue
		case AnswerRecognize:
			if err := recognize(ctx, o, prog); err != nil {
				return false, err
			}
			continue
		case AnswerStartOver, AnswerReopen, AnswerRedoEverything:
			if done, err := goBack(o, prog, reply, feedback, force, askMockups); err != nil || done {
				return false, err
			}
			o.at(ph) // back from the questions
			continue
		}
		sayAgentRuns(o, agentFor(ph), reply.Feedback)
		if err := runPhaseAgent(ctx, o, prog, ph, reply.Feedback); err != nil {
			return false, err
		}
	}
}

// refuseMissingPrototype stops at an approved prototype that is no longer there:
// there is nothing to review or approve.
func refuseMissingPrototype(o Options, prog *Progress, status PhaseStatus) error {
	if _, approved := prog.Approvals[string(PhasePrototype)]; status.Phase != PhasePrototype || !approved {
		return nil
	}
	has, err := HasPrototype(o.Layout)
	if err != nil || has {
		return err
	}
	return errors.New(status.Detail)
}

// sayChatGoes says before an approval that it removes the chat about the step,
// also where they are not shown (in the terminal).
func sayChatGoes(o Options, ph Phase) error {
	if ph == PhaseDescription {
		return nil
	}
	data, rest, err := chatWithout(o.Layout, ph)
	if err == nil && !bytes.Equal(data, rest) {
		fmt.Fprintf(o.Stdout, "Approving also removes the messages to the agent and its replies (%s).\n", ChatFile)
	}
	return err
}

// generatePhase runs the phase agent when the output is missing, was reopened,
// or has pending feedback; otherwise it reports the phase's status detail.
func generatePhase(ctx context.Context, o Options, prog *Progress, ph Phase, status PhaseStatus, feedback *stepFeedback, force *Phase) error {
	text := feedback.of(ph)
	regenerate := !status.Generated || *force == ph || text != ""
	if !regenerate {
		if status.Detail != "" {
			fmt.Fprintf(o.Stdout, "%s: %s\n", ph, status.Detail)
		}
		return nil
	}
	sayAgentRuns(o, agentFor(ph), text)
	if err := runPhaseAgent(ctx, o, prog, ph, text); err != nil {
		return err
	}
	if text != "" {
		*feedback = stepFeedback{}
	}
	if *force == ph {
		*force = ""
	}
	return nil
}

// keepNumbers goes to the diagram's agent: approvals of use cases are kept by
// their number.
const keepNumbers = "A use case that is still in the diagram keeps its UC-NNN number, and a new one gets a number that was never used."

// runPhaseAgent runs the phase's agent with feedback.
func runPhaseAgent(ctx context.Context, o Options, prog *Progress, ph Phase, feedback string) error {
	if ph != PhaseDiagram || !prog.UseCasesToDraft { // the agent completes that one, with what it holds
		if _, err := drawFromLists(o, ph); err != nil { // says what a change by hand becomes
			return err
		}
	}
	o.showProgress(ctx, prog, ph, false)
	if ph != PhasePrototype { // its agent writes a list that has to be right
		problems, err := listProblems(o.Layout, ph)
		if err != nil {
			return err
		}
		feedback = strings.TrimSpace(feedback + problems)
	}
	if ph == PhaseDiagram && !strings.Contains(feedback, keepNumbers) {
		written, err := WrittenUseCases(o.Layout)
		if err != nil {
			return err
		}
		if len(written) > 0 {
			note, err := numberNote(o.Layout, written)
			if err != nil {
				return err
			}
			feedback = strings.TrimSpace(feedback + "\n\n" + note)
		}
	}
	if ph == PhasePrototype {
		if err := prototypeWillChange(o.Layout, prog); err != nil {
			return err
		}
	}
	run := func() error {
		return o.Agents.Run(withNotices(ctx, o.Stdout), agentFor(ph), agentVars(o.Layout, feedback))
	}
	if ph == PhasePrototype {
		run = notingTheAgent(o.Layout, prog, run)
	}
	if ph == PhaseDiagram {
		write := run
		run = func() error { return keepingUseCases(o.Layout, prog, write) }
	}
	if err := run(); err != nil {
		return err
	}
	if _, err := Redraw(o.Layout, ph); err != nil { // what the agent left is expected not to fit
		return err
	}
	if ph == PhasePrototype && !prog.PrototypeGenerated {
		prog.PrototypeGenerated = true
		if err := prog.Save(o.Layout); err != nil {
			return err
		}
	}
	return nil
}

// sayWrittenUseCases names, before the approval of the diagram, the use cases
// that are written already: kickoff leaves them as they are.
func sayWrittenUseCases(o Options, ph Phase) error {
	if ph != PhaseDiagram {
		return nil
	}
	files, err := WrittenUseCases(o.Layout)
	if err == nil && len(files) > 0 {
		fmt.Fprintf(o.Stdout, "These use cases are already written, and kickoff leaves them as they are. Check that they still fit the diagram: %s\n", strings.Join(files, ", "))
	}
	return err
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
	if _, err := drawFromLists(o, ph); err != nil {
		return err
	}
	if blocks, err := contextBlocks(o.Layout, ph); err != nil {
		return err
	} else if blocks != "" {
		return fmt.Errorf("%s is not approved: %s", ph, blocks)
	}
	if ph == PhasePrototype {
		if lost, err := lostRoutes(o.Layout, prog); err != nil || lost != nil {
			return errors.Join(err, notApprovable(lost))
		}
	}
	if o.commitsOnApproval() {
		if err := refuseIgnored(o, ph); err != nil {
			return fmt.Errorf("%s is not approved: %w", ph, err)
		}
	}
	if ph != PhaseDescription {
		if err := prog.reopensLater(o.Layout, ph); err != nil {
			return err
		}
	}
	// What was left out for the use cases before is asked again for these.
	if ph == PhaseDiagram && prog.FullPrototype != nil && !*prog.FullPrototype {
		prog.FullPrototype = nil
	}
	if ph == PhaseDiagram {
		prog.ExistingNotes = nil // the user saw them
	}
	if err := prog.Approve(o.Layout, ph, o.User, o.Now()); err != nil {
		return err
	}
	undo := func() error { return nil }
	if ph != PhaseDescription {
		var err error
		if undo, err = removeApprovedChat(o.Layout, ph); err != nil {
			return err
		}
	}
	if err := prog.Save(o.Layout); err != nil {
		return errors.Join(err, undo())
	}
	fmt.Fprintf(o.Stdout, "Approved %s (recorded in %s).\n", ph, ProgressFile)
	return commitPhase(o, ph)
}

// RunPhase runs exactly one phase, with no checkpoint loop and no approval. It
// backs the hidden `kickoff phase <name>` subcommands used by tests and for
// debugging; users go through Run.
func RunPhase(ctx context.Context, o Options, ph Phase) error {
	if o.Stdin == nil {
		o.Stdin = strings.NewReader("")
	}
	if err := putBackLeftOver(o); err != nil {
		return err
	}
	if err := putBackUseCases(o); err != nil {
		return err
	}
	if err := CaptureMockups(o.Layout, o.Mockups); err != nil {
		return err
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return err
	}
	o = o.readingCode(prog)
	run := func() error { return o.Agents.Run(ctx, agentFor(ph), agentVars(o.Layout, o.Feedback)) }
	switch ph {
	case PhaseDescription:
		_, err := runDescription(ctx, o, prog)
		return err
	case PhaseContext, PhasePrototype, PhaseDiagram:
		if ph == PhaseDiagram {
			err = keepingUseCases(o.Layout, prog, run)
		} else {
			err = run()
		}
		if err != nil {
			return err
		}
		_, err := Redraw(o.Layout, ph)
		return err
	}
	return fmt.Errorf("unknown phase %q", ph)
}
