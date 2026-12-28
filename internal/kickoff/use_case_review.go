package kickoff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Making, reviewing and approving one step of a use case. What only the mockup
// needs is in use_case_mockup.go.

// write runs the agent of the step.
func (r *useCaseReview) write(ctx context.Context, s UseCaseStep, feedback string) error {
	if s.Phase == MockupStep(r.id) {
		return r.writeMockup(ctx, feedback)
	}
	return r.writeNarrative(ctx, s, feedback)
}

// writeNarrative runs the agent of the short or the final narrative.
func (r *useCaseReview) writeNarrative(ctx context.Context, s UseCaseStep, feedback string) error {
	l, final := r.Layout, s.Phase == FinalStep(r.id)
	if r.id == narrativeID(sampleUseCaseName) { // the samples use this id
		if err := prepareSampleUseCases(l); err != nil {
			return err
		}
	} else if err := renumberGreetingSample(l); err != nil {
		return err
	}
	old := final && slices.Contains(r.prog.OldPrototype, r.id)
	told := feedback
	if old && s.File != "" {
		told = "The prototype changed after this use case was written: bring it in line with the current one.\n\n" + feedback
	}
	narrative, err := useCaseFile(l, r.id)
	if err != nil {
		return err
	}
	vars := useCaseVars(l, r.id, narrative, told)
	if vars["short-path"], err = shortFile(l, r.id); err != nil {
		return err
	}
	if !final {
		vars["existing-short"] = "It does not exist yet."
		if s.File != "" {
			vars["existing-short"] = fmt.Sprintf("It exists: change `%s` as the feedback asks and keep the rest.", s.File)
		}
	} else if vars["mockup"], err = r.approvedMockup(); err != nil {
		return err
	}
	if vars["short-path"] == "" {
		vars["short-path"] = noShort
	}
	sayAgentRuns(r.Options, s.Agent, feedback)
	if err := r.Agents.Run(withNotices(ctx, r.Stdout), s.Agent, vars); err != nil {
		return err
	}
	find, dir := useCaseFile, l.UseCasesRel()
	if !final {
		find, dir = shortFile, l.shortDir()
	}
	file, err := find(l, r.id)
	if err != nil {
		return err
	}
	if final {
		if file != "" {
			d := r.prog.draft(r.id)
			d.FinalFrom = d.finalFrom(d.Mockup == nil)
			r.prog.setDraft(r.id, d)
		}
		r.prog.clearOldPrototype(r.id)
		if err := r.prog.Save(l); err != nil {
			return err
		}
	}
	if file == "" {
		return fmt.Errorf("the %s agent wrote no %s/%s-<slug>.md; run the command again", s.Agent, dir, r.id)
	}
	uc, err := parseUseCase(l, r.id, file)
	if err == nil {
		err = checkCriteria(s, uc, s.File == "")
	}
	return err
}

// review is the checkpoint of one step. note is what to know before the first
// answer. The answer is an approval that is recorded, a stop, or another step to
// go back to.
func (r *useCaseReview) review(ctx context.Context, s UseCaseStep, note string) (Reply, error) {
	for {
		seen, err := r.content(s)
		if err != nil {
			return Reply{}, err
		}
		if err := r.show(s, seen); err != nil {
			return Reply{}, err
		}
		if err := sayChatGoes(r.Options, s.Phase); err != nil {
			return Reply{}, err
		}
		if s.Phase == ShortStep(r.id) {
			unchanged, err := changesNoScreen(r.Layout, s.File)
			if err != nil {
				return Reply{}, err
			}
			if unchanged {
				const skipped = "This use case changes no screen, so its mockup is skipped. If it does change one, say so to the agent."
				fmt.Fprintln(r.Stdout, skipped)
				note = strings.TrimSpace(note + "\n" + skipped)
			}
		}
		var shown []string
		if r.commitsOnApproval() {
			if shown, err = useCaseFilesToApprove(r.Options, r.prog, s.Phase); err != nil {
				return Reply{}, err
			}
			fmt.Fprintf(r.Stdout, "Approving commits these files (they are not pushed):\n%s\n", fileList(r.Layout, shown))
		}
		if r.approve {
			r.approve = false
			return Reply{Answer: AnswerApprove}, r.approveStep(s, shown)
		}
		if !r.canAsk() {
			fmt.Fprintf(r.Stdout, "Review it, then run `%s --approve` to approve %s, or `%s --feedback \"...\"` to change it.\n", r.cmd, nameOfStep(s.Phase), r.cmd)
			return Reply{Answer: AnswerStop}, nil
		}
		reply, err := askReview(ctx, r.Options, Review{Phase: s.Phase, UseCase: r.id, Files: shown, Problem: note})
		if err != nil {
			return Reply{}, err
		}
		note = ""
		switch reply.Answer {
		case AnswerApprove:
			if r.Reviewer != nil { // it takes an approval only of the version it shows, which can be a newer one
				if seen, err = r.content(s); err != nil {
					return Reply{}, err
				}
			}
			same, err := r.stillUnderReview(s, seen, shown)
			if err != nil {
				return Reply{}, err
			}
			if !same {
				fmt.Fprintln(r.Stdout, "Nothing is approved yet: the files changed while you were reviewing.")
				continue
			}
			if s.Phase == MockupStep(r.id) {
				if blocks, err := contextBlocks(r.Layout, PhasePrototype); err != nil {
					return Reply{}, err
				} else if blocks != "" {
					note = "Nothing is approved yet: " + blocks
					fmt.Fprintln(r.Stdout, note)
					continue
				}
			}
			return reply, r.approveStep(s, shown)
		case AnswerFeedback:
			if err := r.write(ctx, s, reply.Feedback); err != nil {
				return Reply{}, err
			}
			if s, err = r.prog.stepOf(r.Layout, s.Phase); err != nil {
				return Reply{}, err
			}
		case AnswerReopen:
			return reply, nil
		default:
			fmt.Fprintf(r.Stdout, "Stopped. Re-run `%s` to continue.\n", r.cmd)
			return Reply{Answer: AnswerStop}, nil
		}
	}
}

