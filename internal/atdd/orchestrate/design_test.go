package orchestrate

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// The code writer takes an approved design before a story that needs none, and
// both end at Development Done.
func TestRun_CodeWriterTakesApprovedDesignsFirst(t *testing.T) {
	r := newRig(newTracker(at("1", tracker.StatusAcceptanceTestsApproved), at("2", tracker.StatusDesignApproved), at("3", tracker.StatusDesignDrafted)))
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2: Code In Progress", "2: Development Done", "1: Code In Progress", "1: Development Done"}
	if !reflect.DeepEqual(r.tr.moves, want) {
		t.Errorf("moves = %v, want %v (a design not approved yet is left alone)", r.tr.moves, want)
	}
	if res.Tickets[0].From != tracker.StatusDesignApproved {
		t.Errorf("result = %+v", res.Tickets[0])
	}
}

// claimBoard records the status moves.
type claimBoard struct {
	boardStub
	moves []string
}

func (c *claimBoard) Claim(_ context.Context, _, from, to string) error {
	c.moves = append(c.moves, from+" -> "+to)
	return nil
}

// A story whose design needs an approval is not claimed for its code.
func TestClaim_AFlaggedStoryGoesToItsDesignReview(t *testing.T) {
	b := &claimBoard{}
	tr, err := NewTracker(b)
	if err != nil {
		t.Fatal(err)
	}
	claim := func() error {
		b.moves = nil
		return tr.Claim(context.Background(), Ticket{ID: "1"}, tracker.StatusAcceptanceTestsApproved, tracker.StatusCodeInProgress)
	}
	b.body = tracker.SetDesignNote("", tracker.NewDesignNote([]string{"new module"}), "")
	if err := claim(); !errors.Is(err, tracker.ErrClaimLost) || !reflect.DeepEqual(b.moves, []string{"Acceptance Tests Approved -> Design Drafted"}) || len(b.comments) != 0 {
		t.Errorf("flagged: %v, moves %v, comments %v", err, b.moves, b.comments)
	}
	b.body = ""
	if err := claim(); err != nil || !reflect.DeepEqual(b.moves, []string{"Acceptance Tests Approved -> Code In Progress"}) {
		t.Errorf("not flagged: %v, moves %v", err, b.moves)
	}
}
