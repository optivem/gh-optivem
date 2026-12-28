package kickoff

import (
	"fmt"
	"strings"
	"unicode"
)

// answerKind is what the user's line at an approval question means.
type answerKind int

const (
	answerStop answerKind = iota
	answerApprove
	answerUnclear
	answerFeedback
)

// unclearAnswers look like an answer but are not one kickoff can act on: they
// neither approve nor reach the agent as feedback.
var unclearAnswers = map[string]bool{"y": true, "yes": true, "ok": true, "okay": true, "n": true, "no": true}

// parseAnswer reads one line typed at an approval question: Enter stops, y and
// yes approve, a bare ok, n or no (or any of them with only punctuation after
// it) is unclear, and everything else is feedback.
func parseAnswer(line string) (answerKind, string) {
	text := strings.TrimSpace(line)
	word := strings.ToLower(text)
	switch {
	case text == "":
		return answerStop, ""
	case word == "y" || word == "yes":
		return answerApprove, ""
	}
	bare := strings.TrimRightFunc(word, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSpace(r) })
	if unclearAnswers[bare] {
		return answerUnclear, ""
	}
	return answerFeedback, text
}

// phaseSubject names what the user reviews in ph, and the pronoun for it.
func phaseSubject(ph Phase) (name, pronoun string) {
	switch ph {
	case PhaseDescription:
		return "the description", "it"
	case PhaseContext:
		return "the system context", "it"
	case PhasePrototype:
		return "the prototype", "it"
	}
	return "the use case diagram", "it"
}

// approvalQuestion is the question at a checkpoint, one choice per line. The
// description takes no feedback, because no agent writes it.
func approvalQuestion(ph Phase, commits bool) string {
	name, it := phaseSubject(ph)
	approve := "approve " + it
	if commits {
		approve += ", commit " + it
	}
	return question(name, approve+" and go to the next step", ph != PhaseDescription)
}

// useCaseQuestion is the question at the checkpoint of one step of a use case.
func useCaseQuestion(step Phase, commits bool) string {
	approve := "approve it"
	if commits {
		approve += " and commit it"
	}
	if step != FinalStep(UseCaseOf(step)) {
		approve += ", and go to the next step"
	}
	return question(nameOfStep(step), approve, true)
}

// question asks about name: yes is what "y" does, and feedback whether an
// agent takes any.
func question(name, yes string, feedback bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "What do you think of %s?\n", name)
	fmt.Fprintf(&b, "  y            %s\n", yes)
	if !feedback {
		fmt.Fprintf(&b, "  Enter        stop for now, edit %s and continue later\n", ProductFile)
	} else {
		b.WriteString("  any text     tell the agent what to change, then review again\n")
		b.WriteString("  Enter        stop for now and continue later\n")
	}
	b.WriteString("> ")
	return b.String()
}
