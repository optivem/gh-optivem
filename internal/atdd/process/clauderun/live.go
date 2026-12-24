package clauderun

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Input is the caller's side of a headless run that takes messages while it
// works, as the chat of Claude Code does (RunOpts.Input). Its methods are
// called from the run's own goroutines.
type Input interface {
	// Open gives the caller what it sends messages with. It is called once
	// claude runs; a run that fails to start never calls it.
	Open(Deliverer)
	// Read says that the agent has read the message with this id. It is only
	// called when claude reported it.
	Read(id string)
	// Steps gives all steps the agent named for its work, after each change.
	Steps([]Step)
	// Close says that the run takes no more messages. A message that was sent
	// and not read may still be read until the run returns.
	Close()
}

// Deliverer sends messages to a running agent.
type Deliverer interface {
	// Deliver hands text in. The agent reads it between two steps of its work.
	Deliver(id, text string) error
	// TakeBack removes a message; false means that the agent has read it. After
	// the end of the run's input a message that was sent can't be removed any
	// more, and it is not known yet whether the agent reads it: ErrInputClosed.
	TakeBack(id string) (bool, error)
}

// ErrInputClosed refuses a message to a run that is ending.
var ErrInputClosed = errors.New("the agent is finishing and takes no more messages")

const (
	// takeBackWait is how long claude may take to say whether it removed a
	// message. It answers at once, also while the model works.
	takeBackWait = 10 * time.Second
	// interruptWait is how long a stopped run may take to end by itself before
	// it is killed.
	interruptWait = 5 * time.Second
)

// liveArgs is headlessArgs for a run with an Input: the prompt and the messages
// arrive on stdin, and claude repeats each one on stdout when the agent reads it.
func liveArgs(opts RunOpts) []string {
	args := headlessArgs(opts, "")
	for i, a := range args {
		if a == "-p" { // the prompt after it is not an argument here
			return append(append(args[:i+1:i+1], "--input-format", "stream-json", "--replay-user-messages"), args[i+2:]...)
		}
	}
	return args
}

// live is the running side of an Input. As a writer it reads claude's stdout.
type live struct {
	input Input

	mu     sync.Mutex
	stdin  io.WriteCloser
	closed bool
	sent   map[string]string       // the uuid claude knows an unread message by, to the caller's id
	read   map[string]bool         // the ids of the messages the agent has read
	asked  map[string]chan removal // take-backs that wait for claude's answer
	line   []byte                  // the start of a line that is not complete
	steps  stepReader
}

// removal is claude's answer to a take-back. err says that claude could not
// tell, so the message may be read or not.
type removal struct {
	taken bool
	err   error
}

