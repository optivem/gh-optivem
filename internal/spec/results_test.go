package spec

import "testing"

func TestSpecGlobMatch(t *testing.T) {
	cases := []struct {
		pat, rel string
		want     bool
	}{
		{"**/build/test-results/**/*.xml", "a/build/test-results/x/y.xml", true},
		{"**/build/test-results/**/*.xml", "build/test-results/y.xml", true},
		{"**/build/test-results/**/*.xml", "build/other/y.xml", false},
		{"*.xml", "a/b.xml", false},
	}
	for _, c := range cases {
		if got := matchesAny([]string{c.pat}, c.rel); got != c.want {
			t.Errorf("%s vs %s = %v", c.pat, c.rel, got)
		}
	}
}
