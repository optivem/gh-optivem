package actions

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// State keys of the Align loop in refine-backlog-item (plan 20261109-1255).
//
// CtxKeyOpenQuestions is the preparer's optional `open-questions` output: what
// it could not settle alone (a rule without an agreed example, a contradiction
// with a use case). CtxKeyRefinementFeedback is what the next round
// reads as ${refinement-feedback}.
const (
	CtxKeyOpenQuestions      = "open-questions"
	CtxKeyRefinementFeedback = "refinement-feedback"
	// CtxKeyRefinementAnswered tells whether CtxKeyRefinementFeedback holds an
	// answer of the Three Amigos: only then does the next round write up the
	// criteria. Otherwise it prepares again on the open questions
	// (optivem/gh-optivem#569).
	CtxKeyRefinementAnswered = "refinement-answered"
	// CtxKeyRefinementPrepared tells whether the preparer ran this round; false
	// when the person declined its dispatch.
	CtxKeyRefinementPrepared = "refinement-prepared"
	// CtxKeyCriteriaAgreed is GATE_CRITERIA_AGREED's binding: the approved
	// ticket holds its acceptance criteria.
	CtxKeyCriteriaAgreed = "criteria-agreed"
	// ctxKeyRefinementDiscovered is set by the first answer and stays set.
	ctxKeyRefinementDiscovered = "refinement-discovered"
)

// refinementFeedbackPrompt is asked after the Three Amigos answer "no" at the
// refiner's POST approval.
const refinementFeedbackPrompt = "The Three Amigos have not agreed yet. What did their discovery settle, or what should change in the acceptance criteria? (one line; empty re-runs on the open questions only): "

// recordRefinementFeedback is refine-backlog-item's RECORD_REFINEMENT_FEEDBACK
// service task, on GATE_AC_AGREED's "not agreed" branch before the loop back
// to REFINE_ACCEPTANCE_CRITERIA. It asks the operator what should change and
// stores that answer, with the open questions the preparer raised this round,
// as the next round's refinement-feedback.
//
// open-questions is cleared: it is an optional output, so a value left over
// from this round would otherwise be reported again after a round that raised
// none.
//
// A round whose dispatch was declined prepared nothing, so there is nothing to
// answer: the next round starts as this one did.
//
// The agent's copy is brought up to date with the ticket last, after the
// person's answer, so the next round starts from what the ticket says then.
func (a actions) recordRefinementFeedback(ctx *statemachine.Context) statemachine.Outcome {
	if ctx.Get(CtxKeyRefinementPrepared) != true {
		fmt.Fprintln(a.deps.Out.Phase, "The acceptance criteria preparer did not run, so its round starts again.")
		return a.startNextRound(ctx)
	}
	answer, err := a.deps.Prompter.Ask(refinementFeedbackPrompt)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("record-refinement-feedback: read feedback: %w", err)}
	}
	answered := strings.TrimSpace(answer) != ""
	ctx.Set(CtxKeyRefinementAnswered, answered)
	if answered {
		ctx.Set(ctxKeyRefinementDiscovered, true)
	}
	ctx.Set(CtxKeyRefinementFeedback, renderRefinementFeedback(answer, ctx.GetString(CtxKeyOpenQuestions), ctx.GetString(ctxKeyConflicts)))
	ctx.Unset(CtxKeyOpenQuestions)
	return a.startNextRound(ctx)
}

// startNextRound brings the working copy up to date with the ticket and adds
// what the agent must know about it to the feedback.
func (a actions) startNextRound(ctx *statemachine.Context) statemachine.Outcome {
	changed, err := a.syncWorkingCopy(ctx)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("record-refinement-feedback: %w", err)}
	}
	if changed {
		fmt.Fprintln(a.deps.Out.Phase, "The acceptance criteria changed on the ticket; the next round works from them.")
	}
	if note := ctx.GetString(ctxKeyCriteriaNote); note != "" {
		ctx.Set(CtxKeyRefinementFeedback, strings.TrimSpace(ctx.GetString(CtxKeyRefinementFeedback)+"\n\n"+note))
		ctx.Unset(ctxKeyCriteriaNote)
	}
	return statemachine.Outcome{}
}

