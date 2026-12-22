// node_path.go tracks which workflow nodes are executing, so every step
// written to steps.jsonl carries the node stack it ran under and the run
// view (`gh optivem run view`) can draw the run on the process diagram.
package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// wrapNodePaths wraps every node of every process so the node pushes its
// "process/NODE" frame onto rs.nodePath while it runs and pops it after.
// Sub-flow nodes stay on the stack while their sub-process runs, so the
// stack at any instant is the chain of nodes from the entry process down to
// the node executing now. Every push and pop also rewrites the run's
// step-start marker (current.json, see writeCurrentMarker), so the run view
// knows the node running now before any step of it finishes. No-op when rs
// is nil; marker write failures warn on stderr and never alter the run.
func wrapNodePaths(eng *statemachine.Engine, rs *runState, stderr io.Writer) {
	if rs == nil {
		return
	}
	rs.markerStderr = stderr
	for _, process := range eng.Processes {
		for id, node := range process.Nodes {
			if node.Fn == nil {
				continue
			}
			inner := node.Fn
			frame := process.ID + "/" + id
			node.Fn = func(ctx *statemachine.Context) statemachine.Outcome {
				rs.pushNode(frame)
				defer rs.popNode()
				return inner(ctx)
			}
			process.Nodes[id] = node
		}
	}
}

func (rs *runState) pushNode(frame string) {
	rs.mu.Lock()
	rs.nodePath = append(rs.nodePath, frame)
	rs.nodeStarts = append(rs.nodeStarts, markerNow())
	first := len(rs.nodePath) == 1
	rs.writeCurrentMarkerLocked()
	rs.mu.Unlock()
	if first {
		rs.startMarkerHeartbeat()
	}
}

func (rs *runState) popNode() {
	rs.mu.Lock()
	if n := len(rs.nodePath); n > 0 {
		rs.nodePath = rs.nodePath[:n-1]
		rs.nodeStarts = rs.nodeStarts[:n-1]
	}
	last := len(rs.nodePath) == 0
	rs.writeCurrentMarkerLocked()
	rs.mu.Unlock()
	if last {
		rs.stopMarkerHeartbeat()
	}
}

// CurrentMarkerFile is the run's step-start marker inside its run directory
// (.gh-optivem/runs/<ts>/current.json): the node stack executing now, so
// `gh optivem run view` marks the node running now and counts a long,
// otherwise silent step as activity. The driver rewrites it on every node
// entry and exit, refreshes it every markerHeartbeat while a node runs, and
// removes it once no node runs. A run killed mid-node leaves it behind; the
// run view reads it only while the run has no digest.
const CurrentMarkerFile = "current.json"

// markerHeartbeat is how often the marker is rewritten while a node runs, so
// its updated_at (and mtime) stays fresh through a step that writes nothing
// else. Well under run view's --stale-after default (30m). A variable for
// tests.
var markerHeartbeat = time.Minute

// markerNow is the marker's clock, kept apart from nowFn so the marker's
// writes never shift the step records' instants (and the heartbeat
// goroutine never reads a clock a test swaps). A variable for tests.
var markerNow = time.Now

// currentMarker is the on-disk shape of current.json.
type currentMarker struct {
	// Path is the "process/NODE" frames executing now, outermost first, the
	// node running now last.
	Path []string `json:"path"`
	// StartedAt is when the node running now (Path's last frame) started.
	StartedAt string `json:"started_at"`
	// UpdatedAt is when the marker was last written (node entry, exit or a
	// heartbeat).
	UpdatedAt string `json:"updated_at"`
}

// currentMarkerPath is the marker's path; empty when rs has no run dir
// (test fixtures that build runState without repoPath), which skips it.
func (rs *runState) currentMarkerPath() string {
	if rs.repoPath == "" || rs.runTimestamp == "" {
		return ""
	}
	return filepath.Join(rs.repoPath, ghOptivemDir, "runs", rs.runTimestamp, CurrentMarkerFile)
}

// writeCurrentMarkerLocked writes the marker for the live node stack, or
// removes it when the stack is empty. Caller holds rs.mu.
func (rs *runState) writeCurrentMarkerLocked() {
	path := rs.currentMarkerPath()
	if path == "" {
		return
	}
	var err error
	if n := len(rs.nodePath); n == 0 {
		if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) {
			err = fmt.Errorf("remove %s: %w", path, rerr)
		}
	} else {
		m := currentMarker{
			Path:      append([]string(nil), rs.nodePath...),
			StartedAt: formatStartedAt(rs.nodeStarts[n-1]),
			UpdatedAt: formatStartedAt(markerNow()),
		}
		err = writeCurrentMarker(path, m)
	}
	if err != nil && rs.markerStderr != nil {
		fmt.Fprintf(rs.markerStderr, "driver: warning: step-start marker: %v\n", err)
	}
}

// writeCurrentMarker writes m to path through a temp file and a rename, so
// a reader never sees a half-written marker.
func writeCurrentMarker(path string, m currentMarker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode marker: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create marker dir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

// markerReadWait is how long a read of the marker is retried while the driver
// is replacing it.
const markerReadWait = 2 * time.Second

// readMarkerFile reads the marker file at path. On Windows a read that meets
// the driver's rename of the file fails with a sharing violation: it is tried
// again until wait is over (optivem/gh-optivem#568). Any other error is
// returned at once.
func readMarkerFile(path string, wait time.Duration) ([]byte, error) {
	deadline := time.Now().Add(wait)
	for {
		data, err := os.ReadFile(path)
		if err == nil || !isSharingViolation(err) || !time.Now().Before(deadline) {
			return data, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// isSharingViolation tells whether err is Windows' ERROR_SHARING_VIOLATION
// (32), the file being used by another process. The number means something
// else on other systems.
func isSharingViolation(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(32))
}

// startMarkerHeartbeat starts the goroutine that refreshes the marker every
// markerHeartbeat while a node runs. No-op without a marker path.
func (rs *runState) startMarkerHeartbeat() {
	if rs.currentMarkerPath() == "" {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	rs.mu.Lock()
	rs.heartbeatStop, rs.heartbeatDone = stop, done
	rs.mu.Unlock()
	go func() {
		defer close(done)
		t := time.NewTicker(markerHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				rs.mu.Lock()
				if len(rs.nodePath) > 0 {
					rs.writeCurrentMarkerLocked()
				}
				rs.mu.Unlock()
			}
		}
	}()
}

// stopMarkerHeartbeat stops the heartbeat goroutine and waits for it, so no
// write lands after the marker was removed.
func (rs *runState) stopMarkerHeartbeat() {
	rs.mu.Lock()
	stop, done := rs.heartbeatStop, rs.heartbeatDone
	rs.heartbeatStop, rs.heartbeatDone = nil, nil
	rs.mu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}

// nodePathSnapshot returns a copy of the live node stack; nil when rs is nil
// or no node is executing (test fixtures, records made outside the walk).
func (rs *runState) nodePathSnapshot() []string {
	if rs == nil {
		return nil
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if len(rs.nodePath) == 0 {
		return nil
	}
	out := make([]string, len(rs.nodePath))
	copy(out, rs.nodePath)
	return out
}

// formatStartedAt renders a start instant for the sidecars; empty for the
// zero time so the omitempty field stays out of the line.
func formatStartedAt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

// parseStartedAt reads a sidecar start instant; an empty or malformed value
// (an older sidecar) gives the zero time, which readers show as unknown.
func parseStartedAt(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
