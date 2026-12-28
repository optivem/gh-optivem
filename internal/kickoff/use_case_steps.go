package kickoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/spec"
)

// The steps of one use case that the user approves: the short narrative, the
// mockup of its screens, and the final narrative. A step is a Phase that names
// its use case, such as UC-003/mockup, so what is said about one use case is
// never shown at another.

const (
	shortStep  = "short-narrative"
	mockupStep = "mockup"
	finalStep  = "final-narrative"
)

// ShortStep is the step in which the short narrative of the use case is approved.
func ShortStep(id string) Phase { return Phase(id + "/" + shortStep) }

// MockupStep is the step in which the mockup of its screens is approved.
func MockupStep(id string) Phase { return Phase(id + "/" + mockupStep) }

// FinalStep is the step in which its final narrative is approved.
func FinalStep(id string) Phase { return Phase(id + "/" + finalStep) }

// UseCaseOf is the use case that ph is a step of, "" for a step of kickoff and
// for a name that is no step.
func UseCaseOf(ph Phase) string {
	id, step, _ := strings.Cut(string(ph), "/")
	if step != shortStep && step != mockupStep && step != finalStep || !useCaseIDRe.MatchString(id) {
		return ""
	}
	return id
}

// ShowsPrototype reports whether what ph makes is in PrototypeDir: the full
// prototype, or the mockup of one use case.
func ShowsPrototype(ph Phase) bool {
	id := UseCaseOf(ph)
	return ph == PhasePrototype || id != "" && ph == MockupStep(id)
}

// StepOfUseCase is the name of a step of a use case, such as "final narrative".
func StepOfUseCase(ph Phase) string {
	return strings.ReplaceAll(strings.TrimPrefix(string(ph), UseCaseOf(ph)+"/"), "-", " ")
}

// UseCaseStep is one step of a use case.
type UseCaseStep struct {
	Phase Phase
	Title string
	Agent string // the agent that works on it
	File  string // the narrative, repo-relative; "" when it is not written yet, and for the mockup
	// Written says that there is something to review that fits the steps before.
	Written bool
	// LeftOut is a step this use case does not have. It is Done as soon as the
	// steps before it are.
	LeftOut bool
	// Approval is the last approval, nil without one. Done says that the step
	// needs none any more; Detail says why it does.
	Approval *Approval
	Done     bool
	Detail   string
}

// UseCaseSteps returns the steps of the use case in their order, as they are now.
func UseCaseSteps(l Layout, id string) ([]UseCaseStep, error) {
	prog, err := LoadProgress(l)
	if err != nil {
		return nil, err
	}
	return prog.stepsOf(l, id)
}

const changedSinceApproval = "changed since its approval"

// stepsOf is UseCaseSteps. An approved final narrative needs nothing before it
// again, also when the prototype or the narrative changed since. A narrative
// without a short one was there before its steps, e.g. written by hand, and only
// needs its approval.
func (p *Progress) stepsOf(l Layout, id string) ([]UseCaseStep, error) {
	short := UseCaseStep{Phase: ShortStep(id), Title: "Short narrative", Agent: AgentShortWriter}
	mockup := UseCaseStep{Phase: MockupStep(id), Title: "Mockup", Agent: AgentPrototyper}
	final := UseCaseStep{Phase: FinalStep(id), Title: "Final narrative", Agent: AgentUseCaseWriter}
	var err error
	if short.File, err = shortFile(l, id); err != nil {
		return nil, err
	}
	if final.File, err = useCaseFile(l, id); err != nil {
		return nil, err
	}
	approved := false
	if final.File != "" {
		if final.Approval, approved, err = p.useCaseApproval(l, id, final.File); err != nil {
			return nil, err
		}
	}
	d := p.draft(id)
	short.Approval, mockup.Approval = d.Short, d.Mockup
	short.Written = short.File != ""
	if final.File != "" && (final.Approval != nil || short.File == "") {
		short.Done, short.LeftOut = true, short.File == ""
		mockup.Done, mockup.LeftOut, mockup.Written = true, d.Mockup == nil, d.Mockup != nil
		final.Written, final.Done = true, approved
	} else {
		if short.Written && d.Short != nil {
			fp, err := hashFiles(l, []string{l.Abs(short.File)})
			if err != nil {
				return nil, err
			}
			short.Done = fp == d.Short.Fingerprint
		}
		if short.Written {
			if mockup.LeftOut, err = changesNoScreen(l, short.File); err != nil {
				return nil, err
			}
		}
		if mockup.LeftOut {
			mockup.Done, mockup.Approval = short.Done, nil
		} else {
			mockup.Written = short.Done && d.MockupFrom == d.Short.Fingerprint
			holds, err := d.mockupHolds(l)
			if err != nil {
				return nil, err
			}
			mockup.Done = mockup.Written && holds
		}
		final.Written = final.File != "" && mockup.Done && d.FinalFrom == d.finalFrom(mockup.LeftOut)
	}
	for _, s := range []*UseCaseStep{&short, &mockup, &final} {
		if !s.Done && s.Written && s.Approval != nil {
			s.Detail = changedSinceApproval
		}
	}
	if final.Written && final.Approval == nil && slices.Contains(p.OldPrototype, id) {
		final.Detail = "written from an earlier prototype"
	}
	return []UseCaseStep{short, mockup, final}, nil
}

