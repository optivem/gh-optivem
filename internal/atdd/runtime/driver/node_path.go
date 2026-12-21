// node_path.go tracks which workflow nodes are executing, so every step
// written to steps.jsonl carries the node stack it ran under and the run
// view (`gh optivem run view`) can draw the run on the process diagram.
package driver

import (
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// wrapNodePaths wraps every node of every process so the node pushes its
// "process/NODE" frame onto rs.nodePath while it runs and pops it after.
// Sub-flow nodes stay on the stack while their sub-process runs, so the
// stack at any instant is the chain of nodes from the entry process down to
// the node executing now. No-op when rs is nil.
func wrapNodePaths(eng *statemachine.Engine, rs *runState) {
	if rs == nil {
		return
	}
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
	rs.mu.Unlock()
}

func (rs *runState) popNode() {
	rs.mu.Lock()
	if n := len(rs.nodePath); n > 0 {
		rs.nodePath = rs.nodePath[:n-1]
	}
	rs.mu.Unlock()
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
