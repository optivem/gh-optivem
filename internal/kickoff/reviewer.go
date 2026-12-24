package kickoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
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
	// AnswerStartOver starts the mockups again, after Options.Confirm asked the
	// questions of --from-scratch. When the user answers no or goes back,
	// nothing is changed and the same checkpoint is asked again. Never given for
	// the description.
	AnswerStartOver
)

// ErrBack is what Options.Confirm returns when the user leaves the questions
// that followed AnswerStartOver: the run goes back to the checkpoint.
var ErrBack = errors.New("back to the review")

// Reply is a Reviewer's answer to one Review.
type Reply struct {
	Answer   Answer
	Feedback string
}

// Review is what the user is asked to review at a checkpoint.
type Review struct {
	Phase Phase
	// UseCase is the one use case to review, with Phase set to PhaseUseCases;
	// "" for all of them.
	UseCase string
	// Commits is true when approving also commits.
	Commits bool
	// Files names what an approval commits, for the user to read: a file, or
	// a folder with its file count. Empty when it commits nothing.
	Files []string
	// Unfinished names what AnswerCommitAndStop commits, like Files.
	Unfinished []string
	// Problem is why the last answer to this checkpoint did nothing, "" when
	// there is none.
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

// CreateStoriesQuestion is the Options.Confirm question that creates the
// stories.
const CreateStoriesQuestion = "Create these stories in the tracker?"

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
	question := approvalQuestion(r.Phase, r.Commits)
	if r.UseCase != "" {
		question = useCaseQuestion(r.UseCase, r.Commits)
	}
	for {
		fmt.Fprint(t.o.Stdout, question)
		line, err := readAnswer(t.o)
		if err != nil {
			return Reply{}, err
		}
		kind, text := parseAnswer(line)
		switch {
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

// StoryDraftsError is a failure of the story drafts themselves: they are
// missing, incomplete or invalid.
type StoryDraftsError struct{ Err error }

func (e *StoryDraftsError) Error() string { return e.Err.Error() }
func (e *StoryDraftsError) Unwrap() error { return e.Err }

// SetAsideStoryDrafts moves the story drafts away, so the story writer runs
// again. It returns the repo-relative folder they are in now, "" when there
// were none.
func SetAsideStoryDrafts(l Layout, now time.Time) (string, error) {
	aside := draftsAside(now)
	err := os.Rename(l.Abs(StoriesDraft), l.Abs(aside))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("move the old story drafts aside (is a file in %s open?): %w", StoriesDraft, err)
	}
	return aside, nil
}

// ReviewFiles lists the text files (repo-relative, slash form) the user reads
// to review ph. The mockups are not text: they are the folder MockupsDir.
func ReviewFiles(l Layout, ph Phase) ([]string, error) {
	switch ph {
	case PhaseDescription:
		return []string{ProductFile}, nil
	case PhaseDiagram:
		return []string{l.DiagramFile()}, nil
	case PhaseUseCases:
		files, err := narrativeFiles(l)
		if err != nil {
			return nil, err
		}
		for i, f := range files {
			files[i] = l.UseCasesRel() + "/" + filepath.Base(f)
		}
		return files, nil
	}
	return nil, nil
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
