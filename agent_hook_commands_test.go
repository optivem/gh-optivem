package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestAgentHookPreToolUse_CommandRefusesAndAllows(t *testing.T) {
	var code int
	orig := agentHookExit
	agentHookExit = func(c int) { code = c }
	t.Cleanup(func() { agentHookExit = orig })

	run := func(stdin string, args ...string) (int, string) {
		code = 0
		root := newRootCmd()
		var errw bytes.Buffer
		root.SetIn(strings.NewReader(stdin))
		root.SetErr(&errw)
		root.SetArgs(append([]string{"agent-hook", "pretooluse"}, args...))
		_ = root.Execute()
		return code, errw.String()
	}

	flags := []string{"--root", "/r", "--write", "system-test/at", "--deny-read", "system", "--allow-read", "system/api"}
	if c, msg := run(`{"tool_name":"Edit","tool_input":{"file_path":"/r/system-test/at/A.java"}}`, flags...); c != 0 {
		t.Errorf("allowed edit: exit %d (%s)", c, msg)
	}
	if c, msg := run(`{"tool_name":"Edit","tool_input":{"file_path":"/r/system/A.java"}}`, flags...); c != 2 || !strings.Contains(msg, "system-test/at") {
		t.Errorf("refused edit: exit %d (%q)", c, msg)
	}
	if c, _ := run(`{"tool_name":"Read","tool_input":{"file_path":"/r/system/A.java"}}`, flags...); c != 2 {
		t.Errorf("refused read: exit %d", c)
	}
	if c, _ := run(`{"tool_name":"Read","tool_input":{"file_path":"/r/system/api/routes.ts"}}`, flags...); c != 0 {
		t.Errorf("surface read: exit %d", c)
	}
	if c, _ := run(`not json`, flags...); c != 2 {
		t.Errorf("unparsable input: exit %d, want 2", c)
	}
	if c, msg := run(`{}`, "--no-such-flag"); c != 2 || !strings.Contains(msg, "fail closed") {
		t.Errorf("bad flags: exit %d (%q), want 2", c, msg)
	}
}

func TestAgentHookCmd_IsHidden(t *testing.T) {
	if !newAgentHookCmd().Hidden {
		t.Error("agent-hook must be hidden from the root help")
	}
}
