package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestRootCmd_OrchestrateRegistered(t *testing.T) {
	found, _, err := newRootCmd().Find([]string{"orchestrate"})
	if err != nil || found.Name() != "orchestrate" {
		t.Fatalf("orchestrate not registered: %v", err)
	}
	for _, flag := range []string{"max-tickets", "retries", "wip-limit", "json", "workspace"} {
		if found.Flags().Lookup(flag) == nil {
			t.Errorf("flag --%s missing", flag)
		}
	}
}

func TestOrchestrateOptions(t *testing.T) {
	cfg := &projectconfig.Config{Stories: projectconfig.Stories{ReviewLimit: 2, Reviewers: 3}}
	cmd := newOrchestrateCmd()
	f := &orchestrateFlags{}
	opts := orchestrateOptions(cmd, f, cfg)
	if opts.Retries != nil || opts.WIPLimit != 6 {
		t.Errorf("defaults: retries %v (each agent's own), WIP limit %d (review limit x reviewers)", opts.Retries, opts.WIPLimit)
	}
	_ = cmd.Flags().Set("retries", "0")
	_ = cmd.Flags().Set("wip-limit", "1")
	f.retries, f.wipLimit, f.maxTickets = 0, 1, 4
	opts = orchestrateOptions(cmd, f, cfg)
	if opts.Retries == nil || *opts.Retries != 0 || opts.WIPLimit != 1 || opts.MaxTickets != 4 {
		t.Errorf("flags: %+v", opts)
	}
}

func TestPrintOrchestrateResult(t *testing.T) {
	var b bytes.Buffer
	printOrchestrateResult(&b, orchestrate.Result{Stopped: "no ticket waits", Tickets: []orchestrate.TicketResult{
		{Ticket: "#72 Cancel an order", Agent: orchestrate.CodeWriter, Outcome: orchestrate.OutcomeSuccess, To: "Development Done", Attempts: 2, Duration: 90 * time.Second,
			Usage: orchestrate.Usage{InputTokens: 1000, OutputTokens: 200, CostUSD: 1.5}},
	}})
	out := b.String()
	for _, want := range []string{"#72 Cancel an order", "code-writer", "Development Done", "1m30s", "1200", "$1.50", "Stopped: no ticket waits"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// A parallel run removes the checkouts of the tickets that are Done before
// it starts; the others stay for their tickets' next steps.
func TestTicketCheckouts_RemovesTheCheckoutsOfDoneTickets(t *testing.T) {
	_, clone := originAndClone(t)
	sr := &storyRunner{root: clone, clones: []string{clone}, monoRepo: true}
	ctx := context.Background()
	for _, id := range []string{"1", "2"} {
		l, _ := storyCheckouts(sr.root, "", sr.clones, id, true)
		if err := sr.ensureWorktrees(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	ticketCheckouts(ctx, sr, func(_ context.Context, id string) (bool, error) { return id == "1", nil }, "", &orchestrate.Real{Out: &out})
	if _, err := os.Stat(storyWorktree(clone, "1")); !os.IsNotExist(err) {
		t.Errorf("the Done ticket's checkout must be removed: %v", err)
	}
	if _, err := os.Stat(storyWorktree(clone, "2")); err != nil {
		t.Errorf("the open ticket's checkout must stay: %v", err)
	}
}
