package kickoff

import (
	"os"
	"testing"
)

// A message the user stopped or ignored needs nothing more from them.
func TestUnsentMessages(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	const list = `{"messages": [{"state": "new"}, {"state": "queued"}, {"state": "sending"}, {"state": "stopping"}, {"state": "stopped"}, {"state": "ignored"}, {"state": "answered"}, {"state": "unanswered"}]}`
	if err := os.WriteFile(l.Abs(ChatFile), []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := unsentMessages(l); n != 3 || err != nil {
		t.Errorf("%d %v, want 3", n, err)
	}
}
