package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

func TestUseCaseCmdShape(t *testing.T) {
	for _, tc := range []struct {
		path     []string
		approves bool
	}{
		{[]string{"use-case", "UC-003"}, true},
		{[]string{"use-case", "narrative", "UC-003"}, true},
		{[]string{"use-case", "stories", "UC-003"}, false},
	} {
		cmd, args, err := newRootCmd().Find(tc.path)
		if err != nil || cmd.Name() != tc.path[len(tc.path)-2] || len(args) != 1 {
			t.Fatalf("%v: found %q with %v, %v", tc.path, cmd.Name(), args, err)
		}
		if err := cmd.ValidateArgs(args); err != nil {
			t.Errorf("%v: %v", tc.path, err)
		}
		for _, flag := range []string{"feedback", "approve", "no-commit", "ui", "no-ui"} {
			if got := cmd.Flags().Lookup(flag) != nil; got != tc.approves {
				t.Errorf("%v: --%s is there: %v", tc.path, flag, got)
			}
		}
	}
}

func TestUseCaseCmd_NeedsOneUseCase(t *testing.T) {
	for _, args := range [][]string{{}, {"narrative"}, {"stories", "UC-001", "UC-002"}, {"narrative", "UC-001", "--approve", "--feedback", "x"}, {"UC-001", "--ui", "--no-ui"}, {"UC-001", "--ui", "--approve"}} {
		cmd := newUseCaseCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if err := cmd.Execute(); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

// The choice is kickoff's: TestKickoff_PicksThePageOrTheTerminal.
func TestUseCaseCmd_PicksThePageOrTheTerminal(t *testing.T) {
	for _, tc := range []struct {
		name               string
		terminal, approves bool
		args               []string
		page               bool
	}{
		{"terminal", true, true, nil, true},
		{"terminal, --no-ui", true, true, []string{"--no-ui"}, false},
		{"terminal, --approve", true, true, []string{"--approve"}, false},
		{"terminal, --feedback", true, true, []string{"--feedback", "x"}, false},
		{"no terminal", false, true, nil, false},
		{"no terminal, --ui", false, true, []string{"--ui"}, true},
		{"stories", true, false, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The real command's flags, bound to an f the test can read.
			page, f := false, &kickoffFlags{}
			run := func(_ context.Context, o kickoff.Options, id string) error {
				page = o.UseCasePage != nil
				return nil
			}
			out, err := runInProject(t, tc.terminal, func(string) error { return nil }, useCaseCmdWith(f, "narrative UC-NNN", "", "", "", tc.approves, false, run), tc.args,
				func(cmd *cobra.Command) error { return runUseCaseCmd(cmd, f, "UC-003", tc.approves, run) })
			if err != nil || page != tc.page {
				t.Errorf("on the page: %v, want %v (%v)\n%s", page, tc.page, err, out)
			}
		})
	}
}

// Without a browser the review goes on in the terminal, unless the page was
// asked for.
func TestUseCaseCmd_WhenTheBrowserDoesNotOpen(t *testing.T) {
	for _, asked := range []bool{false, true} {
		f, reviewed := &kickoffFlags{ui: asked}, false
		run := func(ctx context.Context, o kickoff.Options, id string) error {
			ok, err := o.UseCasePage(ctx, o, kickoff.UseCaseRun{ID: id, Command: "gh optivem use-case " + id, Review: func(_ context.Context, o kickoff.Options) (bool, error) {
				if reviewed = o.Reviewer == nil; !reviewed { // on the page: wait for the user
					<-ctx.Done()
					return false, ctx.Err()
				}
				return true, nil
			}})
			if err == nil && !ok {
				err = errors.New("the approval in the terminal was lost")
			}
			return err
		}
		out, err := runInProject(t, true, func(string) error { return errors.New("no browser here") }, newUseCaseCmd(), nil,
			func(cmd *cobra.Command) error { return runUseCaseCmd(cmd, f, "UC-003", true, run) })
		if asked {
			if !errors.Is(err, context.DeadlineExceeded) || reviewed || !strings.Contains(out, "http://127.0.0.1:") {
				t.Errorf("--ui: want it to wait with the address: %v\n%s", err, out)
			}
			continue
		}
		if err != nil || !reviewed || !strings.Contains(out, "no browser here") || !strings.Contains(out, "`gh optivem use-case UC-003 --ui`") {
			t.Errorf("want the reason and the review in the terminal: %v\n%s", err, out)
		}
	}
}