// startLive connects cmd to input. Call begin after cmd started and end after
// it ended.
func startLive(cmd *exec.Cmd, input Input) (*live, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	l := &live{input: input, stdin: stdin, sent: map[string]string{}, read: map[string]bool{}, asked: map[string]chan removal{}}
	// A killed claude can leave a child process behind that goes on writing, so
	// it is asked to stop first.
	cmd.Cancel = func() error {
		asked := make(chan error, 1)
		go func() { asked <- l.interrupt() }()
		select {
		case err := <-asked:
			if err == nil {
				return nil
			}
		case <-time.After(interruptWait): // claude doesn't read its stdin
		}
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = interruptWait
	return l, nil
}

func (l *live) begin(prompt string) error {
	if err := l.write(userMessage(uuid.NewString(), prompt)); err != nil {
		return fmt.Errorf("give claude its instructions: %w", err)
	}
	l.input.Open(l)
	return nil
}

// end releases a caller that still waits.
func (l *live) end() {
	l.close()
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, answer := range l.asked {
		close(answer)
		delete(l.asked, id)
	}
}

func userMessage(id, text string) any {
	return map[string]any{"type": "user", "uuid": id, "message": map[string]any{"role": "user", "content": []any{map[string]string{"type": "text", "text": text}}}}
}

func control(id, subtype, message string) any {
	request := map[string]string{"subtype": subtype}
	if message != "" {
		request["message_uuid"] = message
	}
	return map[string]any{"type": "control_request", "request_id": id, "request": request}
}

func (l *live) write(what any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.writeLocked(what)
}

func (l *live) writeLocked(what any) error {
	if l.closed {
		return ErrInputClosed
	}
	data, err := json.Marshal(what)
	if err != nil {
		return err
	}
	_, err = l.stdin.Write(append(data, '\n'))
	return err
}

func (l *live) Deliver(id, text string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := uuid.NewString()
	if err := l.writeLocked(userMessage(key, text)); err != nil {
		return err
	}
	l.sent[key] = id
	return nil
}

func (l *live) TakeBack(id string) (bool, error) {
	l.mu.Lock()
	key := ""
	for k, v := range l.sent {
		if v == id {
			key = k
		}
	}
	if key == "" { // read, or claude never got it
		defer l.mu.Unlock()
		return !l.read[id], nil
	}
	request, answer := uuid.NewString(), make(chan removal, 1)
	if err := l.writeLocked(control(request, "cancel_async_message", key)); err != nil {
		l.mu.Unlock()
		return false, err
	}
	l.asked[request] = answer
	l.mu.Unlock()
	select {
	case got, ok := <-answer:
		if !ok {
			return false, ErrInputClosed
		}
		if got.taken {
			l.mu.Lock()
			delete(l.sent, key)
			l.mu.Unlock()
		}
		return got.taken, got.err
	case <-time.After(takeBackWait):
		return false, errors.New("claude did not say whether the agent read the message")
	}
}

// interrupt stops the agent. The messages it has not read are taken out first,
// or claude would begin to work on them.
func (l *live) interrupt() error {
	l.mu.Lock()
	var err error
	for key := range l.sent {
		err = errors.Join(err, l.writeLocked(control(uuid.NewString(), "cancel_async_message", key)))
	}
	err = errors.Join(err, l.writeLocked(control(uuid.NewString(), "interrupt", "")))
	l.mu.Unlock()
	l.close()
	return err
}

// close ends claude's stdin: it finishes what it has, and exits.
func (l *live) close() {
	l.mu.Lock()
	was := l.closed
	l.closed = true
	if !was {
		l.stdin.Close()
	}
	l.mu.Unlock()
	if !was {
		l.input.Close()
	}
}

// Write takes claude's stdout and acts on every complete line.
func (l *live) Write(p []byte) (int, error) {
	l.line = append(l.line, p...)
	for {
		i := bytes.IndexByte(l.line, '\n')
		if i < 0 {
			return len(p), nil
		}
		l.event(l.line[:i])
		l.line = l.line[i+1:]
	}
}

func (l *live) event(line []byte) {
	if l.steps.event(line) {
		l.input.Steps(l.steps.list())
	}
	var e struct {
		Type     string `json:"type"`
		UUID     string `json:"uuid"`
		IsReplay bool   `json:"isReplay"`
		Response struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Error     string `json:"error"`
			Response  struct {
				Cancelled *bool `json:"cancelled"`
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(line, &e) != nil {
		return // the run's own reading of stdout reports what matters
	}
	switch {
	case e.Type == "user" && e.IsReplay:
		l.mu.Lock()
		id, ok := l.sent[e.UUID]
		delete(l.sent, e.UUID)
		l.read[id] = true
		l.mu.Unlock()
		if ok {
			l.input.Read(id)
		}
	case e.Type == "control_response":
		l.mu.Lock()
		if answer, ok := l.asked[e.Response.RequestID]; ok {
			var got removal
			switch cancelled := e.Response.Response.Cancelled; {
			case e.Response.Subtype == "error":
				got.err = fmt.Errorf("claude could not take the message back: %s", e.Response.Error)
			case cancelled == nil:
				got.err = errors.New("claude did not say whether it took the message back")
			default:
				got.taken = *cancelled
			}
			answer <- got
			delete(l.asked, e.Response.RequestID)
		}
		l.mu.Unlock()
	case e.Type == "result":
		// The work is done. A message that came in just before is still worked
		// on, with a result of its own.
		l.close()
	}
}
