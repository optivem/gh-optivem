package kickoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// ImplementError is the failure of one story's `gh optivem implement` child.
// ExitCode is the child's exit code (the headless result contract: 1 failed, 2
// needs-approval) and Result its last stdout line, the JSON result, when it
// printed one.
type ImplementError struct {
	Story    Created
	ExitCode int
	Result   string
	Err      error
}

func (e *ImplementError) Error() string { return e.Err.Error() }
func (e *ImplementError) Unwrap() error { return e.Err }

// NeedsApprovalError is the yield of an autopilot run that reached a gate
// needing a human (a kickoff checkpoint, or a story's approval gate).
type NeedsApprovalError struct {
	Gate     string
	Question string
}

func (e *NeedsApprovalError) Error() string {
	return fmt.Sprintf("needs approval at %s: %s", e.Gate, e.Question)
}

// lastLineWriter forwards writes and remembers the last non-empty line, which
// for a headless child is its JSON result.
type lastLineWriter struct {
	w    io.Writer
	buf  bytes.Buffer
	last string
}

func (l *lastLineWriter) Write(p []byte) (int, error) {
	l.buf.Write(p)
	for {
		line, err := l.buf.ReadString('\n')
		if err != nil {
			l.buf.WriteString(line)
			break
		}
		if t := strings.TrimSpace(line); t != "" {
			l.last = t
		}
	}
	return l.w.Write(p)
}

func (l *lastLineWriter) Last() string {
	if t := strings.TrimSpace(l.buf.String()); t != "" {
		return t
	}
	return l.last
}

// ExecImplement returns an ImplementFunc that runs `gh optivem implement` on a
// story in a child process, headless and auto-approving below the human tier.
func ExecImplement(root string, stdout, stderr io.Writer, extraArgs ...string) ImplementFunc {
	return func(ctx context.Context, s Created) error {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("locate gh-optivem binary: %w", err)
		}
		args := append([]string{"--auto"}, extraArgs...)
		args = append(args, "implement", s.ID, "--headless")
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = root
		out := &lastLineWriter{w: stdout}
		cmd.Stdout, cmd.Stderr = out, stderr
		err = cmd.Run()
		if err == nil {
			return nil
		}
		ie := &ImplementError{Story: s, ExitCode: 1, Result: out.Last(), Err: err}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ie.ExitCode = ee.ExitCode()
		}
		return ie
	}
}
