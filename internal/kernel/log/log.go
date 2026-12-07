// Package log provides colored logging helpers.
//
// Colors are produced via github.com/fatih/color, which auto-honors NO_COLOR
// and FORCE_COLOR, detects TTY (so piped/redirected output is clean text),
// and handles Windows terminals via go-colorable.
//
// Levels:
//
//	Debug   — only shown with --verbose. Use for retry/wait chatter etc.
//	Info    — suppressed with --quiet. Normal in-progress status ("> …").
//	Success — always shown. Step/operation success ("OK …").
//	Warn    — always shown on stderr. Recoverable issue.
//	Error   — always shown on stderr. Operation failed but program continues.
//	Fatal   — always shown on stderr; panics/exits.
//
// When --log-file is set, every level (including Debug) is mirrored to the
// file as plain text (no ANSI), regardless of --quiet. The file is the full
// audit trail; terminal output is the filtered human view.
package log

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fatih/color"
)

const prefixedLineFmt = "%s %s\n"

// Plain-text prefixes for file mirror. Kept in sync with the colored prefixes.
const (
	plainDebug   = "DBG"
	plainInfo    = ">"
	plainSuccess = "OK"
	plainWarn    = "WARN"
	plainError   = "FAIL"
	plainFatal   = "FATAL:"
)

var (
	prefixDebug   = color.New(color.FgMagenta).SprintFunc()
	prefixInfo    = color.New(color.FgCyan).SprintFunc()
	prefixSuccess = color.New(color.FgGreen).SprintFunc()
	prefixWarn    = color.New(color.FgYellow).SprintFunc()
	prefixError   = color.New(color.FgRed).SprintFunc()
)

// Package state, set once by Init. Package-level globals are acceptable for a
// single-process CLI.
var (
	verbose bool
	quiet   bool
	logFile *os.File
)

// Init configures verbosity and (optionally) mirrors all output to logFilePath.
// Verbose and quiet are mutually exclusive (config validates that earlier).
// Returns an error if the log file cannot be opened.
func Init(isVerbose, isQuiet bool, logFilePath string) error {
	verbose = isVerbose
	quiet = isQuiet
	if logFilePath == "" {
		return nil
	}
	f, err := os.OpenFile(logFilePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("open log file %s: %w", logFilePath, err)
	}
	logFile = f
	return nil
}

// Close flushes and closes the log file, if one was opened. Call from a defer
// in runInit to ensure the file is written before exit.
func Close() {
	if logFile != nil {
		logFile.Close()
		logFile = nil
	}
}

// writeFile appends a plain-prefixed line to the log file if one is open.
// Failures are ignored (stdout/stderr remain the primary channel).
func writeFile(prefix, msg string) {
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, prefixedLineFmt, prefix, msg)
}

// Debug prints a diagnostic line only when --verbose is set. Goes to stdout.
// Always mirrored to the log file.
func Debug(msg string) {
	writeFile(plainDebug, msg)
	if !verbose {
		return
	}
	fmt.Fprintf(color.Output, prefixedLineFmt, prefixDebug("DBG"), msg)
}

func Debugf(format string, args ...any) {
	Debug(fmt.Sprintf(format, args...))
}

// Info prints an in-progress status line. Suppressed by --quiet. Goes to stdout.
// Always mirrored to the log file. A wall-clock timestamp is prepended to the
// message so long runs (~45min manual-test) can be correlated after the fact.
func Info(msg string) {
	ts := time.Now().Format("15:04:05")
	writeFile(plainInfo, fmt.Sprintf("[%s] %s", ts, msg))
	if quiet {
		return
	}
	colored := fmt.Sprintf("%s %s", color.New(color.Faint).Sprintf("[%s]", ts), msg)
	fmt.Fprintf(color.Output, prefixedLineFmt, prefixInfo(">"), colored)
}

func Infof(format string, args ...any) {
	Info(fmt.Sprintf(format, args...))
}

// Success prints a positive completion line. Always shown. Goes to stdout.
func Success(msg string) {
	writeFile(plainSuccess, msg)
	fmt.Fprintf(color.Output, prefixedLineFmt, prefixSuccess("OK"), msg)
}

func Successf(format string, args ...any) {
	Success(fmt.Sprintf(format, args...))
}

// Warn prints a warning. Always shown. Goes to stderr (Unix convention).
func Warn(msg string) {
	writeFile(plainWarn, msg)
	fmt.Fprintf(color.Error, prefixedLineFmt, prefixWarn("WARN"), msg)
}

