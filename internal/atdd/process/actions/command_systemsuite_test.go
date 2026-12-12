package actions

import (
	"bytes"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// TestRunCommand_SystemSuiteNarrowsSystemStart: a start-system call that binds
// system-suite renders `--suite=<it>` onto `gh optivem system start` (a
// stub-only start for acceptance); unbound it renders the plain start, and an
// inherited `suite` never narrows a start.
func TestRunCommand_SystemSuiteNarrowsSystemStart(t *testing.T) {
	cases := []struct {
		name        string
		command     string
		systemSuite string
		suite       string
		want        string
	}{
		{name: "bound narrows the start", command: "gh optivem system start", systemSuite: "acceptance", want: "gh optivem system start --suite=acceptance"},
		{name: "restart bound narrows too", command: "gh optivem system start --restart", systemSuite: "contract-stub", want: "gh optivem system start --restart --suite=contract-stub"},
		{name: "unbound starts every system", command: "gh optivem system start", want: "gh optivem system start"},
		{name: "inherited suite does not narrow", command: "gh optivem system start", suite: "acceptance", want: "gh optivem system start"},
		{name: "other commands ignore system-suite", command: "gh optivem system build", systemSuite: "acceptance", want: "gh optivem system build"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sh := &fakeShell{out: []byte("OK")}
			a := newActions(Deps{Shell: sh, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
			ctx := statemachine.NewContext()
			ctx.Params["command"] = tc.command
			if tc.systemSuite != "" {
				ctx.Params[ParamSystemSuite] = tc.systemSuite
			}
			if tc.suite != "" {
				ctx.Params["suite"] = tc.suite
			}
			if out := a.runCommand(ctx); out.Err != nil {
				t.Fatalf("unexpected err: %v", out.Err)
			}
			if len(sh.calls) != 1 || sh.calls[0] != tc.want {
				t.Fatalf("shell calls = %q, want [%q]", sh.calls, tc.want)
			}
		})
	}
}