// stepOf is one of stepsOf.
func (p *Progress) stepOf(l Layout, ph Phase) (UseCaseStep, error) {
	steps, err := p.stepsOf(l, UseCaseOf(ph))
	if err != nil {
		return UseCaseStep{}, err
	}
	i := slices.IndexFunc(steps, func(s UseCaseStep) bool { return s.Phase == ph })
	if i < 0 {
		return UseCaseStep{}, fmt.Errorf("%q is no step of a use case: this is a bug", ph)
	}
	return steps[i], nil
}

// UseCaseStepUsable reports whether what the step holds is there and in its
// format. An agent that was stopped can leave half of it.
func UseCaseStepUsable(l Layout, ph Phase) (bool, error) {
	prog, err := LoadProgress(l)
	if err != nil {
		return false, err
	}
	s, err := prog.stepOf(l, ph)
	if err != nil || !s.Written {
		return false, err
	}
	if s.File == "" {
		_, err = ReadRoutes(l)
	} else {
		_, err = parseUseCase(l, UseCaseOf(ph), s.File)
	}
	if pathErr := (*fs.PathError)(nil); errors.As(err, &pathErr) {
		return false, err
	}
	return err == nil, nil
}

// ShortNarrative is the text of the approved short narrative that the final one
// of the use case was written from, "" when there is none.
func ShortNarrative(l Layout, id string) (string, error) {
	file, err := shortFile(l, id)
	if err != nil || file == "" {
		return "", err
	}
	data, err := os.ReadFile(l.Abs(file))
	return string(data), err
}

// UseCaseLeftToCommit is LeftToCommit after the steps of one use case.
func UseCaseLeftToCommit(o Options) ([]string, error) {
	if o.Commits == nil {
		return nil, nil
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return nil, err
	}
	files, err := useCaseFiles(o, prog, "")
	return fileLines(o.Layout, files), err
}

// shortDir is the folder of the short narratives, in the use cases folder. No
// other command reads it: the final narrative is the use case.
func (l Layout) shortDir() string { return path.Join(l.UseCasesRel(), "short-narratives") }

// shortFile returns the repo-relative short narrative of the use case, "" when
// there is none.
func shortFile(l Layout, id string) (string, error) {
	entries, err := os.ReadDir(l.Abs(l.shortDir()))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var found []string
	for _, e := range entries {
		if narrativeNameRe.MatchString(e.Name()) && narrativeID(e.Name()) == id {
			found = append(found, path.Join(l.shortDir(), e.Name()))
		}
	}
	return onlyNarrative(id, found)
}

// screensUnchanged is the line of the front matter of a short narrative that
// says that the use case changes no screen.
const screensUnchanged = "screens: unchanged"

// changesNoScreen reports whether the short narrative says so.
func changesNoScreen(l Layout, file string) (bool, error) {
	data, err := os.ReadFile(l.Abs(file))
	if err != nil {
		return false, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i, line := range lines {
		if i > 0 && strings.TrimSpace(line) == "---" {
			return false, nil
		}
		if strings.Join(strings.Fields(line), " ") == screensUnchanged {
			return true, nil
		}
	}
	return false, nil
}

// UseCaseRun is one run of the steps of a use case.
type UseCaseRun struct {
	ID      string
	Command string // continues after a stop
	Stories bool   // the command writes the stories after the steps
	// Review runs the steps with o and reports whether all of them are approved.
	Review func(ctx context.Context, o Options) (bool, error)
}

// reviewUseCase runs the steps of the use case, on the review page when there is
// one. run has no Review yet, and o has its defaults.
func reviewUseCase(ctx context.Context, o Options, run UseCaseRun) (bool, error) {
	run.Review = func(ctx context.Context, o Options) (bool, error) {
		return runUseCaseSteps(ctx, o, run.ID, run.Command)
	}
	if o.UseCasePage == nil {
		return run.Review(ctx, o)
	}
	return o.UseCasePage(ctx, o, run)
}

// useCaseReview is one run of the steps of the use case id.
type useCaseReview struct {
	Options
	prog *Progress
	id   string
	cmd  string // continues after a stop
	// feedback is for the agent of its phase, or of the first step that is not
	// approved with "".
	feedback stepFeedback
	approve  bool  // --approve was given and not used yet
	reopened Phase // the step the user went back to, "" for none
	answered bool  // something was approved in this run
}

// runUseCaseSteps runs the steps, and again those from the one on that the user
// goes back to.
func runUseCaseSteps(ctx context.Context, o Options, id, cmd string) (bool, error) {
	o.at(ShortStep(id))
	if err := putBackLeftOver(o); err != nil {
		return false, err
	}
	closeDoneVersions(ctx, o)
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return false, err
	}
	o = o.readingCode(prog)
	r := &useCaseReview{Options: o, id: id, cmd: cmd, feedback: stepFeedback{o.Feedback, o.Redo}, approve: o.Approve}
	for {
		approved, err := r.run(ctx)
		if err != nil || !approved {
			return false, err
		}
		if o.Finished == nil {
			return true, nil
		}
		o.at("")
		reply, err := o.Finished(ctx)
		if err != nil {
			return false, err
		}
		if reply.Answer != AnswerReopen {
			return true, nil
		}
		if err := r.reopen(reply); err != nil {
			return false, err
		}
	}
}

