package kickoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/spec"
)

// The flow of `gh optivem use-case`, which goes on where kickoff ends: the
// narrative of one use case, then its stories. It shares kickoff's agents,
// approvals and commits.

// createStoriesQuestion is the Options.Confirm question that creates the
// stories.
const createStoriesQuestion = "Create these stories in the tracker?"

// useCaseVar is the agent variable that names the use case. AgentRunner derives
// the write scope from it.
const useCaseVar = "use-case"

// draftStateFile is the file beside the story drafts of one use case that says
// which approval they were made from and which tickets exist already.
const draftStateFile = ".state.yaml"

var (
	useCaseIDRe  = regexp.MustCompile(`^UC-\d+$`)
	useCaseRefRe = regexp.MustCompile(`\bUC-\d+\b`)
)

// ParseUseCaseID validates a use case id typed by the user, in any letter case.
func ParseUseCaseID(s string) (string, error) {
	id := strings.ToUpper(strings.TrimSpace(s))
	if !useCaseIDRe.MatchString(id) {
		return "", fmt.Errorf("%q is not a use case id: give it as in the use case diagram, e.g. UC-003", s)
	}
	return id, nil
}

// narrativeID is the UC-NNN a narrative file is named for.
func narrativeID(file string) string { return useCaseRefRe.FindString(path.Base(file)) }

// narrativeRel is the repo-relative, slash-form path of a narrative file.
func (l Layout) narrativeRel(abs string) string {
	return path.Join(l.UseCasesRel(), filepath.Base(abs))
}

// useCaseDrafts is the folder of the story drafts of one use case.
func useCaseDrafts(id string) string { return StoriesDraft + "/" + id }

// useCaseWriteScope is where an agent that works on one use case may write.
func useCaseWriteScope(l Layout, agent, id string) []string {
	if agent == AgentStoryWriter {
		return []string{useCaseDrafts(id) + "/"}
	}
	return []string{path.Join(l.UseCasesRel(), id+"-*.md"), AgentReplies}
}

