package ui

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// The page is the same for kickoff and for the steps of one use case (`gh
// optivem use-case`). A flow holds what differs.

// flow is what a session reviews.
type flow struct {
	flowView
	name   string // what runs, at the start of a sentence
	phases []kickoff.Phase
	agents map[string]kickoff.Phase // the step each agent works on
	run    func(context.Context, kickoff.Options) error
}

// flowView is the part of a view about its flow, the same during the whole run.
type flowView struct {
	UseCase string `json:"useCase,omitempty"` // whose steps they are; "" is kickoff
	Command string `json:"command"`           // continues after a stop
	// Stories says that the command writes the stories once the page is closed.
	Stories bool `json:"stories,omitempty"`
}

func kickoffFlow() flow {
	return flow{flowView: flowView{Command: "gh optivem kickoff"}, name: "Kickoff", phases: kickoff.Phases, agents: agentPhases, run: kickoff.Run}
}

// RunUseCase is Run for the steps of one use case. It reports whether all of them
// are approved.
func RunUseCase(ctx context.Context, o kickoff.Options, browser Browser, run kickoff.UseCaseRun) (approved bool, err error) {
	steps, err := kickoff.UseCaseSteps(o.Layout, run.ID)
	if err != nil {
		return false, err
	}
	f := flow{flowView: flowView{UseCase: run.ID, Command: run.Command, Stories: run.Stories}, name: "The command", agents: map[string]kickoff.Phase{}}
	for _, s := range steps {
		f.phases = append(f.phases, s.Phase)
		f.agents[s.Agent] = s.Phase
	}
	f.run = func(ctx context.Context, o kickoff.Options) error {
		var err error
		approved, err = run.Review(ctx, o)
		return err
	}
	err = runPage(ctx, o, browser, f)
	return approved && err == nil, err
}

// parsePhase is the step of the flow with this name.
func (f flow) parsePhase(name string) (kickoff.Phase, error) {
	if f.UseCase == "" {
		return kickoff.ParsePhase(name)
	}
	for _, ph := range f.phases {
		if string(ph) == name {
			return ph, nil
		}
	}
	return "", fmt.Errorf("%s has no step %q", f.UseCase, name)
}

// useCaseView is phaseView for the steps of a use case.
func (s *session) useCaseView(ph kickoff.Phase, status string) (view, error) {
	steps, err := kickoff.UseCaseSteps(s.layout, s.flow.UseCase)
	if err != nil {
		return view{}, err
	}
	first := s.earlier == nil // before anything can be approved
	if first {
		s.earlier = map[kickoff.Phase]kickoff.Approval{}
	}
	v := view{Status: status, Phase: ph, Branch: branchOf(s.layout)}
	for _, u := range steps {
		if u.LeftOut && u.Phase != ph { // the page has only the steps there are
			continue
		}
		next := step{Phase: u.Phase, Title: u.Title, Status: "todo", Detail: u.Detail}
		if first && u.Approval != nil {
			s.earlier[u.Phase] = *u.Approval
		}
		if u.Done {
			next.Status = "done"
			if u.Approval != nil && s.earlier[u.Phase] == *u.Approval {
				next.ApprovedBy, next.ApprovedAt = u.Approval.By, u.Approval.At
			}
		}
		v.Steps = append(v.Steps, next)
	}
	s.steps = v.Steps
	v.Steps = withStatus(v.Steps, ph, status)
	return v, nil
}

// fillUseCase gives v what its step holds, and nothing when that is not made
// yet. Review only asks about one that is.
func (s *session) fillUseCase(v *view) error {
	if kickoff.ShowsPrototype(v.Phase) {
		return s.fillMockup(v)
	}
	steps, err := kickoff.UseCaseSteps(s.layout, s.flow.UseCase)
	if err != nil {
		return err
	}
	for _, u := range steps {
		if u.Phase != v.Phase || u.File == "" {
			continue
		}
		data, err := os.ReadFile(s.layout.Abs(u.File))
		if err != nil {
			return fmt.Errorf("read %s: %w", u.File, err)
		}
		text := string(data)
		if u.Phase == kickoff.FinalStep(s.flow.UseCase) {
			if v.Short, err = kickoff.ShortNarrative(s.layout, s.flow.UseCase); err != nil {
				return fmt.Errorf("read the short narrative: %w", err)
			}
		}
		v.Docs, v.Mark = []doc{{Path: u.File, Text: text}}, u.File+"\n"+text+v.Short
		v.diagramPages = sectionPages(text)
	}
	return nil
}

// fillMockup gives v the prototype that all use cases share, at the first screen
// of this one.
func (s *session) fillMockup(v *view) error {
	if made, err := kickoff.HasMockup(s.layout, s.flow.UseCase); err != nil || !made {
		return err
	}
	has, err := kickoff.HasPrototype(s.layout)
	if err != nil || !has {
		return err
	}
	// Before the content is read, so a change in between is noticed at the answer.
	if v.Mark, err = kickoff.Fingerprint(s.layout, kickoff.PhasePrototype); err != nil {
		return err
	}
	if v.Prototype, err = prototypePages(s.layout); err != nil {
		return err
	}
	first, err := kickoff.FirstScreen(s.layout, s.flow.UseCase)
	if err != nil {
		return err
	}
	startAt(v.Prototype, first)
	if v.routesView, err = checkedRoutes(s.layout); err != nil {
		return err
	}
	if v.contextView, err = checkedContext(s.layout, kickoff.PhasePrototype); err != nil {
		return err
	}
	if v.Context != nil { // one use case never uses all of them
		v.Context.Unused, v.Context.Unnamed = nil, false
	}
	return nil
}

// startAt makes file the page that is shown first, when it is there.
func startAt(pages []prototypePage, file string) {
	for _, p := range pages {
		if p.File == file {
			for i := range pages {
				pages[i].Start = pages[i].File == file
			}
			return
		}
	}
}

// sectionPages is a Markdown file as the page shows it, its sections below each
// other: what is above the first "##", and then each of them.
func sectionPages(text string) diagramPages {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if lines[0] == "---" { // front matter
		for i, line := range lines[1:] {
			if line == "---" {
				lines = lines[i+2:]
				break
			}
		}
	}
	var out diagramPages
	var section []string
	name, code := "", false
	end := func() {
		if text := strings.TrimSpace(strings.Join(section, "\n")); text != "" {
			out.Pages = append(out.Pages, diagramPage{Name: name, Text: text + "\n"})
		}
		section = nil
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "```") {
			code = !code
		}
		if heading, ok := strings.CutPrefix(line, "## "); ok && !code {
			end()
			name = strings.TrimSpace(heading)
		} else if heading, ok := strings.CutPrefix(line, "# "); ok && !code && name == "" {
			name = strings.TrimSpace(heading)
		}
		section = append(section, line)
	}
	end()
	if len(out.Pages) > 0 && out.Pages[0].Name == "" {
		out.Pages[0].Name = "Start"
	}
	return out
}
