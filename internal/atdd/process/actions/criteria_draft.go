package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// The acceptance criteria writer (optivem/gh-optivem#587): it gets the example
// map, nothing else of the ticket, and fills in a draft in its working file. gh
// optivem checks the draft against the map and puts it on the ticket as one
// comment; the ticket's own criteria wait for a person's approval.

const (
	// CtxKeyDraftComplete is GATE_DRAFT_COMPLETE's binding.
	CtxKeyDraftComplete = "draft-complete"
	ctxKeyHasUI         = "has-ui"
)

// The draft's headings in the working file, in order.
const (
	prototypeHeading = "## UI Prototype"
	questionsHeading = "## Open Questions"
	criteriaHeading  = "## Acceptance Criteria"
)

// draftSections is d as the end of the working file.
func draftSections(d tracker.CriteriaDraft) string {
	var b strings.Builder
	for _, s := range []struct{ heading, text string }{
		{prototypeHeading, d.Prototype}, {questionsHeading, dashed(nonEmptyLines(d.OpenQuestions))}, {criteriaHeading, d.Criteria},
	} {
		b.WriteString(s.heading + "\n")
		if text := strings.TrimSpace(s.text); text != "" {
			b.WriteString("\n" + text + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// parseDraft reads the draft at the end of the working file. The headings are
// searched from the end, so one in the text above them changes nothing.
func parseDraft(file string) (tracker.CriteriaDraft, error) {
	rest := "\n" + file
	cut := func(heading string) (string, error) {
		at := strings.LastIndex(rest, "\n"+heading+"\n")
		if at < 0 {
			return "", fmt.Errorf("the working file has no %q heading, or its three last headings are not in order", heading)
		}
		text := rest[at+len(heading)+2:]
		rest = rest[:at] + "\n"
		return strings.Trim(text, "\n"), nil
	}
	var d tracker.CriteriaDraft
	var err error
	if d.Criteria, err = cut(criteriaHeading); err != nil {
		return d, err
	}
	questions, err := cut(questionsHeading)
	if err != nil {
		return d, err
	}
	d.OpenQuestions = strings.Join(listed(questions), "\n")
	d.Prototype, err = cut(prototypeHeading)
	return d, err
}

// readDraft reads the draft in the working file.
func readDraft(ctx *statemachine.Context) (d tracker.CriteriaDraft, malformed, err error) {
	raw, err := os.ReadFile(ctx.GetString(ctxKeyParsedConcepts))
	if err != nil {
		return d, nil, fmt.Errorf("read the acceptance criteria draft: %w", err)
	}
	d, malformed = parseDraft(strings.ReplaceAll(string(raw), "\r\n", "\n") + "\n")
	return d, malformed, nil
}

// mapText is the example map as the writer and the reviewer read it.
func mapText(m tracker.ExampleMap) string {
	s := mapHeading + "\n"
	if m.UseCase != "" {
		s += "\nUse case: " + m.UseCase + "\n"
	}
	s += "\n" + mapSections[0] + "\n\n" + strings.TrimSpace(m.Rules) + "\n"
	if m.Answered != "" {
		s += "\n" + mapSections[1] + "\n\n" + dashed(nonEmptyLines(m.Answered))
	}
	return s + "\n"
}

// loadExampleMap is write-acceptance-criteria's LOAD_EXAMPLE_MAP service task:
// it writes the example map, and the draft's empty headings, to the writer's
// working file. A ticket with no example map, or with one that lacks a rule or
// an example, stops the run before the story is taken.
func (a actions) loadExampleMap(ctx *statemachine.Context) statemachine.Outcome {
	m, err := tracker.ReadExampleMap(context.Background(), a.deps.Tracker, ctx.GetString(CtxKeyIssueHandle))
	if err == nil {
		err = writeWorkingFile(ctx, mapText(m)+draftSections(tracker.CriteriaDraft{}))
	}
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("load-example-map: %w", err)}
	}
	return statemachine.Outcome{}
}

// checkDraft is write-acceptance-criteria's CHECK_DRAFT service task. The draft
// is complete when it holds exactly the map's rules, each with a scenario, in
// valid Gherkin, and a prototype when the story has a UI. Otherwise the writer
// gets the list of what is wrong.
func (a actions) checkDraft(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("check-acceptance-criteria-draft: %w", err)}
	}
	m, err := tracker.ReadExampleMap(context.Background(), a.deps.Tracker, ctx.GetString(CtxKeyIssueHandle))
	if err != nil {
		return fail(err)
	}
	d, malformed, err := readDraft(ctx)
	if err != nil {
		return fail(err)
	}
	var wrong []string
	if malformed != nil {
		wrong = []string{malformed.Error()}
	} else {
		wrong = criteriaProblems(d.Criteria)
		if len(wrong) == 0 {
			wrong = againstMap(d.Criteria, m)
		}
		if ctx.Get(ctxKeyHasUI) == true && d.Prototype == "" {
			wrong = append(wrong, "the story has a UI, and the draft has no UI prototype")
		}
	}
	ctx.Set(CtxKeyDraftComplete, len(wrong) == 0)
	if len(wrong) > 0 {
		text := "The draft is not complete:\n" + dashed(wrong)
		fmt.Fprint(a.deps.Stderr, text)
		ctx.Set(CtxKeyRefinementFeedback, text)
		return statemachine.Outcome{}
	}
	ctx.Unset(CtxKeyRefinementFeedback)
	return statemachine.Outcome{}
}

