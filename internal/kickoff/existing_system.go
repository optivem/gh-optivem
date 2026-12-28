package kickoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/spec"
)

// Kickoff of an existing system. Its first drafts come from the code, and the use
// cases that were there before stay as they are. Everything after a draft is the
// same as for a new product, and doesn't know where the draft came from.

// StartQuestion is asked once, before anything else.
const StartQuestion = "New product or existing system?"

const startAnswers = `  n            new product: you describe it, and the drafts come from your answers
  e            existing system: the drafts come from the code, and you correct them
  Enter        stop for now
> `

// existing reports whether the user said that the system is there already.
func (p *Progress) existing() bool { return p.ExistingSystem != nil && *p.ExistingSystem }

// chooseStart records what kickoff starts from: as given with a flag, or as the
// user answers. It asks once, and only while there is no description: that is the
// first thing made after the answer.
func chooseStart(o Options, prog *Progress) (stop bool, err error) {
	if o.ExistingSystem != nil {
		return false, recordStart(o, prog, *o.ExistingSystem)
	}
	if prog.ExistingSystem != nil {
		return false, nil
	}
	if _, there, err := readDescription(o.Layout); err != nil || there {
		return false, err
	}
	o.at(PhaseDescription)
	if !o.canAsk() {
		fmt.Fprintln(o.Stdout, "Nobody is there to ask, so this is taken as a new product. For an existing system, add --existing-system.")
		return false, nil
	}
	ask := o.AskExisting
	if ask == nil {
		ask = func() (bool, bool, error) { return askStart(o) }
	}
	existing, stop, err := ask()
	if err != nil {
		return false, err
	}
	if stop {
		fmt.Fprintln(o.Stdout, "Stopped. Re-run `gh optivem kickoff` to continue.")
		return true, nil
	}
	return false, recordStart(o, prog, existing)
}

// askStart asks StartQuestion in the terminal until the answer is clear.
func askStart(o Options) (existing, stop bool, err error) {
	for {
		fmt.Fprint(o.Stdout, StartQuestion+"\n"+startAnswers)
		line, err := readAnswer(o)
		if err != nil {
			return false, false, err
		}
		switch strings.ToLower(line) {
		case "":
			return false, true, nil
		case "n", "new", "new product":
			return false, false, nil
		case "e", "existing", "existing system":
			return true, false, nil
		}
		fmt.Fprintf(o.Stdout, "Sorry, I did not understand %q. Please choose one of these:\n\n", line)
	}
}

// recordStart saves the answer, and for an existing system the use cases that
// are there now.
func recordStart(o Options, prog *Progress, existing bool) error {
	if prog.ExistingSystem != nil && *prog.ExistingSystem == existing {
		return nil
	}
	next := *prog
	next.ExistingSystem, next.ExistingUseCases, next.UseCasesToDraft = &existing, nil, false
	if existing {
		var err error
		if next.ExistingUseCases, err = useCasesThere(o.Layout); err != nil {
			return fmt.Errorf("read the use cases that are there already: %w", err)
		}
		there, err := fileExists(o.Layout.Abs(o.Layout.DiagramFile()))
		if err != nil {
			return err
		}
		if there {
			ok, err := prog.stillApproved(o.Layout, PhaseDiagram)
			if err != nil {
				return err
			}
			next.UseCasesToDraft = !ok
		}
	}
	if err := next.Save(o.Layout); err != nil {
		return err
	}
	*prog = next
	what := "a new product"
	if existing {
		what = "an existing system"
		if n := len(next.ExistingUseCases); n > 0 {
			what += fmt.Sprintf(". Use cases that are there already: %d", n)
		}
	}
	fmt.Fprintf(o.Stdout, "Noted in %s: this is %s.\n", ProgressFile, what)
	return nil
}

// useCasesThere are the use cases of the diagram, and the written ones it lacks.
func useCasesThere(l Layout) (map[string]spec.ExistingUseCase, error) {
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out := spec.ParseExistingUseCases(string(data))
	files, err := narrativeFiles(l)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		id := narrativeID(l.narrativeRel(f))
		if _, listed := out[id]; !listed {
			title := spec.Parse(l.narrativeRel(f), string(data)).Title
			if title == "" {
				return nil, fmt.Errorf("%s has no title in its front matter; add `title: <title>`, then run `gh optivem kickoff` again", l.narrativeRel(f))
			}
			out[id] = spec.ExistingUseCase{Title: title}
		}
	}
	return out, nil
}

