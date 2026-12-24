package main

import (
	"bytes"
	"testing"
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
		for _, flag := range []string{"feedback", "approve", "no-commit"} {
			if got := cmd.Flags().Lookup(flag) != nil; got != tc.approves {
				t.Errorf("%v: --%s is there: %v", tc.path, flag, got)
			}
		}
	}
}

func TestUseCaseCmd_NeedsOneUseCase(t *testing.T) {
	for _, args := range [][]string{{}, {"narrative"}, {"stories", "UC-001", "UC-002"}, {"narrative", "UC-001", "--approve", "--feedback", "x"}} {
		cmd := newUseCaseCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if err := cmd.Execute(); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}
