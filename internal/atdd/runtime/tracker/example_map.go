package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// exampleMapMarker marks the comment that holds a story's example map
// (optivem/gh-optivem#587).
const exampleMapMarker = "<!-- gh-optivem: example-map -->"

const exampleMapHeading = "### Example map"

// ExampleMap is what the Three Amigos settled in the business needs discovery:
// the only thing the acceptance criteria writer gets from it.
type ExampleMap struct {
	// UseCase is the confirmed use case the story changes (UC-NNN), "" for none.
	UseCase string
	// Rules holds a "Rule: ..." line per business rule, its "Example: ..."
	// lines under it.
	Rules string
	// Answered holds one line per settled question: the question, then its
	// answer.
	Answered string
}

func (m *ExampleMap) parts() []commentPart {
	return []commentPart{
		{"Use case", &m.UseCase, false},
		{"Rules and examples", &m.Rules, false},
		{"Answered questions", &m.Answered, true},
	}
}

// String is the example map as its comment.
func (m ExampleMap) String() string {
	return partsComment(exampleMapMarker, exampleMapHeading, m.parts())
}

// ExampleRule is one business rule of an example map.
type ExampleRule struct {
	Text     string
	Examples int
}

// ParseExampleRules reads the "Rule:" lines of rules, each with the number of
// "Example:" lines under it.
func ParseExampleRules(rules string) []ExampleRule {
	var out []ExampleRule
	for _, line := range items(rules) {
		if text, ok := strings.CutPrefix(line, "Rule:"); ok {
			out = append(out, ExampleRule{Text: strings.TrimSpace(text)})
		} else if text, ok := strings.CutPrefix(line, "Example:"); ok && len(out) > 0 && strings.TrimSpace(text) != "" {
			out[len(out)-1].Examples++
		}
	}
	return out
}

// Gaps names what the map lacks to write acceptance criteria from: a rule, or
// an example for each rule. nil when nothing is missing.
func (m ExampleMap) Gaps() []string {
	rules := ParseExampleRules(m.Rules)
	if len(rules) == 0 {
		return []string{"the example map has no rule"}
	}
	var gaps []string
	for _, r := range rules {
		switch {
		case r.Text == "":
			gaps = append(gaps, "the example map has a rule with no text")
		case r.Examples == 0:
			gaps = append(gaps, fmt.Sprintf("the rule %q has no example", r.Text))
		}
	}
	return gaps
}

// ReadExampleMap returns the example map on the ticket identified by handle. A
// ticket with none, or with one that lacks a rule or an example, is an error
// naming what is missing.
func ReadExampleMap(ctx context.Context, t Tracker, handle string) (ExampleMap, error) {
	c, ok, err := readMarked(ctx, t, handle, exampleMapMarker)
	if err != nil {
		return ExampleMap{}, err
	}
	if !ok {
		return ExampleMap{}, errors.New("the ticket has no example map: the business needs discovery writes it, so discover the story first")
	}
	var m ExampleMap
	if err := parseParts(c.Body, "example map", m.parts()); err != nil {
		return ExampleMap{}, err
	}
	if gaps := m.Gaps(); len(gaps) > 0 {
		return ExampleMap{}, fmt.Errorf("the ticket's example map is not complete: %s", strings.Join(gaps, "; "))
	}
	return m, nil
}

// ExampleMapText returns the example map comment on the ticket identified by
// handle without its marker, "" when there is none.
func ExampleMapText(ctx context.Context, t Tracker, handle string) (string, error) {
	c, _, err := readMarked(ctx, t, handle, exampleMapMarker)
	return strings.TrimSpace(strings.TrimPrefix(c.Body, exampleMapMarker)), err
}

// WriteExampleMap puts m on the ticket identified by handle as its one example
// map comment. A different one of an earlier discovery may hold a person's
// edits, so it stays on the ticket as a replaced map and kept says so
// (replaceMarked). The body is never touched.
func WriteExampleMap(ctx context.Context, t Tracker, handle string, m ExampleMap) (kept string, err error) {
	if kept, err = replaceMarked(ctx, t, handle, exampleMapKind, m.String(), ""); err != nil {
		return "", fmt.Errorf("write the example map on the ticket: %w", err)
	}
	return kept, nil
}

var exampleMapKind = markedKind{exampleMapMarker, exampleMapHeading, func(body string) (string, error) {
	var m ExampleMap
	err := parseParts(body, "example map", m.parts())
	return m.String(), err
}}
