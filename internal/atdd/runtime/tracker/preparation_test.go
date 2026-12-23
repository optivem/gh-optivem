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
	if _, comment, err := tracker.ReadPreparation(ctx, tk, "h"); comment != "" || err != nil {
		t.Fatalf("a person's comment is read as the preparation: %q, %v", comment, err)
	}
	want := tracker.Preparation{Today: "A fee per order.\n\nNo waiver.", Changes: "The fee is $6.", Conflicts: "UC-012.3 waives it\nBR-2 too",
		OpenQuestions: "Which fee?", UseCase: "UC-012 - checkout", Boundaries: "a new provider"}
	for range 2 { // the second write replaces the comment
		if _, err := tracker.WritePreparation(ctx, tk, "h", want, ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(tk.cs) != 2 || tk.cs[0] != mine {
		t.Fatalf("comments %+v", tk.cs)
	}
	tk.cs[1].Body = strings.ReplaceAll(tk.cs[1].Body, "\n", "\r\n")
	if got, comment, err := tracker.ReadPreparation(ctx, tk, "h"); err != nil || comment == "" || got != want {
		t.Errorf("read back %+v, %q, %v", got, comment, err)
	}
	tk.cs[1].Body = strings.Replace(tk.cs[1].Body, "**Conflicts**", "", 1)
	if _, _, err := tracker.ReadPreparation(ctx, tk, "h"); err == nil || !strings.Contains(err.Error(), `"Conflicts"`) {
		t.Errorf("err = %v, want the missing part named", err)
	}
	tk.err = errors.New("HTTP 403")
	if _, _, err := tracker.ReadPreparation(ctx, tk, "h"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v; a failed read is never \"no preparation\"", err)
	}
	if _, err := tracker.WritePreparation(ctx, fakeTracker{}, "h", want, ""); err == nil {
		t.Error("a tracker with no comments must refuse")
	}
}

// Text a person wrote where gh optivem keeps none stays on the ticket, in the
// comment as they left it, headed as replaced. A comment with nothing of the
// kind, also one a person edited within its parts, is replaced in place
// (optivem/gh-optivem#593).
func TestMarkedComments_KeepTextOutsideTheirParts(t *testing.T) {
	ctx := context.Background()
	draft := func(tk *commentTracker) error {
		_, known, err := tracker.ReadCriteriaDraft(ctx, tk, "h")
		if err != nil {
			known = ""
		}
		_, err = tracker.WriteCriteriaDraft(ctx, tk, "h", tracker.CriteriaDraft{Criteria: "Scenario: a\n  Given b"}, known)
		return err
	}
	for name, tc := range map[string]struct {
		heading string
		write   func(tk *commentTracker) error
	}{
		"preparation": {"### Business needs preparation", func(tk *commentTracker) error {
			_, known, err := tracker.ReadPreparation(ctx, tk, "h")
			if err != nil {
				return err
			}
			_, err = tracker.WritePreparation(ctx, tk, "h", tracker.Preparation{Today: "A fee."}, known)
			return err
		}},
		"example map": {"### Example map", func(tk *commentTracker) error {
			_, err := tracker.WriteExampleMap(ctx, tk, "h", tracker.ExampleMap{Rules: "Rule: a\n- Example: b"})
			return err
		}},
		"criteria draft": {"### Acceptance criteria draft", draft},
	} {
		t.Run(name, func(t *testing.T) {
			tk := &commentTracker{}
			for range 2 {
				if err := tc.write(tk); err != nil {
					t.Fatal(err)
				}
			}
			if len(tk.cs) != 1 {
				t.Fatalf("an unedited comment is not replaced in place: %+v", tk.cs)
			}
			tk.cs[0].Body = strings.Replace(tk.cs[0].Body, tc.heading+"\n", tc.heading+"\n\nAnn: ask the bank first.\n", 1)
			for range 2 {
				if err := tc.write(tk); err != nil {
					t.Fatal(err)
				}
			}
			if len(tk.cs) != 2 || !strings.Contains(tk.cs[0].Body, "Ann: ask the bank first.") || !strings.Contains(tk.cs[0].Body, tc.heading+" (replaced)\n") || strings.Contains(tk.cs[1].Body, "Ann") {
				t.Errorf("comments %+v", tk.cs)
			}
		})
	}
	t.Run("after the criteria", func(t *testing.T) {
		tk := &commentTracker{}
		if err := draft(tk); err != nil {
			t.Fatal(err)
		}
		tk.cs[0].Body += "\nAnn: ask the bank first.\n"
		d, known, err := tracker.ReadCriteriaDraft(ctx, tk, "h")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(d.Criteria, "\n```\n\nAnn: ask the bank first.") {
			t.Errorf("the note reads as Gherkin:\n%s", d.Criteria)
		}
		if _, err := tracker.WriteCriteriaDraft(ctx, tk, "h", d, known); err != nil {
			t.Fatal(err)
		}
		if again, _, err := tracker.ReadCriteriaDraft(ctx, tk, "h"); err != nil || again != d {
			t.Errorf("%+v, %v", again, err)
		}
	})
}
