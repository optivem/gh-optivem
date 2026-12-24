package humansession

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
)

// Every platform: the prompt argument is one line, and the file it names holds
// the whole prompt until cleanup.
func TestPromptFileArgs_AMultiLinePromptGoesToAFile(t *testing.T) {
	dir, prompt := t.TempDir(), "line one\nVERDICT: approve"
	args, cleanup, err := promptFileArgs(dir, []string{"claude", "-p", prompt})
	if err != nil {
		t.Fatal(err)
	}
	arg := args[len(args)-1]
	files, _ := filepath.Glob(filepath.Join(dir, ".atdd-prompt-*"))
	if len(args) != 3 || strings.Contains(arg, "\n") || len(files) != 1 || !strings.Contains(arg, filepath.Base(files[0])) {
		t.Fatalf("args %q, files %v", args, files)
	}
	if b, _ := os.ReadFile(files[0]); string(b) != prompt {
		t.Errorf("the file holds %q", b)
	}
	cleanup()
	if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
		t.Errorf("the prompt file stays after cleanup: %v", err)
	}
}

// cmdStandIn is a claude.cmd that keeps its arguments and every prompt file of
// its working directory, and gives its verdict only on the second run.
const cmdStandIn = `@echo off
>>"%~dp0got.txt" echo %*
if exist .atdd-prompt-*.tmp.md type .atdd-prompt-*.tmp.md >>"%~dp0got.txt"
if exist "%~dp0asked" goto verdict
echo asked>"%~dp0asked"
echo Should I post this?
exit /b 0
:verdict
echo VERDICT: approve
`

// On Windows the npm `claude` is a .cmd file, and cmd.exe cuts its arguments at
// the first newline: the review's prompt and the verdict follow-up must reach it
// whole (optivem/gh-optivem#598).
func TestPromptsReachAClaudeCmdWhole(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a .cmd stand-in runs on Windows only")
	}
	bin := filepath.Join(t.TempDir(), "claude.cmd")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(cmdStandIn, "\n", "\r\n")), 0o755); err != nil {
		t.Fatal(err)
	}
	got := func() string {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(bin), "got.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	wantWhole := func(who, prompt string) {
		t.Helper()
		if !strings.Contains(got(), strings.TrimSpace(prompt)) {
			t.Errorf("%s did not get its whole prompt:\n%s", who, got())
		}
	}
	noFileLeft := func(dir string) {
		t.Helper()
		if left, _ := filepath.Glob(filepath.Join(dir, ".atdd-prompt-*")); len(left) != 0 {
			t.Errorf("prompt files left behind: %v", left)
		}
	}
	job := &orchestrate.Job{Ticket: orchestrate.Ticket{ID: "7"}}
	r := Reviews()[2]

	dir, logDir := t.TempDir(), t.TempDir()
	ai := &AIReviewer{Person: AIReviewerPerson("ann"), Dir: dir, LogDir: logDir, Binary: bin}
	if err := ai.Open(context.Background(), r, job); err != nil {
		t.Fatalf("%v; claude got:\n%s", err, got())
	}
	for _, suffix := range []string{"", "-verdict"} {
		b, err := os.ReadFile(filepath.Join(logDir, "7-"+r.Skill+"-0"+suffix+".prompt.md"))
		if err != nil {
			t.Fatal(err)
		}
		wantWhole("the AI reviewer"+suffix, string(b))
	}
	noFileLeft(dir)

	if err := os.Remove(filepath.Join(filepath.Dir(bin), "got.txt")); err != nil {
		t.Fatal(err)
	}
	prompt, err := RenderSkill(r, job, "ann")
	if err != nil {
		t.Fatal(err)
	}
	l := &ClaudeLauncher{Person: "ann", Dir: dir, Binary: bin, Stdout: io.Discard, Stderr: io.Discard}
	if err := l.Open(context.Background(), r, job); err != nil {
		t.Fatal(err)
	}
	wantWhole("the person's session", prompt)
	noFileLeft(dir)
}
