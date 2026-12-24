package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

func TestKickoffCmdShape(t *testing.T) {
	cmd := newKickoffCmd()
	for _, flag := range []string{"description", "description-file", "mockups", "mockups-as-is", "from-scratch", "yes", "feedback", "approve", "no-commit", "redo", "autopilot", "status", "ui"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("missing --%s", flag)
		}
	}
	phase, _, err := cmd.Find([]string{"phase"})
	if err != nil || phase.Name() != "phase" || !phase.Hidden {
		t.Fatalf("phase subcommand must exist and be hidden: %v", err)
	}
}

func TestKickoffUI_RefusesTheUnattendedFlags(t *testing.T) {
	for _, other := range []string{"--approve", "--autopilot", "--status"} {
		cmd := newKickoffCmd()
		cmd.SetArgs([]string{"--ui", other})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "ui") {
			t.Errorf("--ui %s: error = %v", other, err)
		}
	}
}

func TestKickoffRegisteredOnRoot(t *testing.T) {
	cmd, _, err := newRootCmd().Find([]string{"kickoff"})
	if err != nil || cmd.Name() != "kickoff" {
		t.Fatalf("kickoff not registered: %v", err)
	}
}

func TestKickoffAutopilotReport_PinsHeadlessResultContract(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
		code int
		step string
		gate string
	}{
		{"done", nil, driver.ResultDone, 0, "", ""},
		{"setup failure", errors.New("load config"), driver.ResultFailed, 1, "", ""},
		{"story failed", fmt.Errorf("autopilot stopped: %w", &kickoff.ImplementError{Story: kickoff.Created{ID: "12"}, ExitCode: 1, Err: errors.New("exit status 1")}), driver.ResultFailed, 1, "12", ""},
		{"story needs approval", fmt.Errorf("autopilot stopped: %w", &kickoff.ImplementError{Story: kickoff.Created{ID: "12"}, ExitCode: 2, Result: `{"result":"needs-approval","gate":"ASK_HUMAN","question":"ok?"}`, Err: errors.New("exit status 2")}), driver.ResultNeedsApproval, driver.ExitCodePendingHuman, "", "ASK_HUMAN"},
		{"checkpoint", &kickoff.NeedsApprovalError{Gate: "mockup", Question: "review it"}, driver.ResultNeedsApproval, driver.ExitCodePendingHuman, "", "mockup"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			stdout.WriteString("progress line\n")
			code := finishKickoffAutopilot(&stdout, &stderr, tc.err)
			if code != tc.code {
				t.Errorf("exit code = %d, want %d", code, tc.code)
			}
			lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
			var got driver.RunReport
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &got); err != nil {
				t.Fatalf("last stdout line is not the JSON result: %q (%v)", lines[len(lines)-1], err)
			}
			if got.Result != tc.want || got.FailedStep != tc.step || got.Gate != tc.gate {
				t.Errorf("report = %+v", got)
			}
			if tc.want == driver.ResultFailed && got.Error == "" {
				t.Error("a failed result always sets error")
			}
		})
	}
}

func TestKickoffHelp_DocumentsHeadlessResultAndExitCodes(t *testing.T) {
	long := newKickoffCmd().Long
	for _, want := range []string{"exit 0", "exit 1", "exit 2", `"result":"done"`, `"result":"failed"`, `"result":"needs-approval"`, "--no-commit records the approvals"} {
		if !strings.Contains(long, want) {
			t.Errorf("kickoff --help lacks %q", want)
		}
	}
}
