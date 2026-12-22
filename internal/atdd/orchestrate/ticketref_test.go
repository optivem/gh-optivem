package orchestrate

import (
	"context"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

func TestAgentOptions_ThePromptNamesTheTicketByItsID(t *testing.T) {
	r := &Real{Cfg: shopConfig(t), Dir: t.TempDir(), LogDir: t.TempDir(), Tracker: &boardStub{body: "## Acceptance Criteria\n- UC-001.4 ..."}}
	for id, want := range map[string]string{
		"72":              `Ticket: #72 "Cancel an order"`,
		"cancel-order.md": `Ticket: cancel-order.md "Cancel an order"`,
	} {
		for _, s := range Settings() {
			job := Job{Setting: s, Ticket: Ticket{ID: id, Title: "Cancel an order"}, Attempt: 1, Attempts: 2,
				Values: map[string]string{OutputTestNames: "shouldCancel"}}
			opts, err := r.agentOptions(context.Background(), job)
			if err != nil {
				t.Fatalf("%s %s: %v", id, s.Agent, err)
			}
			prompt, err := clauderun.RenderPrompt(opts)
			if err != nil {
				t.Fatalf("%s %s: %v", id, s.Agent, err)
			}
			if strings.Contains(prompt, "Ticket: ") && (!strings.Contains(prompt, want) || strings.Contains(prompt, "#0 ")) {
				t.Errorf("%s %s: the prompt must say %s", id, s.Agent, want)
			}
			if s.Agent == CodeWriter && !strings.Contains(prompt, want) {
				t.Errorf("%s %s: the prompt must say %s", id, s.Agent, want)
			}
		}
	}
}