// existingIDs are the use cases from before kickoff, by number.
func (p *Progress) existingIDs() []string {
	return slices.SortedFunc(maps.Keys(p.ExistingUseCases), spec.CompareUseCaseIDs)
}

// ExistingUseCases are the numbers of the use cases from before kickoff.
func ExistingUseCases(l Layout) ([]string, error) {
	prog, err := LoadProgress(l)
	if err != nil {
		return nil, err
	}
	return prog.existingIDs(), nil
}

// existingProblems say which use cases from before kickoff the diagram changes or
// lacks, and which new ones don't continue the numbering.
func (p *Progress) existingProblems(l Layout) ([]string, error) {
	ids := p.existingIDs()
	if len(ids) == 0 {
		return nil, nil
	}
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	now := spec.ParseExistingUseCases(string(data))
	var out []string
	for _, id := range ids {
		was := p.ExistingUseCases[id]
		u, there := now[id]
		if !there {
			out = append(out, fmt.Sprintf("%s %s was there before kickoff, and is missing.", id, was.Title))
		} else if changed := was.Changed(u); changed != "" {
			out = append(out, fmt.Sprintf("%s %s was there before kickoff, and has to stay as it is: %s.", id, was.Title, changed))
		}
	}
	last := ids[len(ids)-1]
	for _, id := range slices.SortedFunc(maps.Keys(now), spec.CompareUseCaseIDs) {
		if _, was := p.ExistingUseCases[id]; !was && spec.CompareUseCaseIDs(id, last) < 0 {
			out = append(out, fmt.Sprintf("%s %s is new, so its number has to come after %s.", id, now[id].Title, last))
		}
	}
	return out, nil
}

// keepingUseCases runs the diagram's agent, and refuses what it wrote when that
// does not keep the use cases from before kickoff: the file is put back.
func keepingUseCases(l Layout, prog *Progress, run func() error) error {
	file := l.Abs(l.DiagramFile())
	before, err := os.ReadFile(file)
	there := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := run(); err != nil {
		return err
	}
	problems, err := prog.existingProblems(l)
	if err != nil {
		return err
	}
	if len(problems) == 0 {
		if !prog.UseCasesToDraft {
			return nil
		}
		prog.UseCasesToDraft = false
		return prog.Save(l)
	}
	refused := fmt.Errorf("what the %s agent wrote is refused, and %s is as it was before: %s Run it again. To change one of them on purpose, change it under `existing-use-cases` in %s first",
		AgentDiagramWriter, l.DiagramFile(), strings.Join(problems, " "), ProgressFile)
	if there {
		err = replaceFile(file, before)
	} else if err = os.Remove(file); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return errors.Join(refused, fmt.Errorf("put %s back: %w", l.DiagramFile(), err))
	}
	return refused
}

// sayExistingUseCases names them before the approval of the diagram.
func sayExistingUseCases(o Options, prog *Progress, ph Phase) {
	if ph != PhaseDiagram || len(prog.ExistingUseCases) == 0 {
		return
	}
	var names []string
	for _, id := range prog.existingIDs() {
		names = append(names, id+" "+prog.ExistingUseCases[id].Title)
	}
	fmt.Fprintf(o.Stdout, "These use cases existed before kickoff, and stay as they are: %s\n", strings.Join(names, ", "))
}

