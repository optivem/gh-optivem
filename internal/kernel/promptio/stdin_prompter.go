package promptio

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// StdinPrompter is the default line Prompter shared by the gates and actions
// packages: it writes the prompt to stderr (so it does not contaminate
// stdout-captured output) and reads one line from stdin.
//
// All instances share one bufio.Reader over os.Stdin, so buffered input one Ask
// read ahead is not lost to the next Ask. EOF with nothing read is an error,
// not an empty answer: a closed stdin must not silently read as "no issues" or
// "none". A last line without a newline is still an answer.
type StdinPrompter struct{}

var (
	stdinMu     sync.Mutex
	stdinSrc    *os.File
	stdinReader *bufio.Reader
)

// StdinReader returns the one process-wide bufio.Reader over os.Stdin. Every
// interactive prompt (StdinPrompter, the driver's approve and feedback reads,
// approval.Confirm) must read through it, so input one prompt reads ahead is
// not lost to the next. It is rebuilt when os.Stdin was swapped (tests).
func StdinReader() *bufio.Reader {
	stdinMu.Lock()
	defer stdinMu.Unlock()
	return stdinReaderLocked()
}

func stdinReaderLocked() *bufio.Reader {
	// Rebuild when os.Stdin was swapped (tests).
	if stdinReader == nil || stdinSrc != os.Stdin {
		stdinSrc, stdinReader = os.Stdin, bufio.NewReader(os.Stdin)
	}
	return stdinReader
}

// Ask implements the Prompter contract.
func (StdinPrompter) Ask(prompt string) (string, error) {
	if _, err := fmt.Fprint(os.Stderr, prompt); err != nil {
		return "", err
	}
	stdinMu.Lock()
	defer stdinMu.Unlock()
	line, err := stdinReaderLocked().ReadString('\n')
	if err != nil {
		if err == io.EOF && line != "" {
			return line, nil
		}
		if err == io.EOF {
			return "", fmt.Errorf("no input available on stdin to answer %q", strings.TrimSpace(prompt))
		}
		return "", err
	}
	return line, nil
}
