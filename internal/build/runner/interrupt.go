package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Interrupt handling: when the CLI receives SIGINT / SIGTERM it calls
// Interrupt instead of exiting, so a command's lock is released only after
// its child processes ended. Interrupt forwards the signal to every running
// child (docker compose, the test runner), and the runner loops stop starting
// new work, so the command returns through its normal path: deferred summaries
// and the filtered-result merge still run.

var (
	interruptMu     sync.Mutex
	interruptCtx    context.Context
	interruptCancel context.CancelFunc
	interruptSig    os.Signal
)

func init() { resetInterrupt() }

// ResetInterrupt clears a recorded interrupt. For tests.
func ResetInterrupt() { resetInterrupt() }

func resetInterrupt() {
	interruptMu.Lock()
	defer interruptMu.Unlock()
	interruptCtx, interruptCancel = context.WithCancel(context.Background())
	interruptSig = nil
}

// Interrupt records sig and forwards it to every child the runner started.
func Interrupt(sig os.Signal) {
	interruptMu.Lock()
	defer interruptMu.Unlock()
	if interruptSig == nil {
		interruptSig = sig
	}
	interruptCancel()
}

// Interrupted returns the signal passed to Interrupt, or nil.
func Interrupted() os.Signal {
	interruptMu.Lock()
	defer interruptMu.Unlock()
	return interruptSig
}

// errInterrupted is returned by runner loops that stopped because of Interrupt.
func errInterrupted() error {
	return fmt.Errorf("interrupted (%v)", Interrupted())
}

func currentInterruptCtx() context.Context {
	interruptMu.Lock()
	defer interruptMu.Unlock()
	return interruptCtx
}

// Children stay in the CLI's process group, so a terminal Ctrl+C reaches every
// descendant directly (as before); the forwarded signal covers the direct
// child for a SIGTERM sent to the CLI's pid alone. A grandchild of such a
// child only stops when the child passes the signal on. This is accepted:
// signalling a whole process group would also hit processes the child
// deliberately detached (e.g. containers' log followers) and needs
// platform-specific group setup; docker compose and the test runners forward
// SIGTERM to what they started.
//
// After Interrupt the interrupt context stays cancelled on purpose: it is
// what stops runner loops from starting new work. Post-interrupt cleanup
// (e.g. docker compose down) must therefore pass its own non-nil ctx (such as
// context.Background()) here; a nil ctx would bind the cleanup command to the
// cancelled interrupt context and kill it at once. Down and Clean do so (see
// cleanupContext), so `gh optivem test` still stops the stack after Ctrl+C.
//
// newChildCmd builds an exec.Cmd bound to the interrupt context (and ctx, when
// non-nil): on Interrupt the child receives the same signal (Kill where the
// signal cannot be delivered, e.g. Windows). No WaitDelay is set: it would
// also cut off a normal run whose grandchild keeps the output pipe open. A
// child that ignores the signal is left to the CLI's second-signal exit.
func newChildCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	if ctx == nil {
		ctx = currentInterruptCtx()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error {
		sig := Interrupted()
		if sig == nil {
			return cmd.Process.Kill() // ctx deadline, not an interrupt
		}
		if err := cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return cmd.Process.Kill()
		}
		return nil
	}
	return cmd
}

// withInterrupt derives a context from the interrupt context.
func withInterrupt(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(currentInterruptCtx(), timeout)
}
