package ui

import (
	"reflect"
	"strings"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// descriptionView is the part of a view with the description as answers in
// fields. It is null for a description that is one text.
type descriptionView struct {
	Fields *kickoff.Description `json:"fields,omitempty"`
}

// fillText makes the answers of the fields the text of the request.
func (r *request) fillText() error {
	if r.Fields == nil {
		return nil
	}
	text, err := r.Fields.Text()
	r.Text = text
	return err
}

// sameDescription compares a file with what the page sent: the text of its box,
// or the answers in its fields. An empty box is a change, so it is refused as an
// empty description.
func sameDescription(sent, file string) bool {
	norm := func(t string) string { return strings.TrimSpace(strings.ReplaceAll(t, "\r\n", "\n")) }
	if norm(sent) == norm(file) {
		return true
	}
	answers := kickoff.ParseDescription(sent)
	return answers != nil && reflect.DeepEqual(answers, kickoff.ParseDescription(file))
}