// content changes with what the user reviews in the step: the narrative itself,
// or the fingerprint of the prototype.
func (r *useCaseReview) content(s UseCaseStep) (string, error) {
	if s.Phase == MockupStep(r.id) {
		return Fingerprint(r.Layout, PhasePrototype)
	}
	data, err := os.ReadFile(r.Layout.Abs(s.File))
	return string(data), err
}

// show says what to review: in the terminal the narrative itself, or where the
// mockup is.
func (r *useCaseReview) show(s UseCaseStep, content string) error {
	switch {
	case s.Phase == MockupStep(r.id):
		return r.showMockup()
	case r.Reviewer == nil:
		fmt.Fprintf(r.Stdout, "\n%s (%s):\n\n%s\n\n", capitalize(nameOfStep(s.Phase)), s.File, strings.TrimSpace(content))
	default: // the page shows it
		fmt.Fprintf(r.Stdout, "\nReview %s (%s).\n", nameOfStep(s.Phase), s.File)
	}
	return nil
}

// stillUnderReview reports whether what the step holds and the files to commit
// are the ones the user saw.
func (r *useCaseReview) stillUnderReview(s UseCaseStep, seen string, shown []string) (bool, error) {
	now, err := r.content(s)
	if err != nil || now != seen {
		return false, err
	}
	if !r.commitsOnApproval() {
		return true, nil
	}
	files, err := useCaseFilesToApprove(r.Options, r.prog, s.Phase)
	return err == nil && slices.Equal(files, shown), err
}

// approveStep records the approval and commits the files that were shown.
func (r *useCaseReview) approveStep(s UseCaseStep, shown []string) error {
	name := nameOfStep(s.Phase)
	if r.User == "" {
		return errNoApprover
	}
	mockup := s.Phase == MockupStep(r.id)
	if mockup {
		if blocks, err := contextBlocks(r.Layout, PhasePrototype); err != nil {
			return err
		} else if blocks != "" {
			return fmt.Errorf("%s is not approved: %s", name, blocks)
		}
	}
	if r.commitsOnApproval() {
		err := refuseIgnored(r.Options, PhaseDiagram)
		if err == nil {
			files := []string{s.File}
			if mockup {
				files, err = prototypeFiles(r.Layout)
			}
			var ignored []string
			if err == nil {
				ignored, err = r.Commits.Ignored(files)
			}
			if err == nil && len(ignored) > 0 {
				err = errors.New(sayIgnored(ignored) + ", then answer again")
			}
		}
		if err != nil {
			return fmt.Errorf("%s is not approved: %w", name, err)
		}
	}
	var err error
	switch s.Phase {
	case ShortStep(r.id):
		err = r.prog.approveShort(r.Layout, r.id, s.File, r.User, r.Now())
	case MockupStep(r.id):
		err = r.prog.approveMockup(r.Layout, r.id, r.User, r.Now())
	default:
		err = r.prog.ApproveUseCase(r.Layout, r.id, s.File, r.User, r.Now())
	}
	if err != nil {
		return err
	}
	undo, err := removeApprovedChat(r.Layout, s.Phase)
	if err != nil {
		return err
	}
	if err := r.prog.Save(r.Layout); err != nil {
		return errors.Join(err, undo())
	}
	fmt.Fprintf(r.Stdout, "Approved %s (recorded in %s).\n", name, ProgressFile)
	if r.Commits == nil {
		return nil
	}
	if r.NoCommit {
		files, err := useCaseFiles(r.Options, r.prog, s.Phase)
		if err == nil {
			fmt.Fprintf(r.Stdout, "Not committed (--no-commit). Files left to commit:\n%s", fileList(r.Layout, files))
		}
		return err
	}
	return commitApproved(r.Options, r.id+" "+StepOfUseCase(s.Phase), shown)
}

