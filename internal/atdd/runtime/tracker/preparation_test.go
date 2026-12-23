package tracker_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// commentTracker is a fakeTracker whose ticket carries comments.
type commentTracker struct {
	fakeTracker
	cs  []tracker.Comment
	err error
}

func (c *commentTracker) Comments(context.Context, string) ([]tracker.Comment, error) {
	return c.cs, c.err
}

func (c *commentTracker) AddComment(_ context.Context, _, body string) (tracker.Comment, error) {
	n := tracker.Comment{ID: strconv.Itoa(len(c.cs) + 1), Body: body}
	c.cs = append(c.cs, n)
	return n, nil
}

func (c *commentTracker) EditComment(_ context.Context, _, id, body string) (tracker.Comment, error) {
	for i := range c.cs {
		if c.cs[i].ID == id {
			c.cs[i].Body = body
			return c.cs[i], nil
		}
	}
	return tracker.Comment{}, errors.New("no comment " + id)
}

// The preparation reads back as it was written, also after GitHub's web editor
// saved it with CRLF line ends; a part that is gone is an error.
func TestPreparation_RoundTrip(t *testing.T) {
	ctx := context.Background()
	mine := tracker.Comment{ID: "1", Body: "### Business needs preparation\n\nMy own notes."}
	tk := &commentTracker{cs: []tracker.Comment{mine}}
	if _, ok, err := tracker.ReadPreparation(ctx, tk, "h"); ok || err != nil {
		t.Fatalf("a person's comment is read as the preparation: %v, %v", ok, err)
	}
	want := tracker.Preparation{Today: "A fee per order.\n\nNo waiver.", Changes: "The fee is $6.", Conflicts: "UC-012.3 waives it\nBR-2 too",
		OpenQuestions: "Which fee?", UseCase: "UC-012 - checkout", Boundaries: "a new provider"}
	for range 2 { // the second write replaces the comment
		if err := tracker.WritePreparation(ctx, tk, "h", want); err != nil {
			t.Fatal(err)
		}
	}
	if len(tk.cs) != 2 || tk.cs[0] != mine {
		t.Fatalf("comments %+v", tk.cs)
	}
	tk.cs[1].Body = strings.ReplaceAll(tk.cs[1].Body, "\n", "\r\n")
	if got, ok, err := tracker.ReadPreparation(ctx, tk, "h"); err != nil || !ok || got != want {
		t.Errorf("read back %+v, %v, %v", got, ok, err)
	}
	tk.cs[1].Body = strings.Replace(tk.cs[1].Body, "**Conflicts**", "", 1)
	if _, _, err := tracker.ReadPreparation(ctx, tk, "h"); err == nil || !strings.Contains(err.Error(), `"Conflicts"`) {
		t.Errorf("err = %v, want the missing part named", err)
	}
	tk.err = errors.New("HTTP 403")
	if _, _, err := tracker.ReadPreparation(ctx, tk, "h"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v; a failed read is never \"no preparation\"", err)
	}
	if err := tracker.WritePreparation(ctx, fakeTracker{}, "h", want); err == nil {
		t.Error("a tracker with no comments must refuse")
	}
}
