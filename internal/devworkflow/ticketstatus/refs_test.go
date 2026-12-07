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
	}{
		{"qualified", []string{"Add retry (my-org/api#12)"}, "o/r", []Ref{{"my-org", "api", 12}}},
		{"bare uses default", []string{"Fix thing (#7)"}, "o/r", []Ref{{"o", "r", 7}}},
		{"keywords only collect refs", []string{"Fixes #3\n\nCloses x/y#4"}, "o/r", []Ref{{"o", "r", 3}, {"x", "y", 4}}},
		{"dedupe across messages", []string{"a #1", "b o/r#1", "c #2"}, "o/r", []Ref{{"o", "r", 1}, {"o", "r", 2}}},
		{"word glued is not a ref", []string{"abc#1 and a/b/c#2"}, "o/r", nil},
		{"bare dropped without default", []string{"x #1 y z/w#2"}, "", []Ref{{"z", "w", 2}}},
		{"bare dropped with malformed default", []string{"x #1"}, "norepo", nil},
		{"none", []string{"no refs here"}, "o/r", nil},
		{"line start", []string{"#5 start"}, "o/r", []Ref{{"o", "r", 5}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseRefs(tc.msgs, tc.def)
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
