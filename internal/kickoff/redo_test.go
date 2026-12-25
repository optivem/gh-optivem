package kickoff

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// finishedWith gives the next reply each time every step is approved.
func finishedWith(replies ...Reply) func(context.Context) (Reply, error) {
	return func(context.Context) (Reply, error) {
		next := replies[0]
		replies = replies[1:]
		return next, nil
	}
}

// opened is a finished kickoff that is opened to look at.
func opened(t *testing.T, out *bytes.Buffer, replies ...Reply) (Options, *fakeAgents, string) {
	t.Helper()
	o, fa, root := newCommitFlow(t, out, "y\ny\ny\n")
	write(t, root, ProductFile, goodDescription)
	run(t, o)
	fa.ran = nil
	out.Reset()
	o.Finished = finishedWith(replies...)
	return o, fa, root
}

func TestAllApproved(t *testing.T) {
	var out bytes.Buffer
	o, _, root := opened(t, &out)
	want := func(when string, want bool) {
		t.Helper()
		if got, err := AllApproved(o); err != nil || got != want {
			t.Errorf("%s: %v, %v", when, got, err)
		}
	}
	want("finished", true)
	write(t, root, ProductFile, goodDescription+" Edited.")
	want("a description that is not approved", false)
	write(t, root, ProductFile, goodDescription+"\n")
	write(t, root, PrototypeDir+"/index.html", "edited")
	want("an edited prototype", false)
}

// A ticket that was deleted is not created again only to be closed: opening a
// finished kickoff writes no file.
func TestOpeningAFinishedKickoffKeepsADeletedTicketDeleted(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := opened(t, &out, Reply{Answer: AnswerStop})
	prog := mustLoadProgress(t, o.Layout)
	prog.Ticket = "acme/shop#1"
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	f := &fakeTickets{}
	before := gitRun(t, root, "status", "--porcelain")
	run(t, nextRun(o, f, ""))
	if len(f.tickets) != 0 || len(fa.ran) != 0 || gitRun(t, root, "status", "--porcelain") != before || mustLoadProgress(t, o.Layout).Ticket != "acme/shop#1" {
		t.Errorf("tickets %v, agents %v\n%s", f.tickets, fa.ran, out.String())
	}
}

func TestRedoEverything_NeedsAYesAndGoesOnInTheTerminal(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := opened(t, &out, Reply{Answer: AnswerRedoEverything}, Reply{Answer: AnswerRedoEverything})
	before := names(treeOf(t, root), "docs/")
	asked := 0
	o.Confirm = func(prompt string) (bool, error) {
		if asked++; asked == 1 && names(treeOf(t, root), "docs/") != before {
			t.Error("deleted before the answer")
		}
		if asked == 2 && names(treeOf(t, root), "docs/") != before {
			t.Error("deleted after a no")
		}
		return asked == 2, nil
	}
	o.Stdin = strings.NewReader("\n") // stops at the description
	run(t, o)
	if got := names(treeOf(t, root), "docs/"); got != "product.md use-cases/UC-001-greet-user/acceptance-criteria.md" || len(fa.ran) != 0 {
		t.Errorf("left %q, agents %v", got, fa.ran)
	}
	if !strings.Contains(out.String(), "These stay: docs/product.md, for you to edit.") || !strings.Contains(out.String(), "Approving commits nothing") {
		t.Errorf("output:\n%s", out.String())
	}

	// Without a terminal it waits for --approve, and --status says why.
	o.Finished, o.Interactive = nil, false
	out.Reset()
	run(t, o)
	if !strings.Contains(out.String(), "docs/product.md is open again. Review it") {
		t.Errorf("without a terminal:\n%s", out.String())
	}
	st, err := Detect(o.Layout, mustLoadProgress(t, o.Layout))
	if err != nil || st.Next != PhaseDescription || !strings.Contains(st.Describe(), "[~] description (opened again") {
		t.Errorf("state %v\n%s", err, st.Describe())
	}
	o.Approve = true
	run(t, o)
	if prog := mustLoadProgress(t, o.Layout); prog.DescriptionReopened || strings.Join(fa.ran, " ") != AgentContextWriter {
		t.Errorf("after --approve: %+v, agents %v", prog, fa.ran)
	}
}