// draftDescription has the description of an existing system drafted from the
// code, asks for what the code can't tell, and writes both to ProductFile. Until
// then the draft is only local run data, so a stop loses nothing.
func draftDescription(ctx context.Context, o Options) (stop bool, err error) {
	d, err := readDescriptionDraft(o.Layout)
	if err != nil {
		return false, err
	}
	if d == nil {
		if err := makeRunDataDir(o.Layout); err != nil {
			return false, err
		}
		sayAgentRuns(o, AgentDescriber, "")
		if err := o.Agents.Run(withNotices(ctx, o.Stdout), AgentDescriber, agentVars(o.Layout, "")); err != nil {
			return false, err
		}
		if d, err = readDescriptionDraft(o.Layout); err != nil {
			return false, err
		}
		if d == nil {
			return false, fmt.Errorf("the %s agent wrote no %s; run `gh optivem kickoff` again", AgentDescriber, DescriptionDraft)
		}
	}
	ask := o.CompleteDraft
	if ask == nil && o.Interactive {
		ask = func(d Description) (Description, bool, error) { return completeDraft(o, d) }
	}
	if ask == nil {
		fmt.Fprintf(o.Stdout, "The description is drafted from the code, in %s. The code can't tell why the system exists and what is out of scope: add both to that file, then run `gh optivem kickoff --description-file %s`. Or run `gh optivem kickoff` in a terminal: it asks you.\n", DescriptionDraft, DescriptionDraft)
		return true, nil
	}
	done, stop, err := ask(*d)
	if err != nil {
		return false, err
	}
	if stop {
		fmt.Fprintln(o.Stdout, "Stopped. The draft is kept: re-run `gh optivem kickoff` to continue.")
		return true, nil
	}
	text, err := done.Text()
	if err != nil {
		return false, err
	}
	return false, CaptureDescription(o.Layout, DescriptionInput{Text: text})
}

// readDescriptionDraft is nil when there is no draft. One that can't be used is
// removed, so the next run makes it again.
func readDescriptionDraft(l Layout) (*Description, error) {
	data, err := os.ReadFile(l.Abs(DescriptionDraft))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d := ParseDescription(string(data))
	problem := errors.New("it does not have the headings of the description")
	if d != nil {
		problem = d.complete()
	}
	if problem != nil {
		return nil, errors.Join(fmt.Errorf("the draft of the description can't be used, so it was removed: %w; run `gh optivem kickoff` again to have it made again", problem), removeFile(l, DescriptionDraft))
	}
	return d, nil
}

// questionWhy is asked for an existing system: the code tells what the system is,
// and not why.
const questionWhy = "Why does it exist: what problem does it solve?"

// CheckCompleted is the check of a draft with the user's answers.
func CheckCompleted(d Description) error {
	if strings.TrimSpace(d.Why) == "" {
		return fmt.Errorf("the answer to %q is missing: the code can't tell", questionWhy)
	}
	text, err := d.Text()
	if err != nil {
		return err
	}
	return ValidateDescription(text)
}

// completeDraft shows the draft in the terminal and asks what the code can't tell.
func completeDraft(o Options, d Description) (_ Description, stop bool, err error) {
	text, err := d.Text()
	if err != nil {
		return d, false, err
	}
	fmt.Fprintf(o.Stdout, "\nThis is drafted from the code:\n\n%s\nTwo things are not in the code. Your answers complete the description.\n", text)
	p := prompter{in: o.in, w: o.Stdout}
	d.Why = p.until(func() (string, error) {
		answer := p.text("\n" + questionWhy + " (finish with an empty line)\n")
		return answer, errors.Join(required(answer), usableText(questionWhy, answer))
	})
	if p.err != nil {
		return d, false, fmt.Errorf("read the answers: %w", p.err)
	}
	if d.Why == "" { // the end of the input
		return d, true, nil
	}
	d.OutOfScope = p.until(func() (string, error) {
		answer := p.text("\n" + questionScope + " (optional; finish with an empty line)\n")
		return answer, usableText(questionScope, answer)
	})
	if p.err != nil {
		return d, false, fmt.Errorf("read the answers: %w", p.err)
	}
	return d, false, nil
}

// codeReader gives the agents that write a first draft the part of their prompt
// about the code of the existing system. The other agents get what they always do.
type codeReader struct {
	next   AgentDispatcher
	layout Layout
	code   []string
}

// readingCode is o with agents that draft from the code, for an existing system.
func (o Options) readingCode(prog *Progress) Options {
	if prog.existing() {
		o.Agents = codeReader{o.Agents, o.Layout, o.Code}
	}
	return o
}

func (a codeReader) Run(ctx context.Context, name string, vars map[string]string) error {
	part, err := a.part(name)
	if err != nil {
		return err
	}
	if part != "" {
		vars = maps.Clone(vars)
		vars[fromCodeVar] = part
	}
	return a.next.Run(ctx, name, vars)
}