// useCaseFile returns the repo-relative narrative of the use case, "" when
// there is none.
func useCaseFile(l Layout, id string) (string, error) {
	files, err := narrativeFiles(l)
	if err != nil {
		return "", err
	}
	var found []string
	for _, f := range files {
		if rel := l.narrativeRel(f); narrativeID(rel) == id {
			found = append(found, rel)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s has more than one narrative: %s; delete the one you don't want, then run the command again", id, strings.Join(found, ", "))
}

// parseUseCase reads the narrative of the use case and checks its format. The
// other use cases are not looked at.
func parseUseCase(l Layout, id, file string) (spec.UseCase, error) {
	data, err := os.ReadFile(l.Abs(file))
	if err != nil {
		return spec.UseCase{}, err
	}
	uc := spec.Parse(file, string(data))
	var problems []string
	for _, e := range spec.Validate([]spec.UseCase{uc}) {
		problems = append(problems, e.Message)
	}
	if uc.FrontErr == "" && uc.ID != id {
		problems = append(problems, fmt.Sprintf("%s: the front matter id is %s, not %s", file, uc.ID, id))
	}
	if len(problems) > 0 {
		return uc, fmt.Errorf("the narrative of %s is invalid; fix it by hand, or run `gh optivem use-case narrative %s --feedback \"...\"`:\n  - %s", id, id, strings.Join(problems, "\n  - "))
	}
	return uc, nil
}

// diagramUseCases returns the use cases of all areas of the diagram.
func diagramUseCases(l Layout) ([]string, error) {
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if err != nil {
		return nil, err
	}
	return spec.ParseUseCaseDiagram(string(data)).UseCases(), nil
}

// RunUseCase writes the use case, and once it is approved its stories.
func RunUseCase(ctx context.Context, o Options, id string) error {
	o = withRunDefaults(o)
	approved, err := reviewUseCase(ctx, o, UseCaseRun{ID: id, Command: "gh optivem use-case " + id, Stories: true})
	if err != nil || !approved {
		return err
	}
	return RunUseCaseStories(ctx, o, id)
}

// RunNarrative writes the narrative of one use case and asks for its approval.
func RunNarrative(ctx context.Context, o Options, id string) error {
	approved, err := reviewUseCase(ctx, withRunDefaults(o), UseCaseRun{ID: id, Command: "gh optivem use-case narrative " + id})
	if err == nil && approved {
		fmt.Fprintf(o.Stdout, "Next, write its stories: `gh optivem use-case stories %s`\n", id)
	}
	return err
}

// loadUseCaseProgress loads the approvals, with an earlier kickoff's one
// approval over all use cases recorded for each of them. That is saved right
// away: building a story changes its use case, and the others have to stay
// approved then.
func loadUseCaseProgress(o Options) (*Progress, error) {
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return nil, err
	}
	split, err := prog.splitUseCases(o.Layout)
	if err != nil || !split {
		return prog, err
	}
	fmt.Fprintf(o.Stdout, "Recorded kickoff's approval of the use cases for each of them in %s; it goes with your next commit.\n", ProgressFile)
	return prog, prog.Save(o.Layout)
}

// WrittenUseCases lists the narratives there are, repo-relative.
func WrittenUseCases(l Layout) ([]string, error) {
	files, err := narrativeFiles(l)
	for i, f := range files {
		files[i] = l.narrativeRel(f)
	}
	return files, err
}

// Next is what the user does after kickoff.
type Next struct {
	Text    string `json:"text"`
	Command string `json:"command"`
}

// NextStep names the first use case of the diagram that is not written yet, or
// else the first one that is not approved.
func NextStep(l Layout, prog *Progress) (Next, error) {
	ids, err := diagramUseCases(l)
	if err != nil {
		return Next{}, err
	}
	if len(ids) == 0 {
		return Next{Text: "The use case diagram " + l.DiagramFile() + " names no use case (UC-NNN), so there is none to go on with. Have it made again:",
			Command: "gh optivem kickoff --redo use-case-diagram"}, nil
	}
	unapproved := ""
	for _, id := range ids {
		file, err := useCaseFile(l, id)
		if err != nil {
			return Next{}, err
		}
		if file == "" {
			return Next{Text: "Go on with one use case at a time. It is written, and its stories after it, once you approve each. The next one:", Command: "gh optivem use-case " + id}, nil
		}
		if _, ok, err := prog.useCaseApproval(l, id, file); err != nil {
			return Next{}, err
		} else if !ok && unapproved == "" {
			unapproved = id
		}
	}
	if unapproved != "" {
		return Next{Text: "Every use case is written. Review the next one that is not approved, and create its stories:", Command: "gh optivem use-case " + unapproved}, nil
	}
	return Next{Text: "Every use case is written and approved. Build the stories there are with `gh optivem implement <issue>`, and create those of a use case that has none, e.g.:", Command: "gh optivem use-case stories " + ids[0]}, nil
}

// checkInDiagram refuses a use case that the approved diagram does not have.
func checkInDiagram(o Options, prog *Progress, id string) error {
	st, err := Detect(o.Layout, prog)
	if err != nil {
		return err
	}
	if d := st.Status(PhaseDiagram); !d.Done {
		why := ""
		if d.Detail != "" {
			why = " (" + d.Detail + ")"
		}
		return fmt.Errorf("the use case diagram is not approved yet%s; run `gh optivem kickoff` until you approved it, then run this command again", why)
	}
	ids, err := diagramUseCases(o.Layout)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, id) {
		return fmt.Errorf("%s is not in the use case diagram %s, which has: %s; run `gh optivem use-case` with one of these, or change the diagram with `gh optivem kickoff --redo use-case-diagram --feedback \"...\"`", id, o.Layout.DiagramFile(), strings.Join(ids, ", "))
	}
	return nil
}

