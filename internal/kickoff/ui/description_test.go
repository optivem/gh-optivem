package ui

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// answerFields sends the description's fields, as the page does.
func (b *browser) answerFields(answer string, d kickoff.Description) (int, string) {
	b.t.Helper()
	body, err := json.Marshal(map[string]any{"ask": b.view.Ask, "answer": answer, "fields": d, "step": kickoff.PhaseDescription, "mark": b.view.Mark})
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/answer", b.secret, string(body), nil)
}

func TestTheDescriptionIsAskedForInFields(t *testing.T) {
	p := newProject(t)
	p.opts.ProductName = "Yoga Time"
	b := p.open()
	b.newProduct()
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	if v.Fields == nil || v.Fields.Name != "Yoga Time" {
		t.Fatalf("the name is not filled in: %+v", v.Fields)
	}
	d := kickoff.Description{Name: "Yoga Time", What: "Books yoga classes.", Users: []kickoff.DescribedUser{{Name: "Member", Goal: "never misses a class"}}}
	incomplete := d
	incomplete.Users = nil
	if code, body := b.answerFields(answerDescribe, incomplete); code != http.StatusBadRequest || !strings.Contains(body, "a user, for") {
		t.Errorf("without a user: %d %s", code, body)
	}
	if code, body := b.answerFields(answerDescribe, d); code != http.StatusNoContent {
		t.Fatalf("complete: %d %s", code, body)
	}

	// The review shows the answers in the same fields, and refuses a missing one.
	v = b.until(statusWaiting, kickoff.PhaseDescription)
	if v.Describe || v.Fields == nil || !reflect.DeepEqual(*v.Fields, d) || !strings.Contains(v.Docs[0].Text, "- **Member**: never misses a class\n") {
		t.Fatalf("the review: %+v", v)
	}
	incomplete = d
	incomplete.What = ""
	if code, body := b.answerFields(answerApprove, incomplete); code != http.StatusBadRequest || !strings.Contains(body, "what problem does it solve?") {
		t.Errorf("approved without an answer: %d %s", code, body)
	}
	b.until(statusWaiting, kickoff.PhaseDescription)
	if code, body := b.answerFields(answerApprove, d); code != http.StatusNoContent {
		t.Fatalf("approve: %d %s", code, body)
	}

	// Later the step shows them again, to change them.
	b.until(statusWaiting, kickoff.PhaseContext)
	if c := b.look(kickoff.PhaseDescription); c.Fields == nil || !reflect.DeepEqual(*c.Fields, d) {
		t.Errorf("the opened step: %+v", c.Fields)
	}
}

func TestADescriptionThatIsOneTextStaysOne(t *testing.T) {
	p := newProject(t)
	p.opts.Description.Text = product
	b := p.open()
	b.newProduct()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); v.Fields != nil || strings.TrimSpace(v.Docs[0].Text) != product {
		t.Errorf("fields %+v, text %q", v.Fields, v.Docs[0].Text)
	}
}

func TestSameDescription(t *testing.T) {
	text, err := kickoff.Description{Name: "A", What: "b", Users: []kickoff.DescribedUser{{Name: "C", Goal: "d"}}}.Text()
	if err != nil {
		t.Fatal(err)
	}
	byHand := strings.Replace(text, "- **C**: d", "* C:  d", 1)
	if !sameDescription(text, byHand) || !sameDescription("x\r\ny", "x\ny\n") {
		t.Error("the same answers written otherwise are no change")
	}
	if sameDescription(strings.Replace(text, "d", "e", 1), text) || sameDescription("", "x") || sameDescription("x", "y") {
		t.Error("a change is not seen")
	}
}
