package humansession

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
)

func TestRenderSkill_EveryReviewFillsItsPlaceholders(t *testing.T) {
	for _, r := range Reviews() {
		job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "12", Title: "Cancel an order"}, MayChange: []string{"system-test"},
			Values: map[string]string{orchestrate.OutputTestNames: "a.Test1,a.Test2"}, Failure: "story-tests-pass: red"}
		text, err := RenderSkill(r, job, "ann")
		if err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
		for _, want := range []string{"#12 Cancel an order", "ann", "a.Test1, a.Test2", "story-tests-pass: red", "never set the ticket's status"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: prompt misses %q", r.Name, want)
			}
		}
		if r.Name != AcceptanceTestsReview && !strings.Contains(text, "blocked/12") {
			t.Errorf("%s: the prompt does not name the blocked branch", r.Name)
		}
		for _, banned := range []string{"gh optivem tickets", "gh project", "gh issue edit"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s: the review skill names %q, a command that sets a status", r.Name, banned)
			}
		}
	}
}

// The review skills cannot set a status: the interactive session denies every
// command that moves a ticket, and leaves the person's own settings out.
func TestClaudeArgs_DenyStatusMoves(t *testing.T) {
	args := ClaudeArgs("the prompt")
	if args[len(args)-1] != "the prompt" {
		t.Errorf("the prompt goes last: %v", args)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--setting-sources project,local", "Bash(gh optivem tickets *)", "Bash(gh project *)", "Bash(gh api *)", "Bash(gh issue edit *)", "Bash(git push *)", "Bash(gh optivem session *)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args miss %q: %v", want, args)
		}
	}
	if !slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--disallowedTools=") }) {
		t.Errorf("the deny list is one --disallowedTools= value, so it cannot swallow the prompt: %v", args)
	}
}

func TestOutsideInside(t *testing.T) {
	changed := []string{"system/a.go", "system-test/x.java", "docs/r.md"}
	if got := outside(changed, []string{"system/", "system-test"}); !slices.Equal(got, []string{"docs/r.md"}) {
		t.Errorf("outside %v", got)
	}
	if got := inside(changed, []string{"system-test"}); !slices.Equal(got, []string{"system-test/x.java"}) {
		t.Errorf("inside %v", got)
	}
}

func TestTerminalPrompter(t *testing.T) {
	var out bytes.Buffer
	p := NewTerminalPrompter(strings.NewReader(" a \nlast"), &out)
	if a, err := p.Ask("approve?"); err != nil || a != "a" {
		t.Errorf("%q %v", a, err)
	}
	if a, err := p.Ask("comment?"); err != nil || a != "last" {
		t.Errorf("%q %v", a, err)
	}
	if _, err := p.Ask("more?"); err == nil {
		t.Error("no input left is an error")
	}
	if !strings.Contains(out.String(), "approve?: ") {
		t.Errorf("question not written: %q", out.String())
	}
}

func TestPickedUpBy(t *testing.T) {
	if !pickedUpBy(PickUp("ann"), "ann") || pickedUpBy(PickUp("anna"), "ann") || pickedUpBy("gh optivem orchestrate on host", "ann") || pickedUpBy(PickUp("ann"), "") {
		t.Error("pickedUpBy matches only the person's own pick-up")
	}
}
