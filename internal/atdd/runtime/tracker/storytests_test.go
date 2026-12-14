package tracker

import (
	"reflect"
	"testing"
	"time"
)

// The Story tests comment round-trips its test names; any other comment is not
// one (optivem/gh-optivem#392).
func TestStoryTests_FormatAndParse(t *testing.T) {
	body := FormatStoryTests("#42", "abc123", []string{"shouldA", "GiftWrapTest.shouldB"})
	names, ok := ParseStoryTests(body)
	if !ok || !reflect.DeepEqual(names, []string{"shouldA", "GiftWrapTest.shouldB"}) {
		t.Fatalf("ParseStoryTests = %q, %v; body:\n%s", names, ok, body)
	}
	for _, other := range []string{"", "rename shouldA", "Some text\n" + body, StoryTestsHeading + "\n\n```text\nshouldA\n"} {
		if _, ok := ParseStoryTests(other); ok {
			t.Errorf("ParseStoryTests(%q) ok, want not a Story tests comment", other)
		}
	}
}

// ReadSentBack reads the review since the last push (the Story tests
// comment's last edit): the people's comments after it as feedback, the first
// pick-up after it as the holder; run comments and older comments are not
// feedback.
func TestReadSentBack(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 14, 9, m, 0, 0, time.UTC) }
	st := FormatStoryTests("#1", "abc", []string{"shouldA"})
	comments := []Comment{
		{ID: "1", Body: "before the push", Created: at(0), Updated: at(0)},
		{ID: "2", Body: st, Created: at(1), Updated: at(5)},
		{ID: "3", Body: "before the second push", Created: at(3), Updated: at(3)},
		{ID: "4", Body: "rename shouldA", Created: at(6), Updated: at(6)},
		{ID: "5", Body: PickedUpBy("run-a"), Created: at(7), Updated: at(7)},
		{ID: "6", Body: PickedUpBy("run-b"), Created: at(8), Updated: at(8)},
	}
	sb := ReadSentBack(comments)
	if !sb.Pushed || !sb.Since.Equal(at(5)) || sb.PickedUp != "run-a" || len(sb.Feedback) != 1 || sb.Feedback[0].ID != "4" {
		t.Errorf("ReadSentBack = %+v, want pushed at 9:05, feedback [4], picked up by run-a", sb)
	}
	if sb := ReadSentBack(comments[:1]); sb.Pushed {
		t.Errorf("no Story tests comment: %+v, want not pushed", sb)
	}
}