// reportUnresolvedRefinement is refine-backlog-item's
// REPORT_UNRESOLVED_REFINEMENT service task, reached when the loop cap on
// REFINE_ACCEPTANCE_CRITERIA fires. It prints what is still unresolved (the
// last round's feedback, open questions and conflicts) so the halt at
// AC_REFINEMENT_EXHAUSTED names it.
func (a actions) reportUnresolvedRefinement(ctx *statemachine.Context) statemachine.Outcome {
	fmt.Fprintln(a.deps.Stderr, "refine-backlog-item: the Three Amigos did not agree on the acceptance criteria within the refinement round cap. Unresolved:")
	for line := range strings.SplitSeq(ctx.GetString(CtxKeyRefinementFeedback), "\n") {
		fmt.Fprintln(a.deps.Stderr, "  "+line)
	}
	return statemachine.Outcome{}
}

// renderRefinementFeedback formats one round's feedback for the preparer.
func renderRefinementFeedback(answer, openQuestions, conflicts string) string {
	var b strings.Builder
	b.WriteString("Three Amigos feedback: ")
	if answer = strings.TrimSpace(answer); answer != "" {
		b.WriteString(answer)
	} else {
		b.WriteString("(none given)")
	}
	list := func(title, lines string) {
		b.WriteString("\n" + title + ":")
		wrote := false
		for line := range strings.SplitSeq(lines, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				b.WriteString("\n- " + strings.TrimLeft(line, "-* "))
				wrote = true
			}
		}
		if !wrote {
			b.WriteString(" none")
		}
	}
	list("Open questions from the previous round", openQuestions)
	list("Conflicts not settled yet", conflicts)
	return b.String()
}

// State keys of the use case proposal in refine-ticket (optivem/gh-optivem#297).
//
// The preparer proposes, for a story, the use case it changes (CtxKeyUseCase, a
// `UC-NNN` id, with one line of why in CtxKeyUseCaseWhy) and the ready (Todo)
// stories of the same repo that share that use case or are functionally close
// (CtxKeyRelatedStories, one `<ref> - <why>` line per story). All three are
// optional preparer outputs: a bug or a task refinement proposes none, and
// CONFIRM_USE_CASE_AND_RELATED then does nothing. After the person confirmed,
// CtxKeyUseCase holds the confirmed id and CtxKeyRelatedStories the confirmed
// refs, comma-separated.
const (
	CtxKeyUseCase        = "use-case"
	CtxKeyUseCaseWhy     = "use-case-why"
	CtxKeyRelatedStories = "related-stories"
	// CtxKeyDesignBoundaries is the preparer's optional flag for the design
	// review (optivem/gh-optivem#557): one line per boundary the story
	// changes, none for a story that changes no boundary.
	CtxKeyDesignBoundaries = "design-boundaries"
)

// relatedPrefix starts the ticket body line that lists a story's close ready
// stories. It sits as the last line of the Description section, so the body
// still passes intake's closed-section contract.
const relatedPrefix = "Related:"

const (
	useCasePrompt = "Use case for this story (Enter keeps the proposal, or type the correct UC-NNN): "
	designPrompt  = "Review its design before the code is written? [Y/n]: "
	relatedPrompt = "Close ready stories (Enter keeps the proposal, '-' for none, or type the refs, comma-separated): "
)

var (
	useCaseIDRE  = regexp.MustCompile(`^UC-\d+$`)
	useCaseTagRE = regexp.MustCompile(`^@UC-\d+$`)
	scenarioRE   = regexp.MustCompile(`^\s*(Scenario|Scenario Outline|Example):`)
)

