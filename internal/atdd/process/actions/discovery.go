package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// The business needs discovery (optivem/gh-optivem#587): the Three Amigos and
// the /discover-business-needs session settle a story's open questions. The
// session keeps the example map at the end of its working file; gh optivem
// reads it back, keeps what is still open on the ticket, and ends the discovery
// only when nothing is.

const (
	// CtxKeyDiscoveryComplete is GATE_DISCOVERY_COMPLETE's binding.
	CtxKeyDiscoveryComplete = "discovery-complete"
	// ctxKeyKnownQuestions and ctxKeyKnownConflicts hold every question and
	// conflict seen in this discovery, one per line, so one the session drops
	// without an answer is found.
	ctxKeyKnownQuestions = "discovery-known-questions"
	ctxKeyKnownConflicts = "discovery-known-conflicts"
	// ctxKeyMapRules and ctxKeyMapAnswered hold the checked example map until it
	// is on the ticket.
	ctxKeyMapRules    = "discovery-rules"
	ctxKeyMapAnswered = "discovery-answered"
)

// mapHeading starts the example map in the session's working file.
const mapHeading = "## Example Map"

// mapSections are the example map's headings in the working file, in order.
var mapSections = [4]string{"### Rules and examples", "### Answered questions", "### Open questions", "### Conflicts"}

// discovery is the state of a discovery: the example map so far and what is
// still open.
type discovery struct {
	rules, answered string
	open, conflicts []string
}

func (d discovery) String() string {
	var b strings.Builder
	b.WriteString(mapHeading + "\n")
	for i, text := range []string{d.rules, d.answered, dashed(d.open), dashed(d.conflicts)} {
		b.WriteString("\n" + mapSections[i] + "\n")
		if text = strings.TrimSpace(text); text != "" {
			b.WriteString("\n" + text + "\n")
		}
	}
	return b.String()
}

func dashed(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("- " + l + "\n")
	}
	return b.String()
}

// parseDiscovery reads the example map at the end of the working file.
func parseDiscovery(file string) (discovery, error) {
	at := strings.LastIndex("\n"+file, "\n"+mapHeading+"\n")
	if at < 0 {
		return discovery{}, fmt.Errorf("the working file has no %q heading", mapHeading)
	}
	rest := file[at:]
	var texts [4]string
	for i, heading := range mapSections {
		_, after, ok := strings.Cut(rest, "\n"+heading+"\n")
		if !ok {
			return discovery{}, fmt.Errorf("the example map in the working file has no %q heading", heading)
		}
		rest = "\n" + after
		text := rest
		if i+1 < len(mapSections) {
			text, _, _ = strings.Cut(rest, "\n"+mapSections[i+1]+"\n")
		}
		texts[i] = strings.TrimSpace(text)
	}
	return discovery{rules: texts[0], answered: texts[1], open: listed(texts[2]), conflicts: listed(texts[3])}, nil
}

// listed are the items of a list, one per line; "None." is none.
func listed(text string) []string {
	var out []string
	for _, line := range nonEmptyLines(text) {
		if line = strings.TrimSpace(strings.TrimLeft(line, "-*")); line != "" && !strings.EqualFold(strings.Trim(line, "."), "none") {
			out = append(out, line)
		}
	}
	return out
}

// loadPreparation is discover-business-needs' LOAD_PREPARATION service task: it
// reads the ticket and its preparation comment into the session's working file.
// The preparation is the only thing the discovery gets from the preparer, so a
// ticket without one stops the run before the story is taken.
func (a actions) loadPreparation(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("load-preparation: %w", err)}
	}
	p, ok, err := tracker.ReadPreparation(context.Background(), a.deps.Tracker, ctx.GetString(CtxKeyIssueHandle))
	if err != nil {
		return fail(err)
	}
	if !ok {
		return fail(errors.New("the ticket has no business needs preparation: prepare the story first"))
	}
	body, err := a.ticketBody(ctx)
	if err != nil {
		return fail(err)
	}
	d := discovery{rules: p.Rules, answered: p.Answered, open: nonEmptyLines(p.OpenQuestions), conflicts: nonEmptyLines(p.Conflicts)}
	if err := writeWorkingFile(ctx, strings.TrimRight(body, "\n")+"\n\n"+p.String()+"\n"+d.String()); err != nil {
		return fail(err)
	}
	ctx.Set(ctxKeyKnownQuestions, p.OpenQuestions)
	ctx.Set(ctxKeyKnownConflicts, p.Conflicts)
	useCase, why, _ := strings.Cut(p.UseCase, " - ")
	ctx.Set(CtxKeyUseCase, useCase)
	ctx.Set(CtxKeyUseCaseWhy, why)
	ctx.Set(CtxKeyRelatedStories, p.RelatedStories)
	ctx.Set(CtxKeyDesignBoundaries, p.Boundaries)
	return statemachine.Outcome{}
}

