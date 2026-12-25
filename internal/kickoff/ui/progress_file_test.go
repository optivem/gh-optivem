package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// A progress file this version can't use: the page and the terminal say so in
// plain words and how to go on (optivem/gh-optivem#663).
func TestAnUnusableProgressFileIsExplained(t *testing.T) {
	for name, tc := range map[string]struct{ text, reason string }{
		"unknown entry":   {"approvals:\n  mockup:\n    by: anna\n", `"mockup" is not an approval phase`},
		"can't be parsed": {"approvals: [", "yaml: line 1"},
	} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			file := filepath.Join(p.root, kickoff.ProgressFile)
			good, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			write(t, p.root, kickoff.ProgressFile, tc.text)
			b := p.open()
			v := b.until(statusFailed, "")
			want := []string{kickoff.ProgressFile + " doesn't fit this version of gh optivem", tc.reason,
				"Correct the file, or remove it to approve the steps again."}
			inOrder(t, v.Error, want...)
			inOrder(t, p.opts.Stdout.(fmt.Stringer).String(), append([]string{"Kickoff failed: "}, want...)...)
			if !v.BadProgress || strings.Count(v.Error, tc.reason) != 1 {
				t.Errorf("view: %+v", v)
			}
			write(t, p.root, kickoff.ProgressFile, string(good))
			b.mustAnswer(answerRetry, "")
			if v = b.until(statusWaiting, kickoff.PhasePrototype); v.BadProgress {
				t.Errorf("after the file is corrected: %+v", v)
			}
		})
	}
}