// confirmUseCaseAndRelated is refine-ticket's CONFIRM_USE_CASE_AND_RELATED
// service task, after the Three Amigos agreed on the criteria. It shows the
// refiner's proposed use case and close ready stories, each with its line of
// why, and lets the person confirm or correct both in the same sitting. It
// then writes the result onto the ticket: the confirmed `@UC-NNN` tag on every
// scenario of the Acceptance Criteria, and a `Related:` line with the close
// stories' refs at the end of the Description. A story with no close ready
// story gets no `Related:` line (an old one is removed), so it runs with k = 1.
// An unchanged body is not written back. The preparer's flag for the design
// review is confirmed or cleared first (confirmDesign).
func (a actions) confirmUseCaseAndRelated(ctx *statemachine.Context) statemachine.Outcome {
	if err := a.confirmDesign(ctx); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: %w", err)}
	}
	proposed := strings.TrimSpace(ctx.GetString(CtxKeyUseCase))
	relatedLines := nonEmptyLines(ctx.GetString(CtxKeyRelatedStories))
	if proposed == "" && len(relatedLines) == 0 {
		return statemachine.Outcome{}
	}
	out := a.deps.Out.Phase
	fmt.Fprintln(out, "Proposed use case:")
	if proposed == "" {
		fmt.Fprintln(out, "  (none)")
	} else {
		fmt.Fprintf(out, "  %s - %s\n", proposed, strings.TrimSpace(ctx.GetString(CtxKeyUseCaseWhy)))
	}
	fmt.Fprintln(out, "Close ready stories:")
	if len(relatedLines) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	for _, l := range relatedLines {
		fmt.Fprintln(out, "  "+l)
	}

	useCase, err := a.deps.Prompter.Ask(useCasePrompt)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: read the use case: %w", err)}
	}
	if useCase = strings.TrimSpace(useCase); useCase == "" {
		useCase = proposed
	}
	if useCase != "" && !useCaseIDRE.MatchString(useCase) {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: %q is not a use case id (want UC-NNN)", useCase)}
	}
	answer, err := a.deps.Prompter.Ask(relatedPrompt)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: read the close stories: %w", err)}
	}
	var refs []string
	switch answer = strings.TrimSpace(answer); answer {
	case "":
		for _, l := range relatedLines {
			refs = append(refs, relatedRef(l))
		}
	case "-":
	default:
		refs = splitRefs(answer)
	}

	ctx.Set(CtxKeyUseCase, useCase)
	ctx.Set(CtxKeyRelatedStories, strings.Join(refs, ", "))

	issue, err := issueFromContext(ctx)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: %w", err)}
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: read the ticket body: %w", err)}
	}
	updated := setRelatedLine(tagScenarios(body, useCase), refs)
	if updated == body {
		return statemachine.Outcome{}
	}
	if err := a.deps.Tracker.WriteBody(context.Background(), issue, updated); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("confirm-use-case-and-related: write the ticket body: %w", err)}
	}
	fmt.Fprintf(out, "Recorded use case %s and %d close stories on the ticket.\n", useCase, len(refs))
	return statemachine.Outcome{}
}

// confirmDesign shows the person the boundaries the preparer says the story
// changes and asks whether its design is reviewed before the code
// (optivem/gh-optivem#557). Kept: the ticket gets a Design Note section with
// them, which is the flag; a note already there is kept, gets the boundaries it
// misses and, when it was approved, is reviewed again. Cleared: the ticket
// has none. A story the preparer did not flag is not asked about.
func (a actions) confirmDesign(ctx *statemachine.Context) error {
	boundaries := nonEmptyLines(ctx.GetString(CtxKeyDesignBoundaries))
	if len(boundaries) == 0 {
		return nil
	}
	out := a.deps.Out.Phase
	fmt.Fprintln(out, "The story changes a boundary:")
	for _, l := range boundaries {
		fmt.Fprintln(out, "  "+l)
	}
	answer, err := a.deps.Prompter.Ask(designPrompt)
	if err != nil {
		return fmt.Errorf("read the answer on the design review: %w", err)
	}
	keep := false
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "", "y", "yes":
		keep = true
	case "n", "no":
	default:
		return fmt.Errorf("%q is no answer on the design review (want y or n)", answer)
	}
	issue, err := issueFromContext(ctx)
	if err != nil {
		return err
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return fmt.Errorf("read the ticket body: %w", err)
	}
	updated := body
	note, flagged := tracker.DesignNote(body)
	switch {
	case keep && note == "":
		updated = tracker.SetDesignNote(body, tracker.NewDesignNote(boundaries), "")
	case keep:
		updated = tracker.SetDesignNote(body, tracker.AddDesignBoundaries(note, boundaries), "")
	case !keep && flagged:
		updated = intake.RemoveSection(body, intake.SectionDesignNote)
	}
	if updated == body {
		return nil
	}
	if err := a.deps.Tracker.WriteBody(context.Background(), issue, updated); err != nil {
		return fmt.Errorf("write the ticket body: %w", err)
	}
	return nil
}