// sayUseCaseUncommitted names the files of an approved use case that no commit
// holds, e.g. after a commit that failed.
func sayUseCaseUncommitted(o Options, prog *Progress) error {
	if !o.commitsOnApproval() {
		return nil
	}
	files, err := useCaseFiles(o, prog, "")
	if err == nil && len(files) > 0 {
		fmt.Fprintf(o.Stdout, "Approved, but not committed yet. Commit these files yourself:\n%s", fileList(o.Layout, files))
	}
	return err
}

// useCaseFilesToApprove lists the files that approving the step commits. The
// approval changes the progress file, so that one is always in, and it can
// remove the chat (withApprovedChat).
func useCaseFilesToApprove(o Options, prog *Progress, step Phase) ([]string, error) {
	files, err := useCaseFiles(o, prog, step)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(files, ProgressFile) {
		files = append(files, ProgressFile)
	}
	files, err = withApprovedChat(o, files, step)
	slices.Sort(files)
	return files, err
}

// useCaseFiles lists the uncommitted files an approval of the step covers,
// sorted: what the step holds, what was approved before it, and the renumbering
// of the greeting sample. What is not approved is never in, also of the same use
// case. Without a step it is only what is approved already.
func useCaseFiles(o Options, prog *Progress, step Phase) ([]string, error) {
	failed := func(err error) ([]string, error) {
		return nil, fmt.Errorf("list the approved files to commit: %w", err)
	}
	l := o.Layout
	files, err := phaseFiles(o, PhaseDiagram)
	if err != nil {
		return failed(err)
	}
	if files, err = withMockupFiles(o, prog, step, files); err != nil {
		return failed(err)
	}
	changed, err := o.Commits.Dirty([]string{l.UseCasesRel()})
	if err != nil {
		return failed(err)
	}
	greeting, renumbered := path.Join(l.UseCasesRel(), greetingSampleFolder), path.Join(l.UseCasesRel(), renumberedSampleFolder)
	renumbering, err := o.Commits.Tracked(greeting)
	if err != nil {
		return failed(err)
	}
	if there, err := fileExists(l.Abs(greeting)); err != nil {
		return failed(err)
	} else if there {
		renumbering = false
	}
	for _, f := range changed {
		switch short := path.Dir(f) == l.shortDir(); {
		case (short || path.Dir(f) == l.UseCasesRel()) && narrativeNameRe.MatchString(path.Base(f)):
			owner := narrativeID(f)
			at, holds := FinalStep(owner), prog.narrativeHolds
			if short {
				at, holds = ShortStep(owner), prog.shortHolds
			}
			ok := step == at
			if !ok {
				if ok, err = holds(l, owner); err != nil {
					return failed(err)
				}
			}
			if ok {
				files = append(files, f)
			}
		case renumbering && (f == path.Join(l.UseCasesRel(), "README.md") || strings.HasPrefix(f, greeting+"/") || strings.HasPrefix(f, renumbered+"/")):
			files = append(files, f)
		}
	}
	if renumbering {
		tests, err := renumberedTests(o)
		if err != nil {
			return failed(err)
		}
		files = append(files, tests...)
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// narrativeHolds reports whether the use case has an approved final narrative
// that is still as it was approved.
func (p *Progress) narrativeHolds(l Layout, id string) (bool, error) {
	file, err := useCaseFile(l, id)
	if err != nil || file == "" {
		return false, nil // not an approved one
	}
	_, ok, err := p.useCaseApproval(l, id, file)
	return ok, err
}

// shortHolds is narrativeHolds for the short narrative.
func (p *Progress) shortHolds(l Layout, id string) (bool, error) {
	d := p.draft(id)
	file, err := shortFile(l, id)
	if err != nil || file == "" || d.Short == nil {
		return false, nil
	}
	fp, err := hashFiles(l, []string{l.Abs(file)})
	return err == nil && fp == d.Short.Fingerprint, err
}

// prototypeFiles lists the files of the prototype, repo-relative, without what
// the system adds by itself.
func prototypeFiles(l Layout) ([]string, error) {
	files, err := walkFiles(l.Abs(PrototypeDir))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		rel, err := filepath.Rel(l.Root, f)
		if err != nil {
			return nil, err
		}
		if rel = filepath.ToSlash(rel); !isSystemFile(strings.TrimPrefix(rel, PrototypeDir+"/")) {
			out = append(out, rel)
		}
	}
	return out, nil
}
