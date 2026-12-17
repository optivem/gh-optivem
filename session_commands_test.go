package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/humansession"
)

func TestRootCmd_SessionDeveloperRegistered(t *testing.T) {
	found, _, err := newRootCmd().Find([]string{"session", "developer"})
	if err != nil || found.Name() != "developer" || found.Parent().Name() != "session" {
		t.Fatalf("session developer not registered: %v", err)
	}
	for _, flag := range []string{"max-tickets", "as", "json", "workspace"} {
		if found.Flags().Lookup(flag) == nil {
			t.Errorf("flag --%s missing", flag)
		}
	}
}

func TestPrintSessionResult(t *testing.T) {
	var b bytes.Buffer
	printSessionResult(&b, humansession.Result{Stopped: "the person stopped", Tickets: []humansession.TicketResult{
		{Ticket: "#72 Cancel an order", Review: humansession.BlockedCodeFix, Outcome: humansession.OutcomeApproved, To: "Development Done"},
	}})
	out := b.String()
	for _, want := range []string{"#72 Cancel an order", "blocked code fix", "approved", "Development Done", "Stopped: the person stopped"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
