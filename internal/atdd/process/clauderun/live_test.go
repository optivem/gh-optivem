package clauderun

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeLiveEnv = "GH_OPTIVEM_TEST_LIVE_CLAUDE"

// A copy of this test program stands in for claude in the tests below. It
// answers on stdout as claude 2.1.358 does.
func init() {
	if mode := os.Getenv(fakeLiveEnv); mode != "" {
		os.Exit(fakeLiveClaude(mode))
	}
}

// fakeLiveClaude does one step of work per "step" line in the first message. It
// reads what is queued after each step, as claude does between tool calls.
func fakeLiveClaude(mode string) int {
	type in struct {
		Type      string
		UUID      string
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype     string
			MessageUUID string `json:"message_uuid"`
		}
		Message struct{ Content []struct{ Text string } }
	}
	say := func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	fmt.Println(`{"type":"args","args":"` + strings.Join(os.Args[1:], " ") + `"}`)
	var queue []in
	result := func() {
		say(`{"type":"result","session_id":"%s","result":"read %d"}`, testSession, len(queue))
	}
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		var m in
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			say("not JSON: %v", err)
			return 2
		}
		switch {
		case m.Request.Subtype == "interrupt":
			say(`{"type":"result","is_error":true,"result":"stopped with %d"}`, len(queue))
			return 1
		case m.Request.Subtype == "cancel_async_message" && mode == "error":
			say(`{"type":"control_response","response":{"subtype":"error","request_id":"%s","error":"no such request"}}`, m.RequestID)
		case m.Request.Subtype == "cancel_async_message":
			found := false
			for i := range queue {
				if queue[i].UUID == m.Request.MessageUUID {
					queue, found = append(queue[:i:i], queue[i+1:]...), true
					break
				}
			}
			say(`{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"cancelled":%v}}}`, m.RequestID, found)
		case m.Type == "user":
			queue = append(queue, m)
			text := m.Message.Content[0].Text
			if mode == "read" {
				for _, q := range queue {
					say(`{"type":"user","uuid":"%s","isReplay":true}`, q.UUID)
				}
				queue = nil
			}
			if text == "finish" {
				result()
			}
		}
	}
	return 0
}

type recorder struct {
	open   chan Deliverer
	read   chan string
	closed chan struct{}
}

func (r recorder) Open(d Deliverer) { r.open <- d }
func (r recorder) Read(id string)   { r.read <- id }
func (r recorder) Close()           { close(r.closed) }
func (r recorder) Steps([]Step)     {}

// startFakeLive runs the stand-in and returns the caller's side of it.
func startFakeLive(t *testing.T, ctx context.Context, mode, prompt string) (recorder, Deliverer, func() (RunResult, error), *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	to, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := recorder{make(chan Deliverer, 1), make(chan string, 9), make(chan struct{})}
	events := filepath.Join(t.TempDir(), "events.jsonl")
	out := &bytes.Buffer{}
	type end struct {
		res RunResult
		err error
	}
	ended := make(chan end, 1)
	go func() {
		res, err := NewClaudeRunner().Run(ctx, RunOpts{Prompt: prompt, Headless: true, Input: r, Dir: t.TempDir(), Stdout: out, Stderr: io.Discard,
			Env: []string{fakeLiveEnv + "=" + mode}, EventsLogPath: events})
		ended <- end{res, err}
	}()
	wait := func() (RunResult, error) {
		t.Helper()
		select {
		case e := <-ended:
			return e.res, e.err
		case <-time.After(30 * time.Second):
			t.Fatal("the run did not end")
			return RunResult{}, nil
		}
	}
	select {
	case d := <-r.open:
		return r, d, wait, out
	case e := <-ended:
		t.Fatalf("the run ended at once: %v", e.err)
	case <-time.After(30 * time.Second):
		t.Fatal("the run never took messages")
	}
	return r, nil, wait, out
}

func TestLive_AMessageIsReadDuringTheRun(t *testing.T) {
	r, d, wait, out := startFakeLive(t, context.Background(), "read", "work")
	if err := d.Deliver("7", "and\nfaster"); err != nil {
		t.Fatal(err)
	}
	if id := <-r.read; id != "7" {
		t.Errorf("read %q", id)
	}
	if taken, err := d.TakeBack("7"); taken || err != nil {
		t.Errorf("a message the agent has read was taken back: %v %v", taken, err)
	}
	if err := d.Deliver("8", "finish"); err != nil {
		t.Fatal(err)
	}
	res, err := wait()
	if err != nil || res.SessionID != testSession || !strings.Contains(out.String(), "read 0") {
		t.Fatalf("%+v %v %s", res, err, out)
	}
	<-r.closed
	if err := d.Deliver("9", "too late"); !errors.Is(err, ErrInputClosed) {
		t.Errorf("a message after the end: %v", err)
	}
}

func TestLive_AWaitingMessageIsTakenBackOrNeverReportedAsRead(t *testing.T) {
	r, d, wait, _ := startFakeLive(t, context.Background(), "wait", "work")
	for _, id := range []string{"1", "2"} {
		if err := d.Deliver(id, "text "+id); err != nil {
			t.Fatal(err)
		}
	}
	if taken, err := d.TakeBack("1"); !taken || err != nil {
		t.Errorf("taken back: %v %v", taken, err)
	}
	if err := d.Deliver("3", "finish"); err != nil {
		t.Fatal(err)
	}
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-r.read:
		t.Errorf("message %s is called read, but claude never said so", id)
	default:
	}
}

// Claude's error is not an answer: the message may be read or not.
func TestLive_ARefusedTakeBackIsAnError(t *testing.T) {
	_, d, wait, _ := startFakeLive(t, context.Background(), "error", "work")
	if err := d.Deliver("1", "waits"); err != nil {
		t.Fatal(err)
	}
	if taken, err := d.TakeBack("1"); taken || err == nil || !strings.Contains(err.Error(), "no such request") {
		t.Errorf("%v %v", taken, err)
	}
	if err := d.Deliver("2", "finish"); err != nil {
		t.Fatal(err)
	}
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestLive_AStoppedRunTakesTheWaitingMessagesOutFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, d, wait, out := startFakeLive(t, ctx, "wait", "work")
	if err := d.Deliver("1", "waits"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	cancel()
	if _, err := wait(); err == nil {
		t.Fatal("a stopped run is no success")
	}
	if time.Since(start) > interruptWait {
		t.Error("claude was killed instead of asked to stop")
	}
	if !strings.Contains(out.String(), "stopped with 1") { // the prompt itself
		t.Errorf("claude would go on with the waiting message: %s", out)
	}
}

func TestLiveArgsHaveNoPrompt(t *testing.T) {
	got := strings.Join(liveArgs(RunOpts{Prompt: "secret", ResumeSession: testSession}), " ")
	if want := "--resume " + testSession + " -p --input-format stream-json --replay-user-messages --output-format stream-json --verbose --allowedTools "; !strings.HasPrefix(got, want) || strings.Contains(got, "secret") {
		t.Errorf("argv %q, want it to start with %q", got, want)
	}
}
