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

// A Story tests line records the test's class or file (optivem/gh-optivem#401)
// and the parser still reads an old bare name.
func TestStoryTest_FormatAndParse(t *testing.T) {
	cases := []struct {
		line string
		want StoryTest
	}{
		{"com.shop.CartTest#place", StoryTest{Class: "com.shop.CartTest", Name: "place"}},
		{"Shop.Tests.CartTests#ShouldPlace", StoryTest{Class: "Shop.Tests.CartTests", Name: "ShouldPlace"}},
		{"tests/cart.spec.ts#adds an item #1", StoryTest{Class: "tests/cart.spec.ts", Name: "adds an item #1"}},
		{"shouldA", StoryTest{Name: "shouldA"}},
		{"GiftWrapTest.shouldB", StoryTest{Name: "GiftWrapTest.shouldB"}},
		{"order #1 is placed", StoryTest{Name: "order #1 is placed"}},
		{"#1", StoryTest{Name: "#1"}},
	}
	for _, c := range cases {
		if got := ParseStoryTest(c.line); got != c.want {
			t.Errorf("ParseStoryTest(%q) = %+v, want %+v", c.line, got, c.want)
		}
	}
	for _, st := range []StoryTest{cases[0].want, cases[2].want, {Name: "shouldA"}} {
		body := FormatStoryTests("#1", "abc", []string{st.String()})
		names, ok := ParseStoryTests(body)
		if !ok || len(names) != 1 || ParseStoryTest(names[0]) != st {
			t.Errorf("round trip of %+v: %q, %v", st, names, ok)
		}
	}
}