// runNarrative reports whether the use case is approved when it ends without an
// error. cmd is the command that continues after a stop. reopened says that the
// user goes back to the use case after its approval, with a change.
func runNarrative(ctx context.Context, o Options, id, cmd string, reopened bool) (bool, error) {
	prog, err := loadUseCaseProgress(o)
	if err != nil {
		return false, err
	}
	if reopened { // before anything can fail, so the change is never dropped behind the old approval
		delete(prog.UseCases, id)
		if err := prog.Save(o.Layout); err != nil {
			return false, err
		}
		fmt.Fprintf(o.Stdout, "Reopened %s; it needs your approval again.\n", id)
	}
	if err := checkInDiagram(o, prog, id); err != nil {
		return false, err
	}
	file, err := useCaseFile(o.Layout, id)
	if err != nil {
		return false, err
	}
	var a *Approval
	ok := false
	if file != "" {
		if a, ok, err = prog.useCaseApproval(o.Layout, id, file); err != nil {
			return false, err
		}
		if a == nil && !reopened { // an approved one was the user's
			if err := refuseUnclearSample(o.Layout, file); err != nil {
				return false, err
			}
		}
	}
	old := file != "" && !ok && slices.Contains(prog.OldPrototype, id)
	approveNow := o.Approve
	feedback := o.Feedback
	if file != "" && feedback == "" && o.Redo == NarrativeStep(id) { // its agent failed on the page, and starts again
		if feedback, err = unfinishedNarrative(o.Layout, id, file); err != nil {
			return false, err
		}
	}
	note := "" // what to know before the answer; the page shows it
	if file != "" && feedback == "" {
		if ok {
			fmt.Fprintf(o.Stdout, "%s is approved (by %s at %s). To change it: `gh optivem use-case narrative %s --feedback \"...\"`\n", id, a.By, a.At, id)
			return true, sayUseCaseUncommitted(o, prog, id)
		}
		if a != nil {
			note = fmt.Sprintf("%s changed since its approval by %s at %s, so it needs your approval again.", id, a.By, a.At)
		} else if why := prog.kickoffApprovalGone(); why != "" {
			note = fmt.Sprintf("%s needs your approval: %s.", id, why)
		}
		if note != "" {
			fmt.Fprintln(o.Stdout, note)
		}
		if old && approveNow {
			return false, fmt.Errorf("%s was written from an earlier prototype, so --approve does not take it; bring it in line with `gh optivem use-case narrative %s --feedback \"...\"`, or review and approve it in a terminal without --approve", id, id)
		}
		if old {
			from := fmt.Sprintf("%s was written from an earlier prototype. Check that it fits the new one; your feedback, here or with `--feedback \"...\"`, changes it.", id)
			fmt.Fprintln(o.Stdout, from)
			note = strings.TrimSpace(note + "\n" + from)
		}
		if _, err := parseUseCase(o.Layout, id, file); err != nil {
			return false, err
		}
	} else {
		if approveNow {
			fmt.Fprintf(o.Stdout, "--approve is not used in this run: it approves only text that was there before, and %s is written now.\n", id)
			approveNow = false
		}
		if file, err = writeNarrative(ctx, o, prog, id, file, feedback); err != nil {
			return false, err
		}
	}
	return reviewNarrative(ctx, o, prog, id, file, cmd, note, approveNow)
}

// useCaseVars are the variables of an agent that works on one use case. file is
// its narrative, "" when it is not written yet.
func useCaseVars(l Layout, id, file, feedback string) map[string]string {
	vars := agentVars(l, feedback)
	vars[useCaseVar] = id
	vars["use-case-path"] = file
	vars["stories-dir"] = useCaseDrafts(id)
	vars["existing-use-case"] = "It does not exist yet."
	if file != "" {
		vars["existing-use-case"] = fmt.Sprintf("It exists: change `%s` as the feedback asks and keep the rest. A criterion whose number is missing there is built already and was deleted on purpose: don't add it back, and give a new criterion a number above every one in the file and in the output of `gh optivem spec generate --use-case %s`.", file, id)
	}
	return vars
}

// refuseUnclearSample stops at a file that may be the user's use case or a
// changed copy of the shop sample: only the user can tell.
func refuseUnclearSample(l Layout, file string) error {
	if file != l.sampleUseCaseFile() {
		return nil
	}
	origin, err := sampleFileOrigin(l)
	if err != nil || origin != originUnclear {
		return err
	}
	return fmt.Errorf("%s may be yours or the shop sample's: it has text of the sample, but was changed. It was left as it is. To keep it, rename it, e.g. to %s-order.md; if you don't need it, delete it. Then run the command again", file, narrativeID(file))
}

