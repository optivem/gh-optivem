package clauderun

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// ErrSessionNotFound is the error of a headless run whose
// RunOpts.ResumeSession does not exist on this computer. The agent did not
// start, so the caller may run it in a new session.
var ErrSessionNotFound = errors.New("claude has no session with this id")

// sessionArgs are the `claude` flags that name or continue a session.
func sessionArgs(opts RunOpts) []string {
	switch {
	case opts.ResumeSession != "":
		return []string{"--resume", opts.ResumeSession}
	case opts.SessionID != "":
		return []string{"--session-id", opts.SessionID}
	}
	return nil
}

// sessionOutcome reads, from the output of a failed or finished headless run,
// the id of its session and whether claude did not find the session to resume.
//
// For an unknown id claude (2.1) exits 1 before any model call, with
// "No conversation found with session ID: <id>" on stderr and in the `errors`
// of its result event, whose `startup_failure_reason` is
// "resume_target_not_found". Only these exact signs count: any other failure
// must stay a failure.
func sessionOutcome(stdout, stderr []byte, resume string) (sessionID string, notFound bool) {
	type result struct {
		Type      string   `json:"type"`
		SessionID string   `json:"session_id"`
		Reason    string   `json:"startup_failure_reason"`
		Errors    []string `json:"errors"`
	}
	var last result
	for line := range bytes.Lines(stdout) {
		var event result
		if json.Unmarshal(line, &event) == nil && event.Type == "result" {
			last = event
		}
	}
	if resume == "" {
		return last.SessionID, false
	}
	message := "No conversation found with session ID: " + resume
	notFound = last.Reason == "resume_target_not_found" || slices.Contains(last.Errors, message)
	for line := range strings.Lines(string(stderr)) {
		notFound = notFound || strings.TrimSpace(line) == message
	}
	return last.SessionID, notFound
}
