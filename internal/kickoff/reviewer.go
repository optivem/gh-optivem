package kickoff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Answer is what the user decided at a checkpoint.
type Answer int

const (
	// AnswerStop ends the run; the next one asks again.
	AnswerStop Answer = iota
	// AnswerApprove approves (and commits) the phase and goes on.
	AnswerApprove
	// AnswerFeedback sends Reply.Feedback to the phase's agent. The description
	// takes none, because no agent writes it.
	AnswerFeedback
	// AnswerCommitAndStop commits the unfinished work of the phase without an
	// approval and ends the run. Only given when Review.Commits is true, and
	// never for the description.
	AnswerCommitAndStop
	// AnswerStartOver starts the prototype again, after Options.Confirm asked the
	// questions of --from-scratch. When the user answers no or goes back,
	// nothing is changed and the same checkpoint is asked again. Never given for
	// the description.
	AnswerStartOver
	// AnswerReopen changes the approved step Reply.Phase: its agent gets
	// Reply.Feedback, or for the description that is the new text. The step and
	// every later one need approval again.
	AnswerReopen
	// AnswerRedoEverything goes back to the description, after Options.Confirm
	// asked about the files it deletes. When the user answers no or goes back,
	// nothing is changed and the same question is asked again.
	AnswerRedoEverything
	// AnswerRecognize lets the agent look for the use cases in the user's own
	// mockups again. Only given when Review.Recognize is true.
	AnswerRecognize
)

// ErrBack is what Options.Confirm returns when the user leaves the questions:
// after AnswerStartOver the run goes back to the checkpoint, and at the
// question about their own mockups it stops.
var ErrBack = errors.New("back to the review")

// Reply is a Reviewer's answer to one Review.
type Reply struct {
	Answer   Answer
	Feedback string
	Phase    Phase // the step of AnswerReopen
}

// Review is what the user is asked to review at a checkpoint.
type Review struct {
	Phase Phase
	// UseCase is the use case to review, for `gh optivem use-case`; Phase is one
	// of its steps then.
	UseCase string
	// Commits is true when approving also commits.
	Commits bool
	// Files names what an approval commits, for the user to read: a file, or
	// a folder with its file count. Empty when it commits nothing.
	Files []string
	// Unfinished names what AnswerCommitAndStop commits, like Files.
	Unfinished []string
	// Recognize is true when AnswerRecognize can be given.
	Recognize bool
	// Problem is why the last answer to this checkpoint did nothing, or what else
	// to know before the answer; "" when there is none.
	Problem string
}

// Reviewer asks the user for the answer at a checkpoint. The flow records the
// approval, commits it and runs the agents, whoever asked.
type Reviewer interface {
	Review(ctx context.Context, r Review) (Reply, error)
}

// canAsk reports whether somebody is there to answer a checkpoint.
func (o Options) canAsk() bool { return o.Interactive || o.Reviewer != nil }

// askReview asks o.Reviewer, or the terminal when there is none. r holds the
// phase, every file to commit by its full name, and the problem.
func askReview(ctx context.Context, o Options, r Review) (Reply, error) {
	r.Commits = o.commitsOnApproval()
	r.Files, r.Unfinished = fileLines(o.Layout, r.Files), fileLines(o.Layout, r.Unfinished)
	if o.Reviewer != nil {
		return o.Reviewer.Review(ctx, r)
	}
	return terminalReviewer{o}.Review(ctx, r)
}

// askMockupsPath asks where the user's own mockups are; an empty path means
// stop.
func askMockupsPath(o Options) (MockupsSource, error) {
	if o.MockupsPath != nil {
		return o.MockupsPath()
	}
	fmt.Fprint(o.Stdout, "Type the folder or .zip file they are in, or press Enter to stop.\n> ")
	line, err := readAnswer(o)
	return MockupsSource{Path: typedPath(line)}, err
}

// terminalReviewer asks in the terminal.
type terminalReviewer struct{ o Options }

// Review asks until the answer is clear. Where no agent takes feedback, any
// other text is unclear too.
func (t terminalReviewer) Review(_ context.Context, r Review) (Reply, error) {
	question := useCaseQuestion(r.UseCase, r.Commits)
	if r.UseCase == "" {
		question = approvalQuestion(r.Phase, r.Commits)
	}
	if r.Recognize {
		question = strings.Replace(question, "  Enter ", "  r            let the agent look for the use cases in your mockups again\n  Enter ", 1)
	}
	for {
		fmt.Fprint(t.o.Stdout, question)
		line, err := readAnswer(t.o)
		if err != nil {
			return Reply{}, err
		}
		kind, text := parseAnswer(line)
		switch {
		case r.Recognize && strings.EqualFold(line, "r"):
			return Reply{Answer: AnswerRecognize}, nil
		case kind == answerStop:
			return Reply{Answer: AnswerStop}, nil
		case kind == answerApprove:
			return Reply{Answer: AnswerApprove}, nil
		case kind == answerFeedback && r.Phase != PhaseDescription:
			return Reply{Answer: AnswerFeedback, Feedback: text}, nil
		}
		fmt.Fprintf(t.o.Stdout, "Sorry, I did not understand %q. Please choose one of these:\n\n", line)
	}
}

// ReviewFiles lists the text files (repo-relative, slash form) the user reads
// to review ph. The prototype is not text: it is the folder PrototypeDir.
func ReviewFiles(l Layout, ph Phase) []string {
	switch ph {
	case PhaseDescription:
		return []string{ProductFile}
	case PhaseContext:
		return []string{l.ContextFile()}
	case PhaseDiagram:
		return []string{l.DiagramFile()}
	}
	return nil
}

// ReviseDescription validates text and replaces docs/product.md with it: the
// edit a user makes while reviewing the description.
func ReviseDescription(l Layout, text string) error {
	if err := ValidateDescription(text); err != nil {
		return err
	}
	if err := os.WriteFile(l.Abs(ProductFile), []byte(strings.TrimSpace(text)+"\n"), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", ProductFile, err)
	}
	return nil
}