// RelatedRefs reads the refs of a story's close ready stories from the
// `Related:` line of its ticket body; nil when the body has none.
func RelatedRefs(body string) []string {
	for line := range strings.SplitSeq(intake.ExtractSection(body, intake.SectionDescription).Body, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), relatedPrefix); ok {
			return splitRefs(rest)
		}
	}
	return nil
}

// setRelatedLine returns body with the Description section's `Related:` line
// set to refs: replaced when present, appended when absent, removed when refs
// is empty.
func setRelatedLine(body string, refs []string) string {
	desc := intake.ExtractSection(body, intake.SectionDescription).Body
	var kept []string
	for line := range strings.SplitSeq(desc, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), relatedPrefix) {
			kept = append(kept, line)
		}
	}
	content := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if len(refs) > 0 {
		if content != "" {
			content += "\n\n"
		}
		content += relatedPrefix + " " + strings.Join(refs, ", ")
	}
	if content == desc {
		return body
	}
	return intake.ReplaceSection(body, intake.SectionDescription, content)
}

// tagScenarios returns body with every scenario of the Acceptance Criteria
// section tagged `@UC-NNN` (useCase): a scenario's existing use case tag is
// replaced, a scenario without one gets a tag line above it. Criterion tags
// (`@UC-NNN.M`) and other tags are kept. An empty useCase leaves body as is.
func tagScenarios(body, useCase string) string {
	ac := intake.ExtractSection(body, intake.SectionAcceptanceCriteria)
	if useCase == "" || !ac.Found {
		return body
	}
	tag := "@" + useCase
	lines := strings.Split(ac.Body, "\n")
	var out []string
	for _, line := range lines {
		if !scenarioRE.MatchString(line) {
			out = append(out, line)
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		tagged := false
		for j := len(out) - 1; j >= 0; j-- {
			t := strings.TrimSpace(out[j])
			if !strings.HasPrefix(t, "@") {
				break
			}
			fields := strings.Fields(t)
			for k, f := range fields {
				if useCaseTagRE.MatchString(f) {
					fields[k] = tag
					tagged = true
				}
			}
			out[j] = indent + strings.Join(fields, " ")
		}
		if !tagged {
			out = append(out, indent+tag)
		}
		out = append(out, line)
	}
	content := strings.Join(out, "\n")
	if content == ac.Body {
		return body
	}
	return intake.ReplaceSection(body, intake.SectionAcceptanceCriteria, content)
}

// StoryUseCase returns the use case a story changes: the first `@UC-NNN` tag
// in its Acceptance Criteria section, the tag CONFIRM_USE_CASE_AND_RELATED
// puts on every scenario. "" when the story has no use case tag (a bug, a
// task, or a story refined before #297). `implement` with no issue runs the
// stories of one use case one after the other (optivem/gh-optivem#320).
func StoryUseCase(body string) string {
	ac := intake.ExtractSection(body, intake.SectionAcceptanceCriteria)
	if !ac.Found {
		return ""
	}
	for line := range strings.SplitSeq(ac.Body, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "@") {
			for _, f := range strings.Fields(t) {
				if useCaseTagRE.MatchString(f) {
					return strings.TrimPrefix(f, "@")
				}
			}
		}
	}
	return ""
}

// relatedRef is the ref of one `<ref> - <why>` proposal line.
func relatedRef(line string) string {
	line = strings.TrimLeft(strings.TrimSpace(line), "-* ")
	if f := strings.Fields(line); len(f) > 0 {
		return strings.TrimRight(f[0], ":,")
	}
	return ""
}

// splitRefs splits a comma- or space-separated ref list.
func splitRefs(s string) []string {
	var refs []string
	for _, r := range strings.FieldsFunc(s, func(c rune) bool { return c == ',' || c == ' ' || c == '\t' }) {
		if r = strings.TrimSpace(r); r != "" {
			refs = append(refs, r)
		}
	}
	return refs
}