// writeNarrative runs the use case writer for one use case and returns the
// file it wrote. file is the narrative there is, "" for none.
func writeNarrative(ctx context.Context, o Options, prog *Progress, id, file, feedback string) (string, error) {
	l := o.Layout
	if id == narrativeID(sampleUseCaseName) { // the samples use this id
		if err := prepareSampleUseCases(l); err != nil {
			return "", err
		}
	} else if err := renumberGreetingSample(l); err != nil {
		return "", err
	}
	old := slices.Contains(prog.OldPrototype, id)
	told := feedback
	if old && file != "" {
		told = "The prototype changed after this use case was written: bring it in line with the current one.\n\n" + feedback
	}
	vars := useCaseVars(l, id, file, told)
	sayAgentRuns(o, AgentUseCaseWriter, feedback)
	if err := o.Agents.Run(withNotices(ctx, o.Stdout), AgentUseCaseWriter, vars); err != nil {
		return "", err
	}
	if old {
		prog.clearOldPrototype(id)
		if err := prog.Save(l); err != nil {
			return "", err
		}
	}
	existed := file != ""
	file, err := useCaseFile(l, id)
	if err != nil {
		return "", err
	}
	if file == "" {
		return "", fmt.Errorf("the %s agent wrote no %s/%s-<slug>.md; run the command again", AgentUseCaseWriter, l.UseCasesRel(), id)
	}
	uc, err := parseUseCase(l, id, file)
	if err == nil && len(uc.Criteria) == 0 && !existed {
		err = fmt.Errorf("%s has no %s.M acceptance criteria; run `gh optivem use-case narrative %s --feedback \"add the acceptance criteria\"`", file, id, id)
	}
	return file, err
}

// reviewNarrative is the checkpoint of one use case. note is what to know before
// the first answer.
func reviewNarrative(ctx context.Context, o Options, prog *Progress, id, file, cmd, note string, approveNow bool) (bool, error) {
	for {
		data, err := os.ReadFile(o.Layout.Abs(file))
		if err != nil {
			return false, err
		}
		if o.Reviewer == nil {
			fmt.Fprintf(o.Stdout, "\n%s (%s):\n\n%s\n\n", id, file, strings.TrimSpace(string(data)))
		} else { // the page shows it
			fmt.Fprintf(o.Stdout, "\nReview %s (%s).\n", id, file)
		}
		if err := sayChatGoes(o, NarrativeStep(id)); err != nil {
			return false, err
		}
		var shown []string
		if o.commitsOnApproval() {
			if shown, err = useCaseFilesToApprove(o, prog, id); err != nil {
				return false, err
			}
			fmt.Fprintf(o.Stdout, "Approving commits these files (they are not pushed):\n%s\n", fileList(o.Layout, shown))
		}
		if approveNow {
			return true, approveUseCase(o, prog, id, file)
		}
		if !o.canAsk() {
			fmt.Fprintf(o.Stdout, "Review it, then run `%s --approve` to approve it, or `%s --feedback \"...\"` to change it.\n", cmd, cmd)
			return false, nil
		}
		reply, err := askReview(ctx, o, Review{Phase: NarrativeStep(id), UseCase: id, Files: shown, Problem: note})
		if err != nil {
			return false, err
		}
		note = ""
		switch reply.Answer {
		case AnswerApprove:
			if o.Reviewer != nil { // it takes an approval only of the version it shows, which can be a newer one
				if data, err = os.ReadFile(o.Layout.Abs(file)); err != nil {
					return false, err
				}
			}
			same, err := stillUnderReview(o, prog, id, file, data, shown)
			if err != nil {
				return false, err
			}
			if same {
				return true, approveUseCase(o, prog, id, file)
			}
			fmt.Fprintln(o.Stdout, "Nothing is approved yet: the files changed while you were reviewing.")
		case AnswerFeedback:
			if file, err = writeNarrative(ctx, o, prog, id, file, reply.Feedback); err != nil {
				return false, err
			}
		default:
			fmt.Fprintf(o.Stdout, "Stopped. Re-run `%s` to continue.\n", cmd)
			return false, nil
		}
	}
}

// stillUnderReview reports whether the narrative and the files to commit are
// the ones the user saw.
func stillUnderReview(o Options, prog *Progress, id, file string, seen []byte, shown []string) (bool, error) {
	now, err := os.ReadFile(o.Layout.Abs(file))
	if err != nil || string(now) != string(seen) {
		return false, err
	}
	if !o.commitsOnApproval() {
		return true, nil
	}
	files, err := useCaseFilesToApprove(o, prog, id)
	return err == nil && slices.Equal(files, shown), err
}