// keepDiscovery reads the session's example map and keeps it on the ticket, in
// the preparation comment, so a discovery that ends here can go on later. A
// question or conflict known before (also one a person added to the comment
// meanwhile) that is neither open nor answered in the map is put back.
func (a actions) keepDiscovery(ctx *statemachine.Context) (discovery, error) {
	path := ctx.GetString(ctxKeyParsedConcepts)
	raw, err := os.ReadFile(path)
	if err != nil {
		return discovery{}, fmt.Errorf("read the example map: %w", err)
	}
	file := strings.ReplaceAll(string(raw), "\r\n", "\n")
	d, err := parseDiscovery(file)
	if err != nil {
		return discovery{}, &unreadableMapError{err}
	}
	handle := ctx.GetString(CtxKeyIssueHandle)
	p, ok, err := tracker.ReadPreparation(context.Background(), a.deps.Tracker, handle)
	if err != nil {
		return discovery{}, err
	}
	if !ok {
		return discovery{}, errors.New("the ticket's preparation comment is gone, so what is still open cannot be told")
	}
	keep := func(key, onTicket string, open []string) []string {
		known := nonEmptyLines(ctx.GetString(key) + "\n" + onTicket + "\n" + strings.Join(open, "\n"))
		for _, k := range known {
			if !slices.Contains(open, k) && !answeredIn(d.answered, k) {
				open = append(open, k)
			}
		}
		ctx.Set(key, strings.Join(known, "\n"))
		return open
	}
	d.open = keep(ctxKeyKnownQuestions, p.OpenQuestions, d.open)
	d.conflicts = keep(ctxKeyKnownConflicts, p.Conflicts, d.conflicts)
	p.Rules, p.Answered = d.rules, d.answered
	p.OpenQuestions, p.Conflicts = strings.Join(d.open, "\n"), strings.Join(d.conflicts, "\n")
	if err := tracker.WritePreparation(context.Background(), a.deps.Tracker, handle, p); err != nil {
		return discovery{}, err
	}
	at := strings.LastIndex("\n"+file, "\n"+mapHeading+"\n")
	return d, os.WriteFile(path, []byte(file[:at]+d.String()), 0o644)
}

// unreadableMapError is a working file whose example map lost its headings: the
// session can repair it.
type unreadableMapError struct{ error }

// answeredIn tells whether a line of answered holds question followed by an
// answer.
func answeredIn(answered, question string) bool {
	q := folded(question)
	for _, line := range listed(answered) {
		if _, answer, ok := strings.Cut(folded(line), q); ok && strings.Trim(answer, " -:.?!*") != "" {
			return true
		}
	}
	return false
}

// folded is s in lower case with single spaces, for comparing two texts.
func folded(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// checkDiscovery is discover-business-needs' CHECK_DISCOVERY service task, once
// the Three Amigos say the discovery is done. It ends only when no question and
// no conflict is open and every rule has an example; otherwise it names what is
// missing, and the session goes on with it.
func (a actions) checkDiscovery(ctx *statemachine.Context) statemachine.Outcome {
	ctx.Set(CtxKeyDiscoveryComplete, false)
	var missing []string
	d, err := a.keepDiscovery(ctx)
	var unreadable *unreadableMapError
	switch {
	case errors.As(err, &unreadable):
		missing = []string{unreadable.Error()}
	case err != nil:
		return statemachine.Outcome{Err: fmt.Errorf("check-discovery: %w", err)}
	default:
		for _, q := range d.open {
			missing = append(missing, "open question: "+q)
		}
		for _, c := range d.conflicts {
			missing = append(missing, "conflict not settled: "+c)
		}
		missing = append(missing, tracker.ExampleMap{Rules: d.rules}.Gaps()...)
	}
	if len(missing) > 0 {
		text := "The discovery cannot end yet:\n" + dashed(missing)
		fmt.Fprint(a.deps.Stderr, text)
		ctx.Set(CtxKeyRefinementFeedback, text)
		return statemachine.Outcome{}
	}
	ctx.Unset(CtxKeyRefinementFeedback)
	ctx.Set(ctxKeyMapRules, d.rules)
	ctx.Set(ctxKeyMapAnswered, d.answered)
	ctx.Set(CtxKeyDiscoveryComplete, true)
	return statemachine.Outcome{}
}

// keepUnfinishedDiscovery is discover-business-needs' KEEP_UNFINISHED_DISCOVERY
// service task, when the discovery stops with something open: what it settled
// and what is still open stay on the ticket for the next one.
func (a actions) keepUnfinishedDiscovery(ctx *statemachine.Context) statemachine.Outcome {
	d, err := a.keepDiscovery(ctx)
	var unreadable *unreadableMapError
	if errors.As(err, &unreadable) {
		fmt.Fprintf(a.deps.Stderr, "The example map of this session is not on the ticket: %v. It is still in %s.\n", unreadable, ctx.GetString(ctxKeyParsedConcepts))
		return statemachine.Outcome{}
	}
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("keep-unfinished-discovery: %w", err)}
	}
	fmt.Fprint(a.deps.Stderr, "The discovery is not finished. Still open:\n"+dashed(append(d.open, d.conflicts...)))
	return statemachine.Outcome{}
}

// recordExampleMap is discover-business-needs' RECORD_EXAMPLE_MAP service task:
// it puts the checked example map on the ticket, with the use case the person
// confirmed.
func (a actions) recordExampleMap(ctx *statemachine.Context) statemachine.Outcome {
	m := tracker.ExampleMap{UseCase: ctx.GetString(CtxKeyUseCase), Rules: ctx.GetString(ctxKeyMapRules), Answered: ctx.GetString(ctxKeyMapAnswered)}
	if err := tracker.WriteExampleMap(context.Background(), a.deps.Tracker, ctx.GetString(CtxKeyIssueHandle), m); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("record-example-map: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the example map on the ticket.")
	return statemachine.Outcome{}
}