func Warnf(format string, args ...any) {
	Warn(fmt.Sprintf(format, args...))
}

// Error prints an error that does not stop the program. Always shown. Goes to stderr.
func Error(msg string) {
	writeFile(plainError, msg)
	fmt.Fprintf(color.Error, prefixedLineFmt, prefixError("FAIL"), msg)
}

func Errorf(format string, args ...any) {
	Error(fmt.Sprintf(format, args...))
}

// StepDone prints a success line for a completed step. "Step N/M" renders in
// cyan bold (matching the phase header for visual consistency) and the
// duration is dimmed on the terminal; the log file mirror receives a
// plain-text version so it stays ANSI-free.
func StepDone(pos, total int, duration string) {
	ts := time.Now().Format("15:04:05")
	plain := fmt.Sprintf("[%s] Step %d/%d done (%s)", ts, pos, total, duration)
	colored := fmt.Sprintf("%s %s done %s",
		color.New(color.Faint).Sprintf("[%s]", ts),
		color.New(color.FgCyan, color.Bold).Sprintf("Step %d/%d", pos, total),
		color.New(color.Faint).Sprintf("(%s)", duration))
	writeFile(plainSuccess, plain)
	fmt.Fprintf(color.Output, prefixedLineFmt, prefixSuccess("OK"), colored)
}

// Section prints a lightweight subsection label — e.g. grouping the "Tools:"
// / "Scopes:" / "Environment variables:" checks under `environment verify`
// — without PhaseHeader's full banner (blank lines + rule), which is sized
// for a scaffold's handful of major phases, not several short groups within
// one pass. No timestamp, unlike Info: a section label isn't a point-in-time
// status update, it's a heading over the lines that follow it. Rendered bold
// + uppercased so it reads as a heading rather than another log line;
// suppressed by --quiet like Info, since it has no meaning without the check
// lines it groups. The log file mirror stays plain (no ANSI) but keeps the
// uppercasing so a grepped log file visually matches the terminal.
//
// A blank line always precedes the heading (terminal and file alike) so a
// section reads as its own block instead of running straight into the
// previous section's last line — no blank line follows, so the heading
// stays visually attached to the content it introduces.
func Section(title string) {
	heading := strings.ToUpper(title)
	if logFile != nil {
		fmt.Fprintln(logFile)
	}
	writeFile(plainInfo, heading)
	if quiet {
		return
	}
	fmt.Println()
	color.New(color.Bold, color.FgCyan).Println(heading)
}

// PhaseHeader prints a phase banner like:
//
//	Phase 1/5 · Setup repository
//	────────────────────────────
//
// The title line renders in cyan bold on the terminal (matching the step
// counter color for visual consistency); the rule beneath is dimmed so the
// title stands out as the primary visual. Plain text (no ANSI, no rule) goes
// to the log file so the audit trail stays readable.
func PhaseHeader(idx, total int, name string) {
	title := fmt.Sprintf("Phase %d/%d · %s", idx, total, name)
	writeFile(plainInfo, title)
	fmt.Println()
	color.New(color.FgCyan, color.Bold).Println(title)
	// Rule length matches the title's visual width (rune count, not byte count
	// — `·` is 2 bytes in UTF-8).
	rule := strings.Repeat("─", len([]rune(title)))
	color.New(color.Faint).Println(rule)
	fmt.Println()
}

// StepError is a sentinel type used by Fatal to allow the step runner to catch failures.
type StepError struct {
	Msg string
}

func (e *StepError) Error() string { return e.Msg }

// Fatal prints an error and panics with a StepError (caught by the step runner).
// For use during step execution. For pre-validation failures, use FatalExit.
func Fatal(msg string) {
	writeFile(plainFatal, msg)
	fmt.Fprintf(color.Error, prefixedLineFmt, prefixError(plainFatal), msg)
	panic(&StepError{Msg: msg})
}

func Fatalf(format string, args ...any) {
	Fatal(fmt.Sprintf(format, args...))
}

// FatalExitHook, when set, is called by FatalExit with the message after it is
// printed and before the process exits. `init --json` uses it to put a JSON
// object with an error field on stdout so a pipe into jq never gets empty input.
var FatalExitHook func(msg string)

// FatalExit prints an error and exits immediately. Use for pre-validation failures only.
func FatalExit(msg string) {
	writeFile(plainFatal, msg)
	fmt.Fprintf(color.Error, prefixedLineFmt, prefixError(plainFatal), msg)
	if FatalExitHook != nil {
		FatalExitHook(msg)
	}
	Close()
	os.Exit(1)
}
