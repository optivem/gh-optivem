package kickoff

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// A file of the step that git ignores would be missing in a fresh clone.
func TestAnApprovalIsRefusedWhenGitIgnoresAFile(t *testing.T) {
	for name, tc := range map[string]struct {
		rule    string
		answers string // up to and with the refused approval
		file    string
		step    Phase
	}{
		"mockup":            {"*.log", "y\n", MockupsDir + "/build/run.log", PhaseMockup},
		"folder of mockups": {"build/", "y\n", MockupsDir + "/build/run.log", PhaseMockup},
		"diagram":           {"use-cases.md", "y\ny\n", Layout{}.DiagramFile(), PhaseDiagram},
		"use case":          {"UC-001-b*", "y\ny\ny\n", "docs/use-cases/UC-001-book.md", PhaseUseCases},
		"approvals":         {"*.yaml", "y\n", ProgressFile, PhaseMockup},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newCommitFlow(t, &out, tc.answers)
			write(t, root, ProductFile, "An online shop for a small bookstore where customers order books.")
			gitRun(t, root, "add", ProductFile)
			gitRun(t, root, "commit", "-q", "-m", "description", "--", ProductFile)
			agent := fa.onRun
			fa.onRun = func(name string) {
				agent(name)
				write(t, root, ".git/info/exclude", tc.rule+"\n")
				if strings.Contains(tc.file, "/build/") && name == AgentPrototyper {
					write(t, root, tc.file, "x")
				}
			}
			err := Run(context.Background(), o)
			if err == nil || !strings.Contains(err.Error(), "git ignores "+tc.file) || !strings.Contains(err.Error(), "git check-ignore -v") {
				t.Fatalf("want an error naming %s, got %v", tc.file, err)
			}
			prog, err := LoadProgress(o.Layout)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := prog.Approvals[string(tc.step)]; ok || strings.Contains(subjects(t, root), "approve "+string(tc.step)) {
				t.Errorf("%s was approved: %v\n%s", tc.step, prog.Approvals, subjects(t, root))
			}
			// Without the rule the same step can be approved.
			write(t, root, ".git/info/exclude", "")
			o.Interactive, o.Approve = false, true
			run(t, o)
			if got := gitRun(t, root, "ls-files", "--", tc.file); got != tc.file {
				t.Errorf("%s is not committed (%q)", tc.file, got)
			}
		})
	}
}

func TestCommitAndStop_IsRefusedWhenGitIgnoresAMockup(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	write(t, c.root, MockupsDir+"/run.log", "x")
	write(t, c.root, ".git/info/exclude", "*.log\n")
	before := subjects(t, c.root)
	var seen []Review
	o.Reviewer = reviewFunc(func(r Review) Reply {
		if seen = append(seen, r); len(seen) > 1 {
			return Reply{Answer: AnswerStop}
		}
		return Reply{Answer: AnswerCommitAndStop}
	})
	run(t, o)
	if len(seen) != 2 || !strings.Contains(seen[1].Problem, "git ignores "+MockupsDir+"/run.log") {
		t.Errorf("reviews: %+v", seen)
	}
	if got := subjects(t, c.root); got != before {
		t.Errorf("commits:\n%s", got)
	}
}

// Ignored files that need no commit stop nothing.
func TestAnApprovalAllowsIgnoredFilesThatNeedNoCommit(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, o *Options){
		"system file": func(t *testing.T, o *Options) {
			write(t, o.Layout.Root, MockupsDir+"/.DS_Store", "x")
			write(t, o.Layout.Root, ".git/info/exclude", ".DS_Store\n")
		},
		"tracked file": func(t *testing.T, o *Options) {
			write(t, o.Layout.Root, MockupsDir+"/run.log", "x")
			gitRun(t, o.Layout.Root, "add", MockupsDir+"/run.log")
			write(t, o.Layout.Root, ".git/info/exclude", "*.log\n")
		},
		"--no-commit": func(t *testing.T, o *Options) {
			write(t, o.Layout.Root, MockupsDir+"/run.log", "x")
			write(t, o.Layout.Root, ".git/info/exclude", "*.log\n")
			o.NoCommit = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			o, c, _ := newSessionFlow(t)
			prepare(t, &o)
			o.Agents = agentFunc(func(string, map[string]string) error { return nil })
			o.Approve = true
			run(t, o)
			data, err := os.ReadFile(o.Layout.Abs(ProgressFile))
			if err != nil || !strings.Contains(string(data), "mockup:") {
				t.Errorf("the mockups are not approved in %s: %s (%v)", c.root, data, err)
			}
		})
	}
}