// nonEmptyLines returns s's lines, trimmed, without the blank ones.
func nonEmptyLines(s string) []string {
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

const (
	coverFirstPrompt    = "Cover it first? A cover-legacy task will block this story until the use case's behaviour is pinned (recommended) [Y/n]: "
	coverDeclinedPrompt = "Why change it without tests first? (one line, recorded under the story's Decisions): "
)

// checkUseCaseCoverage is refine-ticket's CHECK_USE_CASE_COVERAGE service
// task, after the person confirmed the story's use case
// (optivem/gh-optivem#298). It greps the acceptance tests (the `at-test` path
// of gh-optivem.yaml system-test.paths) for the use case's `UC-NNN` tag, with
// no test run. A use case with tests files nothing. One with none is shown to
// the person with the recommendation to cover it first: on yes it files a
// cover-legacy Task for the use case (or finds the open one) and links it as
// blocking the story; on no the decline is written under the story's
// Decisions. No confirmed use case (a bug, a task): nothing to check.
func (a actions) checkUseCaseCoverage(ctx *statemachine.Context) statemachine.Outcome {
	useCase := strings.TrimSpace(ctx.GetString(CtxKeyUseCase))
	if useCase == "" {
		return statemachine.Outcome{}
	}
	covered, err := a.useCaseHasTests(useCase)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-use-case-coverage: %w", err)}
	}
	if covered {
		return statemachine.Outcome{}
	}
	out := a.deps.Out.Phase
	fmt.Fprintf(out, "Use case %s has no acceptance tests yet: no test carries its %s tag.\n", useCase, useCase)
	fmt.Fprintf(out, "Recommended: cover %s first, so the story changes a use case whose behaviour is pinned.\n", useCase)
	answer, err := a.deps.Prompter.Ask(coverFirstPrompt)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-use-case-coverage: read the answer: %w", err)}
	}
	if yes := strings.ToLower(strings.TrimSpace(answer)); yes == "" || yes == "y" || yes == "yes" {
		ref, filed, err := a.ensureCoverLegacyBlocker(ctx.GetString(CtxKeyIssueHandle), useCase)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("check-use-case-coverage: %w", err)}
		}
		verb := "Found the open"
		if filed {
			verb = "Filed the"
		}
		fmt.Fprintf(out, "%s cover-legacy task %s for %s; it blocks this story.\n", verb, ref, useCase)
		return statemachine.Outcome{}
	}
	reason, err := a.deps.Prompter.Ask(coverDeclinedPrompt)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-use-case-coverage: read the reason: %w", err)}
	}
	if err := a.recordCoverDeclined(ctx, useCase, strings.TrimSpace(reason)); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-use-case-coverage: %w", err)}
	}
	fmt.Fprintf(out, "Recorded under the story's Decisions: %s is changed without covering it first.\n", useCase)
	return statemachine.Outcome{}
}

// useCaseHasTests reports whether a file under the acceptance test path names
// useCase (its UC-NNN tag or one of its UC-NNN.M criteria).
func (a actions) useCaseHasTests(useCase string) (bool, error) {
	if a.deps.Config == nil {
		return false, fmt.Errorf("gh-optivem.yaml is not loaded; cannot find the acceptance test path")
	}
	dir := a.deps.Config.SystemTest.Paths["at-test"]
	if dir == "" {
		return false, fmt.Errorf("at-test is not set in gh-optivem.yaml system-test.paths:")
	}
	if !filepath.IsAbs(dir) {
		root := a.deps.RepoPath
		if root == "" {
			root = "."
		}
		dir = filepath.Join(root, dir)
	}
	mentions := useCaseMentionRE(useCase)
	found := false
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if mentions.Match(b) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("search the acceptance tests in %s: %w", dir, err)
	}
	return found, nil
}

// recordCoverDeclined appends the person's decline to the story's Decisions
// section, with today's date.
func (a actions) recordCoverDeclined(ctx *statemachine.Context, useCase, reason string) error {
	issue, err := issueFromContext(ctx)
	if err != nil {
		return err
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return fmt.Errorf("read the ticket body: %w", err)
	}
	if reason == "" {
		reason = "no reason given"
	}
	line := fmt.Sprintf("- Change %s without covering it with acceptance tests first (declined the cover-legacy task): %s (%s)", useCase, reason, time.Now().Format("2006-01-02"))
	decisions := intake.ExtractSection(body, intake.SectionDecisions).Body
	if decisions != "" {
		line = decisions + "\n" + line
	}
	if err := a.deps.Tracker.WriteBody(context.Background(), issue, intake.ReplaceSection(body, intake.SectionDecisions, line)); err != nil {
		return fmt.Errorf("write the ticket body: %w", err)
	}
	return nil
}