// reopen removes the approval of the step and of those after it. Nothing can
// fail before that, so the change is never dropped behind the old approval.
func (r *useCaseReview) reopen(reply Reply) error {
	r.at(reply.Phase)
	prog, err := LoadProgress(r.Layout)
	if err != nil {
		return err
	}
	steps, err := prog.stepsOf(r.Layout, r.id)
	if err != nil {
		return err
	}
	var names []string
	for _, s := range steps {
		if (len(names) > 0 || s.Phase == reply.Phase) && !s.LeftOut {
			names = append(names, StepOfUseCase(s.Phase))
		}
	}
	d := prog.draft(r.id)
	switch reply.Phase {
	case ShortStep(r.id):
		d.Short, d.Mockup = nil, nil
	case MockupStep(r.id):
		d.Mockup = nil
	}
	prog.setDraft(r.id, d)
	delete(prog.UseCases, r.id)
	if err := prog.Save(r.Layout); err != nil {
		return err
	}
	r.reopened, r.approve, r.feedback = reply.Phase, false, stepFeedback{reply.Feedback, reply.Phase}
	fmt.Fprintf(r.Stdout, "Reopened %s; it needs your approval again: %s.\n", r.id, strings.Join(names, ", "))
	return nil
}

// run goes through the steps until all are approved, and reports whether they
// are.
func (r *useCaseReview) run(ctx context.Context) (bool, error) {
	var err error
	if r.prog, err = loadUseCaseProgress(r.Options); err != nil {
		return false, err
	}
	if err := checkInDiagram(r.Options, r.prog, r.id); err != nil {
		return false, err
	}
	r.answered = false
	for {
		steps, err := r.prog.stepsOf(r.Layout, r.id)
		if err != nil {
			return false, err
		}
		final := steps[len(steps)-1]
		// An approved one was the user's.
		if final.Written && final.Approval == nil && steps[0].LeftOut && r.reopened == "" {
			if err := refuseUnclearSample(r.Layout, final.File); err != nil {
				return false, err
			}
		}
		at := slices.IndexFunc(steps, func(s UseCaseStep) bool { return !s.Done })
		if at < 0 && r.feedback.of(final.Phase) != "" { // a change of what is approved
			at = len(steps) - 1
		}
		if at < 0 {
			if !r.answered {
				fmt.Fprintf(r.Stdout, "%s is approved (by %s at %s). To change it: `gh optivem use-case narrative %s --feedback \"...\"`\n", r.id, final.Approval.By, final.Approval.At, r.id)
				return true, sayUseCaseUncommitted(r.Options, r.prog)
			}
			return true, nil
		}
		s := steps[at]
		r.at(s.Phase)
		reply, err := r.step(ctx, s)
		if err != nil {
			return false, err
		}
		switch reply.Answer {
		case AnswerApprove:
			r.answered = true
		case AnswerReopen:
			if err := r.reopen(reply); err != nil {
				return false, err
			}
			if r.prog, err = LoadProgress(r.Layout); err != nil {
				return false, err
			}
		default:
			if f := r.feedback; f.text != "" {
				fmt.Fprintf(r.Stdout, "Your feedback on the %s was not used, because an earlier step needs approval first. Give it again after that: %s\n", StepOfUseCase(f.phase), f.text)
			}
			return false, nil
		}
	}
}

