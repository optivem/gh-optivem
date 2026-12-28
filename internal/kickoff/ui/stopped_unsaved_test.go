package ui

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// The messages can't be saved when the user stops the agent. The waiting one is
// tried once, and then the page waits for the user.
func TestAStopTriesOnceWhenTheMessagesCantBeSaved(t *testing.T) {
	for _, made := range []bool{false, true} {
		for _, again := range []bool{true, false} {
			name := map[bool]string{false: "first run", true: "with a prototype"}[made] + map[bool]string{true: ", try again", false: ", stop for now"}[again]
			t.Run(name, func(t *testing.T) {
				const limit = 50 // then saving works again, so an endless loop ends
				var broken atomic.Bool
				var tries atomic.Int32
				old := writeChat
				t.Cleanup(func() { writeChat = old })
				writeChat = func(l kickoff.Layout, data []byte) error {
					if broken.Load() && tries.Add(1) < limit {
						return errors.New("the disk is full")
					}
					return old(l, data)
				}

				p := describedProject(t)
				b := p.open()
				agent := newLive()
				start := func() { p.agents.gate, p.agents.live = make(chan struct{}), agent }
				if made {
					b.prototype()
					p.agents.set(start)
					b.send("read")
					b.working(kickoff.PhasePrototype)
				} else {
					b.until(statusWaiting, kickoff.PhasePrototype) // whether there are own mockups
					p.agents.set(start)
					b.mustAnswer(answerNo, "")
					b.working(kickoff.PhasePrototype)
					b.send("read")
					agent.reads("1")
				}
				b.send("waits")
				p.agents.set(func() { p.agents.gate, p.agents.replies = nil, `{"2": "ok"}` })
				ran := p.agents.ran()
				broken.Store(true)
				b.mustHalt()

				waits := func() {
					t.Helper()
					v := b.until(statusFailed, kickoff.PhasePrototype)
					before := tries.Load()
					time.Sleep(200 * time.Millisecond)
					if v2 := b.until(statusFailed, kickoff.PhasePrototype); v2.Ask != v.Ask || tries.Load() != before || before >= limit {
						t.Fatalf("it does not wait for the user: %d tries", tries.Load())
					}
					if v.Halted || !strings.Contains(v.Error, "the disk is full") {
						t.Errorf("the page does not say why: %+v", v)
					}
					wantMessages(t, v, "1 stopped: read"+stopNote+"\n2 queued: waits")
					if p.agents.ran() != ran {
						t.Errorf("an agent ran:\n%s", p.agents.ran())
					}
				}
				waits()
				if !again {
					b.mustAnswer(answerStop, "")
					if err := b.ended(); err == nil || !strings.Contains(err.Error(), "the disk is full") {
						t.Errorf("the command ended with %v", err)
					}
					return
				}
				asked := b.view.Ask
				b.mustAnswer(answerRetry, "")
				for b.until(statusFailed, kickoff.PhasePrototype).Ask == asked {
				}
				waits()

				broken.Store(false)
				b.mustAnswer(answerRetry, "")
				v := b.until(statusWaiting, kickoff.PhasePrototype)
				wantMessages(t, v, "1 stopped: read"+stopNote+"\n2 answered: waits = ok")
				if got := p.agents.told(); got != "2" {
					t.Errorf("the run got the messages %q", got)
				}
				b.mustAnswer(answerStop, "")
				if err := b.ended(); err != nil {
					t.Error(err)
				}
			})
		}
	}
}
