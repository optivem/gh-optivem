package kickoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/assets"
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
// user answers. It asks until there is an answer, and once. With nobody to ask,
// use cases that are there already are never taken for those of a new product.
func chooseStart(o Options, prog *Progress) (stop bool, err error) {
	if o.ExistingSystem != nil {
		return false, recordStart(o, prog, *o.ExistingSystem)
	}
	if prog.ExistingSystem != nil {
		return false, nil
	}
	o.at(PhaseDescription)
	if !o.canAsk() {
		there, err := useCasesThere(o.Layout)
		if err != nil {
			return false, err
		}
		if n := len(there.UseCases) + len(there.Unread); n > 0 {
			return false, fmt.Errorf("there are use cases already (%d, in %s), and nobody is there to ask whether the system exists already: run it again with `--existing-system` to keep them and draft from the code, or with `--existing-system=false` for a new product", n, o.Layout.UseCasesRel())
		}
		fmt.Fprintln(o.Stdout, "Nobody is there to ask, so this is taken as a new product. For an existing system, run `gh optivem kickoff --existing-system`.")
		return false, recordStart(o, prog, false)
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
	next.ExistingSystem, next.ExistingUseCases, next.UseCasesToDraft, next.ExistingNotes = &existing, nil, false, nil
	if existing {
		found, err := useCasesThere(o.Layout)
		if err != nil {
			return fmt.Errorf("read the use cases that are there already: %w", err)
		}
		if err := allRead(o.Layout, found); err != nil {
			return err
		}
		next.ExistingUseCases = found.UseCases
		there, err := fileExists(o.Layout.Abs(o.Layout.DiagramFile()))
		if err != nil {
			return err
		}
		if there {
			ok, err := prog.stillApproved(o.Layout, PhaseDiagram)
			if err != nil {
				return err
			}
			if next.UseCasesToDraft = !ok; !ok {
				next.ExistingNotes = found.Notes
			}
		}
	}
	if err := next.Save(o.Layout); err != nil {
		return err
	}
	*prog = next
	if !existing {
		fmt.Fprintf(o.Stdout, "Noted in %s: this is a new product.\n", ProgressFile)
		return nil
	}
	fmt.Fprintf(o.Stdout, "Noted in %s: this is an existing system.\n", ProgressFile)
	if len(prog.ExistingUseCases) > 0 {
		fmt.Fprintf(o.Stdout, "Use cases that are there already: %s\n", prog.existingNames())
	}
	for _, note := range prog.ExistingNotes {
		fmt.Fprintln(o.Stdout, note)
	}
	return nil
}

// allRead refuses use cases that would only be kept in part.
func allRead(l Layout, found spec.ExistingUseCases) error {
	var what []string
	if len(found.Unread) > 0 {
		what = append(what, fmt.Sprintf("it names %s without a title that can be read. Write each one at the start of a line of its own with its title, such as `- %s Place Order`, or as the first cell of a table row, such as `| %[2]s Place Order |`; or take the number out", strings.Join(found.Unread, ", "), found.Unread[0]))
	}
	if len(found.Conflicts) > 0 {
		what = append(what, strings.TrimSuffix(strings.Join(found.Conflicts, " "), ".")+". Leave one title")
	}
	if len(what) == 0 {
		return nil
	}
	return fmt.Errorf("the use cases in %s can't all be kept, so nothing was done: %s. Then run kickoff again", l.DiagramFile(), strings.Join(what, ". "))
}

// useCasesThere are the use cases of the diagram, and the written ones it lacks.
func useCasesThere(l Layout) (spec.ExistingUseCases, error) {
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return spec.ExistingUseCases{}, err
	}
	out := spec.ParseExistingUseCases(string(data))
	files, err := narrativeFiles(l)
	if err != nil {
		return out, err
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return out, err
		}
		id := narrativeID(l.narrativeRel(f))
		if _, listed := out.UseCases[id]; !listed {
			title := spec.Parse(l.narrativeRel(f), string(data)).Title
			if title == "" {
				return out, fmt.Errorf("%s has no title in its front matter; add `title: <title>`, then run `gh optivem kickoff` again", l.narrativeRel(f))
			}
			out.UseCases[id] = spec.ExistingUseCase{Title: title}
			out.Unread = slices.DeleteFunc(out.Unread, func(unread string) bool { return unread == id })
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
	now := spec.ParseListedUseCases(string(data))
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

const (
	// useCasesBefore holds the use case file from before its agent runs, empty when
	// there was none. It is there only during a run, so one that is left behind
	// belongs to a run that was cut off; the next start puts the file back.
	useCasesBefore = runDataDir + "/use-cases-before.md"
	// useCasesRefused is the pattern of the files with what was not taken over.
	useCasesRefused = "use-cases-refused-*.md"
)

// RefusedUseCases says why what the diagram's agent wrote was not taken over.
type RefusedUseCases struct{ error }

// keepingUseCases runs the diagram's agent of an existing system, and refuses
// what it wrote when that does not keep the use cases from before kickoff, also
// when the run failed: the file is put back. The rest of a file from before
// kickoff is put back by kickoff itself.
func keepingUseCases(l Layout, prog *Progress, run func() error) error {
	if !prog.existing() {
		return run()
	}
	before, err := readFileIfThere(l.Abs(l.DiagramFile()))
	if err != nil {
		return err
	}
	if err := WriteRunData(l, useCasesBefore, before); err != nil {
		return fmt.Errorf("keep a copy of %s before the agent runs: %w", l.DiagramFile(), err)
	}
	failure := run()
	refused, err := settleUseCases(l, prog, before, failure != nil)
	if err != nil {
		return errors.Join(failure, refused, fmt.Errorf("%s may not be as it was: %w. The file from before the run is %s; the next run of kickoff puts it back", l.DiagramFile(), err, useCasesBefore))
	}
	return errors.Join(failure, refused, removeFile(l, useCasesBefore))
}

// settleUseCases takes over what the agent wrote, or puts the file back. refused
// says why it did that.
func settleUseCases(l Layout, prog *Progress, before []byte, failed bool) (refused, err error) {
	problems, err := prog.existingProblems(l)
	if err != nil {
		return nil, err
	}
	now, err := readFileIfThere(l.Abs(l.DiagramFile()))
	if err != nil {
		return nil, err
	}
	changed := !bytes.Equal(before, now)
	switch {
	case failed && !changed:
		return nil, nil
	case len(problems) > 0:
		refused = fmt.Errorf("what the %s agent wrote is refused, and %s is as it was before: %s", AgentDiagramWriter, l.DiagramFile(), strings.Join(problems, " "))
	case failed: // it can be half of it, and lacks what kickoff itself puts back below
		refused = fmt.Errorf("what the %s agent wrote until then is not used, and %s is as it was before", AgentDiagramWriter, l.DiagramFile())
	default:
		if other := spec.OtherContent(string(before)); other != "" {
			if err := replaceFile(l.Abs(l.DiagramFile()), []byte(spec.WithOtherContent(string(now), other))); err != nil {
				return nil, err
			}
		}
		if !prog.UseCasesToDraft {
			return nil, nil
		}
		prog.UseCasesToDraft = false
		return nil, prog.Save(l)
	}
	aside, err := putBackUseCaseFile(l, before, now)
	if aside != "" {
		refused = fmt.Errorf("%w What it wrote is in %s", dotted(refused), aside)
	}
	if len(problems) > 0 {
		refused = fmt.Errorf("%w Run it again. To change one of them on purpose, change it under `existing-use-cases` in %s first", dotted(refused), ProgressFile)
	}
	return RefusedUseCases{refused}, err
}

// dotted is err as a sentence, so another one can follow.
func dotted(err error) error {
	if strings.HasSuffix(err.Error(), ".") {
		return err
	}
	return fmt.Errorf("%w.", err)
}

// putBackUseCaseFile makes the use case file as before again, and keeps now, what
// is in its place, in the file aside; "" when there is nothing to keep.
func putBackUseCaseFile(l Layout, before, now []byte) (aside string, err error) {
	if bytes.Equal(before, now) {
		return "", nil
	}
	if len(now) > 0 {
		f, err := os.CreateTemp(l.Abs(runDataDir), useCasesRefused)
		if err != nil {
			return "", err
		}
		_, err = f.Write(now)
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
		aside = runDataDir + "/" + filepath.Base(f.Name())
	}
	if len(before) == 0 {
		return aside, removeFile(l, l.DiagramFile())
	}
	return aside, replaceFile(l.Abs(l.DiagramFile()), before)
}

// putBackUseCases finishes a run of the diagram's agent that was cut off, e.g.
// by Ctrl+C: the use case file is again as it was before that run.
func putBackUseCases(o Options) error {
	l := o.Layout
	if there, err := fileExists(l.Abs(useCasesBefore)); err != nil || !there {
		return err
	}
	before, err := os.ReadFile(l.Abs(useCasesBefore))
	if err != nil {
		return err
	}
	prog, err := LoadProgress(l)
	if err != nil {
		return err
	}
	if !prog.existing() { // e.g. another git branch: it would replace another file
		return fmt.Errorf("a run of the %s agent was cut off, and %s holds the use cases from before it, but %s does not say any more that the system exists already. Nothing was changed: copy what you need from it, delete it, then run kickoff again", AgentDiagramWriter, useCasesBefore, ProgressFile)
	}
	now, err := readFileIfThere(l.Abs(l.DiagramFile()))
	if err != nil {
		return err
	}
	aside, err := putBackUseCaseFile(l, before, now)
	if err != nil {
		return fmt.Errorf("the last run of the %s agent was cut off, and %s could not be put back: %w. The file from before it is %s", AgentDiagramWriter, l.DiagramFile(), err, useCasesBefore)
	}
	if !bytes.Equal(before, now) {
		kept := ""
		if aside != "" {
			kept = " What was in its place is in " + aside + "."
		}
		fmt.Fprintf(o.Stdout, "The last run of the %s agent was cut off, so %s is again as it was before it.%s\n", AgentDiagramWriter, l.DiagramFile(), kept)
	}
	return removeFile(l, useCasesBefore)
}

// readFileIfThere is empty for a missing file.
func readFileIfThere(file string) ([]byte, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// sayExistingUseCases names them before the approval of the diagram.
func sayExistingUseCases(o Options, prog *Progress, ph Phase) {
	if ph != PhaseDiagram || len(prog.ExistingUseCases) == 0 {
		return
	}
	fmt.Fprintf(o.Stdout, "These use cases existed before kickoff, and stay as they are: %s\n", prog.existingNames())
}

func (p *Progress) existingNames() string {
	var names []string
	for _, id := range p.existingIDs() {
		names = append(names, id+" "+p.ExistingUseCases[id].Title)
	}
	return strings.Join(names, ", ")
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
	code   []CodeFolder
}

// CodeFolder is one part of the system's code on this computer.
type CodeFolder struct {
	Tier  string // its place in gh-optivem.yaml, such as system.backend
	Repo  string // owner/name
	Clone string // the folder of that repo
	Path  string // relative to Clone
}

func (c CodeFolder) dir() string { return filepath.Join(c.Clone, filepath.FromSlash(c.Path)) }

// inRepo reports whether the code is in the repo the agents work in.
func (c CodeFolder) inRepo(l Layout) bool {
	root, err := filepath.Abs(l.Root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, c.dir())
	return err == nil && filepath.IsLocal(rel)
}

type otherClonesKey struct{}

// otherClones are the other repos an agent reads the code in.
func otherClones(ctx context.Context) []string {
	dirs, _ := ctx.Value(otherClonesKey{}).([]string)
	return dirs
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
		var clones []string
		for _, c := range a.code {
			if !c.inRepo(a.layout) && !slices.Contains(clones, c.Clone) {
				clones = append(clones, c.Clone)
			}
		}
		ctx = context.WithValue(ctx, otherClonesKey{}, clones)
	}
	return a.next.Run(ctx, name, vars)
}

// fromCodeVar is the agent variable with that part, "" for a new product.
const fromCodeVar = "from-code"

// closingSections are what the final narrative of an existing system also has:
// what a person has to look at, and how the external systems answer today.
const closingSections = `
End the narrative with these two sections, in this order, each only when there is something for it:

- "## Suspicious behaviour": one bullet for each behaviour that looks wrong to you, as "- <behaviour>. Why: <one line>".
- "## External System Contract Criteria": what each external system that this use case calls answers, as the code relies on it. Name it exactly as under "external-systems:" in gh-optivem.yaml. The format is this:

`

// esccFormat is the format of the contract criteria, shared with the stories.
const esccFormat = "runtime/shared/escc-format.md"

// draftsFromCode says, by agent, what it takes from the code.
var draftsFromCode = map[string]string{
	AgentDescriber:     "",
	AgentContextWriter: "Take the users from what the code lets each kind of user do (roles, permissions, menus), and the external systems from the clients, adapters, messages and scheduled jobs in it. Name in your final message where in the code you found each external system. Keep the names of the description when it has them.",
	AgentDiagramWriter: "Find the use cases through the entry points: pages, API endpoints, scheduled jobs and consumed messages. Entry points that serve one goal of the user are one use case. Code that no entry point reaches is none; name it in your final message.",
	AgentShortWriter:   "Trace the use case from its entry points through the code to each outcome: the main steps, and what the code refuses or handles when something goes wrong. Its screens exist already, so add the line `screens: unchanged`, unless the feedback asks for a changed or new screen.",
	AgentUseCaseWriter: "Complete the short narrative with the rules, limits, defaults, states and errors the code has, also where a rule below speaks of the mockup. Write one criterion for each path the code takes, with the values the code uses, seen from outside the system. Describe behaviour that looks wrong to you as the code has it.",
}

func (a codeReader) part(name string) (string, error) {
	about, drafts := draftsFromCode[name]
	if !drafts {
		return "", nil
	}
	where, err := a.where()
	if err != nil {
		return "", err
	}
	text := "## The system exists already\n\nIts source code is " + where + "Read what you need of it before you write, and never change it. The code is a source beside your inputs, so what it does is never invented. Describe what the system does today, not what it should do. Where a document says something else, follow the code and say so in your final message.\n"
	if about != "" {
		text += "\n" + about + "\n"
	}
	if name == AgentUseCaseWriter {
		format, err := fs.ReadFile(assets.FS, esccFormat)
		if err != nil {
			return "", fmt.Errorf("kickoff: read %s: %w", esccFormat, err)
		}
		text += closingSections + string(format)
	}
	if name != AgentDiagramWriter {
		return text, nil
	}
	prog, err := LoadProgress(a.layout)
	if err != nil {
		return "", err
	}
	return text + prog.existingNote(), nil
}

// where names each part of the code with its repo and its folder, and refuses one
// that is not there.
func (a codeReader) where() (string, error) {
	if len(a.code) == 0 {
		return "in this repository. ", nil
	}
	text := "here:\n\n"
	for _, c := range a.code {
		dir := c.dir()
		if info, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
			fix := fmt.Sprintf("correct `%s` in gh-optivem.yaml", c.Tier)
			if there, err := fileExists(c.Clone); err == nil && !there && c.Repo != "" {
				fix = fmt.Sprintf("clone the repo there (`gh repo clone %s \"%s\"`), or %s", c.Repo, filepath.ToSlash(c.Clone), fix)
			}
			return "", fmt.Errorf("the drafts come from the code of the system, but the folder of `%s` is missing: %s. To solve it, %s, then run it again", c.Tier, filepath.ToSlash(dir), fix)
		} else if err != nil {
			return "", fmt.Errorf("look for the code of `%s`: %w", c.Tier, err)
		}
		folder := c.Path
		if !c.inRepo(a.layout) {
			folder = filepath.ToSlash(dir)
		}
		text += fmt.Sprintf("- `%s`: `%s`", c.Tier, folder)
		if c.Repo != "" {
			text += ", in the repo " + c.Repo
		}
		text += "\n"
	}
	return text + "\n", nil
}

// existingNote tells the diagram's agent which use cases to keep.
func (p *Progress) existingNote() string {
	ids := p.existingIDs()
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nThese use cases were there before. Each has to be a row of your table, with exactly this number and title, also when you find no code for it:\n\n")
	sections := false
	for _, id := range ids {
		u := p.ExistingUseCases[id]
		var more []string
		if u.Priority != "" {
			more = append(more, "priority "+u.Priority)
		}
		if len(u.Needs) > 0 {
			more = append(more, "depends on "+strings.Join(u.Needs, ", "))
		}
		fmt.Fprintf(&b, "- %s %s", id, spec.UsableTitle(u.Title))
		if len(more) > 0 {
			sections = true
			fmt.Fprintf(&b, " (%s)", strings.Join(more, "; "))
		}
		b.WriteString("\n")
	}
	if sections {
		fmt.Fprintf(&b, "\nThe priorities and dependencies of this list have to be in two sections below your table, also when the file has them elsewhere or not at all: `%s` with a table `| Use case | Title | Priority | Why |`, and `%s` with one mermaid `flowchart LR` that has a node such as `UC-001[\"Title\"]` for each use case an arrow names, and an arrow such as `UC-001 -->|\"why\"| UC-002` when UC-002 depends on UC-001.\n",
			spec.UseCasePrioritiesHeading, spec.UseCaseDependenciesHeading)
	}
	fmt.Fprintf(&b, "\nAdd only the use cases that are missing, with numbers after %s. The file can have a table with other columns: write it again with the columns below. It can have the sections `%s` and `%s`: leave each line of them that has this form as it is, below your table, and add a line for a new use case only when the section has one for the others. Leave any other section and text out: the command puts them back below yours. A run that changes or drops one of these use cases, its priority or its dependencies is refused.\n",
		ids[len(ids)-1], spec.UseCasePrioritiesHeading, spec.UseCaseDependenciesHeading)
	return b.String()
}
