package clauderun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const testSession = "c290fd69-ebc8-4fa9-8bcb-1452a23753a1"

func TestHeadlessArgs_Session(t *testing.T) {
	for want, opts := range map[string]RunOpts{
		"--session-id " + testSession: {SessionID: testSession},
		"--resume " + testSession:     {ResumeSession: testSession},
	} {
		if got := strings.Join(headlessArgs(opts, "P"), " "); !strings.HasPrefix(got, want+" -p P ") {
			t.Errorf("argv %q lacks %q before the prompt", got, want)
		}
	}
	if got := strings.Join(headlessArgs(RunOpts{}, "P"), " "); strings.Contains(got, "session") || strings.Contains(got, "--resume") {
		t.Errorf("no session asked for, but argv is %q", got)
	}
}

// fakeClaudeCLI puts a `claude` on the PATH that prints the two texts and
// exits with code.
func fakeClaudeCLI(t *testing.T, stdout, stderr, code string) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"out.txt": stdout, "err.txt": stderr}
	if runtime.GOOS == "windows" {
		files["claude.bat"] = "@type \"%~dp0out.txt\"\r\n@type \"%~dp0err.txt\" 1>&2\r\n@exit /b " + code + "\r\n"
	} else {
		files["claude"] = "#!/bin/sh\ncat \"$(dirname \"$0\")/out.txt\"\ncat \"$(dirname \"$0\")/err.txt\" >&2\nexit " + code + "\n"
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The outputs are what claude 2.1.358 prints for an unknown session id; an
// older version may print only the stderr line.
func TestRunHeadless_ResumeOutcomes(t *testing.T) {
	message := "No conversation found with session ID: " + testSession
	cases := map[string]struct {
		stdout, stderr, code string
		notFound, fails      bool
	}{
		"unknown session": {
			stdout: `{"type":"result","is_error":true,"num_turns":0,"session_id":"` + testSession + `","errors":["` + message + `"],"startup_failure_reason":"resume_target_not_found"}` + "\n",
			stderr: "Warning: something else\n" + message + "\n", code: "1", notFound: true, fails: true,
		},
		"only the message": {stderr: message + "\n", code: "1", notFound: true, fails: true},
		"another failure": {
			stdout: `{"type":"result","is_error":true,"session_id":"` + testSession + `","result":"You reached your usage limit"}` + "\n",
			code:   "1", fails: true,
		},
		"the agent quotes the message": {
			stdout: `{"type":"assistant","message":{"content":[{"type":"text","text":"` + message + `"}]}}` + "\n" + `{"type":"result","session_id":"` + testSession + `","result":"` + message + `"}` + "\n",
			code:   "1", fails: true,
		},
		"another session's message": {stderr: "No conversation found with session ID: 1\n", code: "1", fails: true},
		"continued":                 {stdout: `{"type":"result","session_id":"` + testSession + `","result":"Done"}` + "\n", code: "0"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fakeClaudeCLI(t, tc.stdout, tc.stderr, tc.code)
			var out, errOut bytes.Buffer
			res, err := NewClaudeRunner().Run(context.Background(), RunOpts{Prompt: "x", Headless: true, ResumeSession: testSession, Dir: t.TempDir(), Stdout: &out, Stderr: &errOut})
			if (err != nil) != tc.fails || errors.Is(err, ErrSessionNotFound) != tc.notFound {
				t.Fatalf("err = %v", err)
			}
			if err == nil && res.SessionID != testSession {
				t.Errorf("session id = %q", res.SessionID)
			}
			if tc.stderr != "" && !strings.Contains(errOut.String(), strings.TrimSpace(tc.stderr)[:20]) {
				t.Errorf("claude's stderr is not passed on: %q", errOut.String())
			}
		})
	}
}