// fromCodeVar is the agent variable with that part, "" for a new product.
const fromCodeVar = "from-code"

// draftsFromCode says, by agent, what it takes from the code.
var draftsFromCode = map[string]string{
	AgentDescriber:     "",
	AgentContextWriter: "Take the users from what the code lets each kind of user do (roles, permissions, menus), and the external systems from the clients, adapters, messages and scheduled jobs in it. Name in your final message where in the code you found each external system. Keep the names of the description when it has them.",
	AgentDiagramWriter: "Find the use cases through the entry points: pages, API endpoints, scheduled jobs and consumed messages. Entry points that serve one goal of the user are one use case. Code that no entry point reaches is none; name it in your final message.",
	AgentShortWriter:   "Trace the use case from its entry points through the code to each outcome: the main steps, and what the code refuses or handles when something goes wrong. Its screens exist already, so add the line `screens: unchanged`, unless the feedback asks for a changed or new screen.",
	AgentUseCaseWriter: "Complete the short narrative with the rules, limits, defaults, states and errors the code has, also where a rule below speaks of the mockup. Write one criterion for each path the code takes, with the values the code uses, seen from outside the system. Name behaviour that looks wrong to you in your final message, and still describe it as the code has it.",
}

func (a codeReader) part(name string) (string, error) {
	about, drafts := draftsFromCode[name]
	if !drafts {
		return "", nil
	}
	where := "in this repository"
	if len(a.code) > 0 {
		where = "in `" + strings.Join(a.code, "`, `") + "`"
	}
	text := "## The system exists already\n\nIts source code is " + where + ". Read what you need of it before you write, and never change it. The code is a source beside your inputs, so what it does is never invented. Describe what the system does today, not what it should do. Where a document says something else, follow the code and say so in your final message.\n"
	if about != "" {
		text += "\n" + about + "\n"
	}
	if name != AgentDiagramWriter {
		return text, nil
	}
	prog, err := LoadProgress(a.layout)
	if err != nil {
		return "", err
	}
	note, err := prog.existingNote(a.layout)
	return text + note, err
}

// existingNote tells the diagram's agent which use cases to keep.
func (p *Progress) existingNote(l Layout) (string, error) {
	ids := p.existingIDs()
	if len(ids) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("\nThese use cases were there before. Each has to be a row of your table, with exactly this number and title, also when you find no code for it:\n\n")
	for _, id := range ids {
		u := p.ExistingUseCases[id]
		var more []string
		if u.Priority != "" {
			more = append(more, "priority "+u.Priority)
		}
		if len(u.Needs) > 0 {
			more = append(more, "depends on "+strings.Join(u.Needs, ", "))
		}
		fmt.Fprintf(&b, "- %s %s", id, u.Title)
		if len(more) > 0 {
			fmt.Fprintf(&b, " (%s)", strings.Join(more, "; "))
		}
		b.WriteString("\n")
	}
	if there, err := fileExists(l.Abs(l.DiagramFile())); err != nil {
		return "", err
	} else if !there {
		fmt.Fprintf(&b, "\nThe file was deleted. When the list above has priorities or dependencies, write their sections again below your table: `%s` with a table `| Use case | Title | Priority | Why |`, and `%s` with one mermaid `flowchart LR` that has a node such as `UC-001[\"Title\"]` for each use case an arrow names, and an arrow such as `UC-001 -->|\"why\"| UC-002` when UC-002 depends on UC-001.\n",
			spec.UseCasePrioritiesHeading, spec.UseCaseDependenciesHeading)
	}
	fmt.Fprintf(&b, "\nAdd only the use cases that are missing, with numbers after %s. The file can have a table with other columns: write it again with the columns below. It can end with the sections `%s` and `%s`: leave each line of them as it is, below your table, and add a line for a new use case only when the section has one for the others. A run that changes or drops one of these use cases, its priority or its dependencies is refused.\n",
		ids[len(ids)-1], spec.UseCasePrioritiesHeading, spec.UseCaseDependenciesHeading)
	return b.String(), nil
}