func approveUseCase(o Options, prog *Progress, id, file string) error {
	if o.User == "" {
		return errNoApprover
	}
	if o.commitsOnApproval() {
		err := refuseIgnored(o, PhaseDiagram)
		if err == nil {
			var ignored []string
			if ignored, err = o.Commits.Ignored([]string{file}); err == nil && len(ignored) > 0 {
				err = errors.New(sayIgnored(ignored) + ", then answer again")
			}
		}
		if err != nil {
			return fmt.Errorf("%s is not approved: %w", id, err)
		}
	}
	if err := prog.ApproveUseCase(o.Layout, id, file, o.User, o.Now()); err != nil {
		return err
	}
	undo, err := removeApprovedChat(o.Layout, NarrativeStep(id))
	if err != nil {
		return err
	}
	if err := prog.Save(o.Layout); err != nil {
		return errors.Join(err, undo())
	}
	fmt.Fprintf(o.Stdout, "Approved %s (recorded in %s).\n", id, ProgressFile)
	if o.Commits == nil {
		return nil
	}
	files, err := useCaseFiles(o, prog, id)
	if err != nil {
		return err
	}
	if o.NoCommit {
		fmt.Fprintf(o.Stdout, "Not committed (--no-commit). Files left to commit:\n%s", fileList(o.Layout, files))
		return nil
	}
	return commitApproved(o, id, files)
}

// sayUseCaseUncommitted names the files of an approved use case that no commit
// holds, e.g. after a commit that failed.
func sayUseCaseUncommitted(o Options, prog *Progress, id string) error {
	if !o.commitsOnApproval() {
		return nil
	}
	files, err := useCaseFiles(o, prog, id)
	if err == nil && len(files) > 0 {
		fmt.Fprintf(o.Stdout, "Approved, but not committed yet. Commit these files yourself:\n%s", fileList(o.Layout, files))
	}
	return err
}

