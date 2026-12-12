package statemachine

import (
	"strings"
	"testing"
)

// The checks on green tests (optivem/gh-optivem#287) between a verify and its
// commit keep the commit verified; the same check after an unverified step
// does not.
func TestGraphInvariants_CommitThroughTestChecks(t *testing.T) {
	const stub = `
  %s:
    name: "stub"
    start: S
    nodes:
      - {id: S, type: start-event, name: S}
      - {id: E, type: end-event, name: E}
    sequence-flows:
      - {from: S, to: E}
`
	count := func(head string) int {
		y := "processes:\n  p:\n    name: \"p\"\n    start: " + head + "\n    nodes:\n" +
			"      - {id: VERIFY, type: sub-flow, process: verify-tests-pass, name: VERIFY}\n" +
			"      - {id: BAD, type: service-task, action: link-story-criteria, name: BAD}\n" +
			"      - {id: WEAK, type: service-task, action: check-weak-assertions, name: WEAK}\n" +
			"      - {id: COMMIT, type: sub-flow, process: commit, name: COMMIT, params: {category: test-commit}}\n" +
			"      - {id: END, type: end-event, name: END}\n" +
			"    sequence-flows:\n" +
			"      - {from: " + head + ", to: WEAK}\n      - {from: WEAK, to: COMMIT}\n      - {from: COMMIT, to: END}\n"
		for _, p := range []string{"verify-tests-pass", "commit"} {
			y += strings.Replace(stub, "%s", p, 1)
		}
		eng, err := LoadBytes([]byte(y))
		if err != nil {
			t.Fatalf("LoadBytes: %v", err)
		}
		n := 0
		for _, v := range CheckInvariants(eng) {
			if v.Rule == "commit-is-verified" {
				n++
			}
		}
		return n
	}
	if n := count("VERIFY"); n != 0 {
		t.Errorf("verify -> check -> commit: want no commit-is-verified violation, got %d", n)
	}
	if count("BAD") == 0 {
		t.Error("an unverified step -> check -> commit must violate commit-is-verified")
	}
}