// step makes what the step holds when that is needed, and asks for its approval.
func (r *useCaseReview) step(ctx context.Context, s UseCaseStep) (Reply, error) {
	name := nameOfStep(s.Phase)
	again := r.feedback.phase == s.Phase // it goes back to it, or its agent failed on the page
	feedback := r.feedback.of(s.Phase)
	if s.Written && feedback == "" && !again {
		note, err := r.noteOn(s)
		if err != nil {
			return Reply{}, err
		}
		return r.review(ctx, s, note)
	}
	if feedback == "" {
		var err error
		if feedback, err = r.unfinished(s, again); err != nil {
			return Reply{}, err
		}
	}
	if r.approve {
		fmt.Fprintf(r.Stdout, "--approve is not used in this run: it approves only what was there before, and %s is made now.\n", name)
		r.approve = false
	}
	if err := r.write(ctx, s, feedback); err != nil {
		return Reply{}, err
	}
	r.feedback = stepFeedback{}
	s, err := r.prog.stepOf(r.Layout, s.Phase)
	if err != nil {
		return Reply{}, err
	}
	return r.review(ctx, s, "")
}

// nameOfStep is the step in a sentence, such as "the mockup of UC-003".
func nameOfStep(ph Phase) string { return "the " + StepOfUseCase(ph) + " of " + UseCaseOf(ph) }

// noteOn is what to know before the answer about something that was there
// already; the page shows it. It refuses what can't be approved.
func (r *useCaseReview) noteOn(s UseCaseStep) (string, error) {
	note := ""
	if s.Approval != nil {
		note = fmt.Sprintf("%s changed since its approval by %s at %s, so it needs your approval again.", capitalize(nameOfStep(s.Phase)), s.Approval.By, s.Approval.At)
	} else if why := r.prog.kickoffApprovalGone(); why != "" && s.Phase == FinalStep(r.id) {
		note = fmt.Sprintf("%s needs your approval: %s.", r.id, why)
	}
	if note != "" {
		fmt.Fprintln(r.Stdout, note)
	}
	if s.Phase == FinalStep(r.id) && slices.Contains(r.prog.OldPrototype, r.id) {
		if r.approve {
			return "", fmt.Errorf("%s was written from an earlier prototype, so --approve does not take it; bring it in line with `gh optivem use-case narrative %s --feedback \"...\"`, or review and approve it in a terminal without --approve", r.id, r.id)
		}
		from := fmt.Sprintf("%s was written from an earlier prototype. Check that it fits the new one; your feedback, here or with `--feedback \"...\"`, changes it.", r.id)
		fmt.Fprintln(r.Stdout, from)
		note = strings.TrimSpace(note + "\n" + from)
	}
	if s.File != "" {
		uc, err := parseUseCase(r.Layout, r.id, s.File)
		if err == nil {
			err = checkCriteria(s, uc, false)
		}
		if err != nil {
			return "", err
		}
	}
	return note, nil
}

func capitalize(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// unfinished is the feedback for an agent that runs without the user's: on what
// it did not finish, or on what no longer fits the steps before. "" is a first
// run. failed says that its last run did, on the page.
func (r *useCaseReview) unfinished(s UseCaseStep, failed bool) (string, error) {
	d := r.prog.draft(r.id)
	from := map[Phase]string{MockupStep(r.id): d.MockupFrom, FinalStep(r.id): d.FinalFrom}[s.Phase]
	if from != "" && !s.Written {
		return "The steps before this one changed since your last run on this use case: bring it in line with them, and keep the rest.", nil
	}
	const text = "Your last run on this use case did not finish. Check what is there against your instructions and complete it."
	if s.File == "" {
		if (failed || d.inWork()) && s.Phase == MockupStep(r.id) {
			return text, nil
		}
		return "", nil
	}
	uc, err := parseUseCase(r.Layout, r.id, s.File)
	if errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil {
		err = checkCriteria(s, uc, true)
	}
	if err != nil {
		return text + "\n\n" + fmt.Sprintf("The check of the file says: %v", err), nil
	}
	return text, nil
}

// checkCriteria refuses a short narrative with acceptance criteria, and a final
// one without. A final one that is not new can have none: they are all built.
func checkCriteria(s UseCaseStep, uc spec.UseCase, isNew bool) error {
	id := UseCaseOf(s.Phase)
	switch short := s.Phase == ShortStep(id); {
	case short && len(uc.Criteria) > 0:
		return fmt.Errorf("the short narrative %s has acceptance criteria, which belong in the final one; run `gh optivem use-case narrative %s --feedback \"leave out the acceptance criteria\"`", uc.File, id)
	case !short && len(uc.Criteria) == 0 && isNew:
		return fmt.Errorf("%s has no %s.M acceptance criteria; run `gh optivem use-case narrative %s --feedback \"add the acceptance criteria\"`", uc.File, id, id)
	}
	return nil
}