// useCaseFilesToApprove lists the files that approving the use case commits.
// The approval changes the progress file, so that one is always in, and it can
// remove the chat (withApprovedChat).
func useCaseFilesToApprove(o Options, prog *Progress, id string) ([]string, error) {
	files, err := useCaseFiles(o, prog, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(files, ProgressFile) {
		files = append(files, ProgressFile)
	}
	files, err = withApprovedChat(o, files, NarrativeStep(id))
	slices.Sort(files)
	return files, err
}

// useCaseFiles lists the uncommitted files an approval of the use case covers,
// sorted: its narrative, what was approved before it, and the renumbering of
// the greeting sample. Another use case that is not approved is never in. With
// no id it is only what is approved already.
func useCaseFiles(o Options, prog *Progress, id string) ([]string, error) {
	failed := func(err error) ([]string, error) {
		return nil, fmt.Errorf("list the approved files to commit: %w", err)
	}
	l := o.Layout
	files, err := phaseFiles(o, PhaseDiagram)
	if err != nil {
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
		switch {
		case path.Dir(f) == l.UseCasesRel() && narrativeNameRe.MatchString(path.Base(f)):
			owner := narrativeID(f)
			if owner != id {
				file, err := useCaseFile(l, owner)
				if err != nil || file == "" {
					continue // not an approved one
				}
				if _, ok, err := prog.useCaseApproval(l, owner, file); err != nil {
					return failed(err)
				} else if !ok {
					continue
				}
			}
			files = append(files, f)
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

// draftState is the content of draftStateFile.
type draftState struct {
	// Approval is the approval of the narrative the drafts were made from.
	Approval Approval `yaml:"approval"`
	// Created maps each draft file whose ticket exists to the ticket's id.
	Created map[string]string `yaml:"created,omitempty"`
	// Finished lists the draft files whose ticket also has its status and is
	// linked to the version.
	Finished []string `yaml:"finished,omitempty"`
	// Version is the version of the use case the tickets are for; 0 before the
	// first ticket, and on a tracker without versions.
	Version int `yaml:"version,omitempty"`
	// Epic is the issue number of that version's epic: a list of issues may not
	// have a new one yet.
	Epic int `yaml:"epic,omitempty"`
}

// uncreated counts the drafts of the use case that have no ticket yet.
func (s draftState) uncreated(l Layout, id string) (int, error) {
	entries, err := os.ReadDir(l.Abs(useCaseDrafts(id)))
	if err != nil {
		return 0, fmt.Errorf("read the story drafts of %s: %w", id, err)
	}
	n := 0
	for _, e := range entries {
		if draftNameRe.MatchString(e.Name()) && s.Created[e.Name()] == "" {
			n++
		}
	}
	return n, nil
}

func (s draftState) save(l Layout, id string) error {
	data, err := yaml.Marshal(s)
	if err == nil {
		err = replaceFile(l.Abs(useCaseDrafts(id)+"/"+draftStateFile), data)
	}
	if err != nil {
		return fmt.Errorf("write the state of the %s story drafts: %w", id, err)
	}
	return nil
}

// loadDraftState returns the state of the use case's drafts; ok is false when
// there is none: no drafts, or the agent did not finish them.
func loadDraftState(l Layout, id string) (s draftState, ok bool, err error) {
	data, err := os.ReadFile(l.Abs(useCaseDrafts(id) + "/" + draftStateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	if err == nil {
		err = yaml.Unmarshal(data, &s)
	}
	if err != nil {
		return s, false, fmt.Errorf("read the state of the %s story drafts: %w", id, err)
	}
	return s, true, nil
}

// loadUseCaseDrafts reads and validates the drafts of one use case: together
// they cover each of its criteria, and none names another use case.
func loadUseCaseDrafts(l Layout, id string, criteria map[string]bool) ([]StoryDraft, error) {
	drafts, err := loadDrafts(l, useCaseDrafts(id), criteria, id+" that is still to be built", func(d StoryDraft) []string {
		var problems []string
		for _, ref := range uniqueSorted(useCaseRefRe.FindAllString(d.Title+"\n"+d.Body, -1)) {
			if ref != id {
				problems = append(problems, fmt.Sprintf("%s: names %s, but these are the stories of %s only", d.File, ref, id))
			}
		}
		return problems
	})
	if err != nil {
		return nil, fmt.Errorf("%w\nFix the files in %s, or delete that folder to have them written again, then run `gh optivem use-case stories %s`", err, useCaseDrafts(id), id)
	}
	return drafts, nil
}

// openStoriesOf lists the open story tickets that cover a criterion of the use
// case.
func openStoriesOf(ctx context.Context, o Options, id string) ([]Created, error) {
	open, err := o.Publisher.Open(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(open), func(c Created) bool {
		return !slices.ContainsFunc(c.Covers, func(criterion string) bool { return strings.HasPrefix(criterion, id+".") })
	}), nil
}

// refuseOpenStories is the refusal to write stories while others are open.
func refuseOpenStories(id string, open []Created) error {
	var b strings.Builder
	for _, c := range open {
		fmt.Fprintf(&b, "  %s %s\n", c.ID, c.Title)
	}
	return fmt.Errorf("%s already has open stories:\n%sBuild them first, starting with `gh optivem implement %s`", id, b.String(), open[0].ID)
}

// approvedForStories returns the narrative, its approval and its criteria that
// are not built yet, or refuses. Building a story deletes its criteria from the
// narrative, so the ones left there are the ones to build.
func approvedForStories(ctx context.Context, o Options, prog *Progress, id string) (file string, a Approval, criteria map[string]bool, err error) {
	next := fmt.Sprintf("run `gh optivem use-case narrative %s` first", id)
	refuse := func(format string, args ...any) (string, Approval, map[string]bool, error) {
		return "", Approval{}, nil, fmt.Errorf(format, args...)
	}
	if file, err = useCaseFile(o.Layout, id); err != nil {
		return refuse("%w", err)
	}
	if file == "" {
		return refuse("%s is not written yet; %s", id, next)
	}
	recorded, ok, err := prog.useCaseApproval(o.Layout, id, file)
	switch {
	case err != nil:
		return refuse("%w", err)
	case recorded == nil && prog.kickoffApprovalGone() == "":
		return refuse("%s is not approved yet; %s", id, next)
	case !ok:
		// A story being built changes the narrative too, and then the stories
		// come first.
		open, err := openStoriesOf(ctx, o, id)
		if err != nil {
			return refuse("%w", err)
		}
		if len(open) > 0 {
			return refuse("%w", refuseOpenStories(id, open))
		}
		if recorded == nil {
			return refuse("%s is not approved: %s; %s", id, prog.kickoffApprovalGone(), next)
		}
		return refuse("%s changed since its approval by %s at %s; %s to approve it again", id, recorded.By, recorded.At, next)
	}
	uc, err := parseUseCase(o.Layout, id, file)
	if err != nil {
		return refuse("%w", err)
	}
	return file, *recorded, spec.CriterionIDs([]spec.UseCase{uc}), nil
}

// RunUseCaseStories writes the stories of one approved use case, shows them,
// and creates their tickets once the user confirmed.
func RunUseCaseStories(ctx context.Context, o Options, id string) error {
	o = withRunDefaults(o)
	if o.Publisher == nil {
		return errors.New("no tracker configured: cannot create stories")
	}
	closeDoneVersions(ctx, o)
	if err := linkOpenStories(ctx, o, id); err != nil {
		return err
	}
	prog, err := loadUseCaseProgress(o)
	if err != nil {
		return err
	}
	file, approval, criteria, err := approvedForStories(ctx, o, prog, id)
	if err != nil {
		return err
	}
	state, current, err := loadDraftState(o.Layout, id)
	if err != nil {
		return err
	}
	if current && state.Approval != approval {
		left, err := state.uncreated(o.Layout, id)
		if err != nil {
			return err
		}
		old := state
		state, current = draftState{}, false
		if left > 0 { // its version still lacks stories
			state.Version, state.Epic = old.Version, old.Epic
		}
	}
	var drafts []StoryDraft
	if current {
		if drafts, err = loadUseCaseDrafts(o.Layout, id, criteria); err != nil {
			return err
		}
	}
	open, err := checkOpenStories(ctx, o, id, drafts, &state)
	if err != nil {
		return err
	}
	if current && state.Version > 0 {
		left, err := state.uncreated(o.Layout, id)
		if err == nil && left == 0 {
			open, err = openByNumber(ctx, o, state, open)
		}
		switch {
		case err != nil:
			return err
		case left == 0 && len(open) == 0: // created and closed, so nothing is left to do with them
			state, current, drafts = draftState{}, false, nil
		case left == 0 && o.NextVersion:
			return refuseOpenStories(id, open)
		}
	}
	if !current && len(criteria) == 0 {
		return fmt.Errorf("%s has no criteria left to build; to add behaviour, run `gh optivem use-case narrative %s --feedback \"...\"` first", id, id)
	}
	version, err := planVersion(ctx, o, id, file, state)
	if err != nil {
		return err
	}
	if !current {
		if err := setAsideUseCaseDrafts(o, id); err != nil {
			return err
		}
		if err := writeStories(ctx, o, id, file); err != nil {
			return err
		}
		state = draftState{Approval: approval, Version: state.Version, Epic: state.Epic}
		if err := state.save(o.Layout, id); err != nil {
			return err
		}
		if drafts, err = loadUseCaseDrafts(o.Layout, id, criteria); err != nil {
			return err
		}
	}
	return createUseCaseStories(ctx, o, id, drafts, state, version)
}

// checkOpenStories refuses when the use case has open stories other than the
// tickets already created from these drafts. A ticket with the title of a draft
// is that draft's: the command was stopped before it could note it. own are the
// open ones of these drafts.
func checkOpenStories(ctx context.Context, o Options, id string, drafts []StoryDraft, state *draftState) (own []Created, err error) {
	open, err := openStoriesOf(ctx, o, id)
	if err != nil {
		return nil, err
	}
	var noted []string
	for _, ticket := range state.Created {
		noted = append(noted, ticket)
	}
	var others []Created
	for _, c := range open {
		if slices.Contains(noted, c.ID) {
			own = append(own, c)
			continue
		}
		i := slices.IndexFunc(drafts, func(d StoryDraft) bool { return d.Title == c.Title && state.Created[d.File] == "" })
		if i < 0 {
			others = append(others, c)
			continue
		}
		state.note(drafts[i].File, c.ID)
		own = append(own, c)
	}
	if len(others) > 0 {
		return nil, refuseOpenStories(id, others)
	}
	return own, nil
}

func (s *draftState) note(file, ticket string) {
	if s.Created == nil {
		s.Created = map[string]string{}
	}
	s.Created[file] = ticket
}

// setAsideUseCaseDrafts moves drafts that don't belong to the narrative's
// latest approval away, and says so.
func setAsideUseCaseDrafts(o Options, id string) error {
	dir := useCaseDrafts(id)
	aside := StoriesDraft + "-old-" + o.Now().UTC().Format("20060102-150405.000") + "-" + id
	err := os.Rename(o.Layout.Abs(dir), o.Layout.Abs(aside))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("move the old story drafts aside (is a file in %s open?): %w", dir, err)
	}
	fmt.Fprintf(o.Stdout, "The story drafts of %s are unfinished, all created already, or from before its latest approval: moved to %s, and written again.\n", id, aside)
	return nil
}

func writeStories(ctx context.Context, o Options, id, file string) error {
	vars := useCaseVars(o.Layout, id, file, "")
	sayAgentRuns(o, AgentStoryWriter, "")
	if err := o.Agents.Run(withNotices(ctx, o.Stdout), AgentStoryWriter, vars); err != nil {
		return err
	}
	// Without any draft there is no folder to put the state in.
	_, err := draftFileNames(o.Layout.Abs(useCaseDrafts(id)), useCaseDrafts(id))
	if err != nil {
		return fmt.Errorf("the %s agent wrote nothing: %w; run `gh optivem use-case stories %s` again", AgentStoryWriter, err, id)
	}
	return nil
}

// finishStories sets the status and the version of the tickets that exist
// without them: the command that created them failed or was stopped in between.
func finishStories(ctx context.Context, o Options, id string, drafts []StoryDraft, state *draftState, version *storyVersion) error {
	for _, d := range drafts {
		ticket := state.Created[d.File]
		if ticket == "" || slices.Contains(state.Finished, d.File) {
			continue
		}
		if err := version.ensure(ctx, o, state); err != nil {
			return err
		}
		err := o.Publisher.Finish(ctx, ticket)
		if err == nil {
			if err := version.link(ctx, ticket); err != nil {
				return fmt.Errorf("story %s (%s) exists, but is not in its version: %w; fix the cause, then run `gh optivem use-case stories %s` again", ticket, d.Title, err, id)
			}
			state.Finished = append(state.Finished, d.File)
			err = state.save(o.Layout, id)
		}
		if err != nil {
			return fmt.Errorf("story %s (%s) exists, but its status is not set: %w; fix the cause, then run `gh optivem use-case stories %s` again", ticket, d.Title, err, id)
		}
	}
	return nil
}

// createUseCaseStories shows the drafts, asks, and creates the tickets that
// don't exist yet. Each one is noted at once, so a run after a failure
// continues with the rest.
func createUseCaseStories(ctx context.Context, o Options, id string, drafts []StoryDraft, state draftState, version *storyVersion) error {
	if err := finishStories(ctx, o, id, drafts, &state, version); err != nil {
		return err
	}
	var todo []StoryDraft
	for _, d := range drafts {
		if state.Created[d.File] == "" {
			todo = append(todo, d)
		}
	}
	if done := len(drafts) - len(todo); done > 0 {
		fmt.Fprintf(o.Stdout, "%d of the %d stories of %s are in the tracker already.\n", done, len(drafts), id)
	}
	if len(todo) > 0 {
		for i, d := range todo {
			fmt.Fprintf(o.Stdout, "\n--- Story %d of %d: %s (covers %s)\n\n%s", i+1, len(todo), d.Title, strings.Join(d.Covers, ", "), d.Body)
		}
		fmt.Fprintf(o.Stdout, "\n%d stories of %s%s ready to create, in build order. The drafts are in %s.\n", len(todo), id, version.in(), useCaseDrafts(id))
		if o.Confirm != nil {
			ok, err := o.Confirm(createStoriesQuestion)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("no stories created; edit the drafts in %s, or delete that folder to have them written again, then run `gh optivem use-case stories %s` in a terminal", useCaseDrafts(id), id)
			}
		}
		if err := version.ensure(ctx, o, &state); err != nil {
			return err
		}
	}
	for i, d := range todo {
		draft := d.File
		d.File = strings.ToLower(id) + "-" + d.File // a markdown board names the ticket after it
		created, err := o.Publisher.Publish(ctx, []StoryDraft{d})
		for _, c := range created {
			fmt.Fprintf(o.Stdout, "Created %s %s\n", c.ID, c.Title)
			state.note(draft, c.ID)
			if version != nil { // noted before the link, so a stop there loses no story
				err = errors.Join(err, state.save(o.Layout, id))
			}
			if err == nil {
				err = version.link(ctx, c.ID)
			}
			if err == nil {
				state.Finished = append(state.Finished, draft)
			}
			err = errors.Join(err, state.save(o.Layout, id))
		}
		if err != nil {
			made := i + len(created)
			return fmt.Errorf("%d of %d stories created, then: %w; fix the cause, then run `gh optivem use-case stories %s` again to create the rest", made, len(todo), err, id)
		}
	}
	if err := os.RemoveAll(o.Layout.Abs(useCaseDrafts(id))); err != nil {
		return fmt.Errorf("every story of %s is created, but the drafts could not be removed; delete %s yourself: %w", id, useCaseDrafts(id), err)
	}
	if first := state.Created[drafts[0].File]; first != "" {
		fmt.Fprintf(o.Stdout, "Next, build them one at a time, in this order. Start with `gh optivem implement %s`\n", first)
	}
	return nil
}