// recordDraft is write-acceptance-criteria's RECORD_DRAFT service task: it puts
// the checked draft on the ticket as one comment, its scenarios tagged with the
// use case a person confirmed.
func (a actions) recordDraft(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("record-acceptance-criteria-draft: %w", err)}
	}
	handle := ctx.GetString(CtxKeyIssueHandle)
	m, err := tracker.ReadExampleMap(context.Background(), a.deps.Tracker, handle)
	if err != nil {
		return fail(err)
	}
	d, malformed, err := readDraft(ctx)
	if err = errors.Join(malformed, err); err != nil {
		return fail(err)
	}
	if d.Criteria, err = tagCriteria(d.Criteria, m.UseCase); err != nil {
		return fail(err)
	}
	kept, err := tracker.WriteCriteriaDraft(context.Background(), a.deps.Tracker, handle, d, "")
	if err != nil {
		return fail(err)
	}
	a.sayKept(kept)
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the acceptance criteria draft on the ticket.")
	return statemachine.Outcome{}
}

// criteriaBody is a ticket body with nothing but criteria.
func criteriaBody(criteria string) string { return criteriaHeading + "\n\n" + criteria + "\n" }

func criteriaSection(body string) string {
	return intake.ExtractSection(body, intake.SectionAcceptanceCriteria).Body
}

// tagCriteria tags the scenarios of criteria with useCase. Criteria that would
// lose a rule or a scenario in a ticket's section are an error.
func tagCriteria(criteria, useCase string) (string, error) {
	tagged := criteriaSection(tagScenarios(criteriaBody(criteria), useCase))
	if before, after := rulesAndScenarios(criteria), rulesAndScenarios(tagged); before != after {
		return "", fmt.Errorf("the acceptance criteria have %d rules and scenarios, and a ticket's section would keep only %d of them", before, after)
	}
	return tagged, nil
}

func rulesAndScenarios(criteria string) (n int) {
	for line := range strings.SplitSeq(criteria, "\n") {
		if scenarioRE.MatchString(line) || strings.HasPrefix(strings.TrimSpace(line), "Rule:") {
			n++
		}
	}
	return n
}

// criteriaProblems says why criteria cannot be a ticket's Acceptance Criteria
// section, nil when they can.
func criteriaProblems(criteria string) []string {
	if !hasScenario(criteria) {
		return []string{"the acceptance criteria have no scenario"}
	}
	// A ticket reads such a line, a Gherkin comment too, as a heading: the
	// section would end there.
	var headings []string
	for line := range strings.SplitSeq(criteria, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") {
			headings = append(headings, fmt.Sprintf("the acceptance criteria have the line %q: no line may start with #, a ticket reads it as a heading and loses what is below it", line))
		}
	}
	if len(headings) > 0 {
		return headings
	}
	if criteriaSection(criteriaBody(criteria)) != strings.Trim(criteria, "\n") {
		return []string{"a ticket's Acceptance Criteria section would not hold the acceptance criteria whole"}
	}
	if _, err := intake.Parse(criteriaBody(criteria)); err != nil {
		return []string{"the acceptance criteria are not valid: " + err.Error()}
	}
	return nil
}

func hasScenario(criteria string) bool {
	for line := range strings.SplitSeq(criteria, "\n") {
		if scenarioRE.MatchString(line) {
			return true
		}
	}
	return false
}

// againstMap names each rule of m the criteria leave out or give no scenario,
// and each rule, or scenario outside a rule, they add to it.
func againstMap(criteria string, m tracker.ExampleMap) []string {
	scenarios := map[string]int{} // by folded rule text
	var order, wrong []string
	current := ""
	for line := range strings.SplitSeq(criteria, "\n") {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "Rule:"); ok {
			current = folded(text)
			if _, seen := scenarios[current]; !seen {
				scenarios[current] = 0
				order = append(order, strings.TrimSpace(text))
			}
		} else if scenarioRE.MatchString(line) {
			if current == "" {
				wrong = append(wrong, fmt.Sprintf("%q is under no rule", strings.TrimSpace(line)))
				continue
			}
			scenarios[current]++
		}
	}
	inMap := map[string]bool{}
	for _, r := range tracker.ParseExampleRules(m.Rules) {
		key := folded(r.Text)
		inMap[key] = true
		if n, ok := scenarios[key]; !ok {
			wrong = append(wrong, fmt.Sprintf("the rule %q of the example map is missing", r.Text))
		} else if n == 0 {
			wrong = append(wrong, fmt.Sprintf("the rule %q has no scenario", r.Text))
		}
	}
	for _, text := range order {
		if !inMap[folded(text)] {
			wrong = append(wrong, fmt.Sprintf("the rule %q is not in the example map", text))
		}
	}
	return wrong
}
