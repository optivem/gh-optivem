package ticketstatus

import (
	"reflect"
	"testing"
)

func TestParseRefs(t *testing.T) {
	tests := []struct {
		name string
		msgs []string
		def  string
		want []Ref
		err  bool
	}{
		{"qualified", []string{"Add retry (my-org/api#12)"}, "o/r", []Ref{{"my-org", "api", 12}}, false},
		{"bare uses default", []string{"Fix thing (#7)"}, "o/r", []Ref{{"o", "r", 7}}, false},
		{"keywords only collect refs", []string{"Fixes #3\n\nCloses x/y#4"}, "o/r", []Ref{{"o", "r", 3}, {"x", "y", 4}}, false},
		{"dedupe across messages", []string{"a #1", "b o/r#1", "c #2"}, "o/r", []Ref{{"o", "r", 1}, {"o", "r", 2}}, false},
		{"word glued is not a ref", []string{"abc#1 and a/b/c#2"}, "o/r", nil, false},
		{"qualified only, no default needed", []string{"z/w#2"}, "", []Ref{{"z", "w", 2}}, false},
		{"bare with empty default errors", []string{"x #1 y z/w#2"}, "", nil, true},
		{"bare with malformed default errors", []string{"x #1"}, "norepo", nil, true},
		{"merge pull request not collected", []string{"Merge pull request #12 from a/b\n\nFix (#7)"}, "o/r", []Ref{{"o", "r", 7}}, false},
		{"dot repo ignored", []string{"o/..#3 o/.#4"}, "o/r", nil, false},
		{"none", []string{"no refs here"}, "o/r", nil, false},
		{"line start", []string{"#5 start"}, "o/r", []Ref{{"o", "r", 5}}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRefs(tc.msgs, tc.def)
			if (err != nil) != tc.err {
				t.Fatalf("err = %v, want error: %v", err, tc.err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRefString(t *testing.T) {
	if got := (Ref{"o", "r", 9}).String(); got != "o/r#9" {
		t.Fatalf("got %q", got)
	}
}
