package kickoff

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun_ApprovedPrototypeDeletedByHand(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newStartOver(t, &out)
	o.Redo, o.FromScratch = "", false
	if err := os.RemoveAll(filepath.Join(root, PrototypeDir)); err != nil {
		t.Fatal(err)
	}
	const missing, command = "docs/prototype is missing", "`gh optivem kickoff --redo prototype`"
	st, err := Detect(o.Layout, mustLoadProgress(t, o.Layout))
	if err != nil || !strings.Contains(st.Describe(), missing) || !strings.Contains(st.Describe(), command) {
		t.Errorf("status (err %v):\n%s", err, st.Describe())
	}
	err = Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), command) || len(fa.ran) != 0 {
		t.Fatalf("error %v, agents %v", err, fa.ran)
	}
	o.Redo = PhasePrototype // the command it names
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fa.ran, ","); got != AgentPrototyper {
		t.Fatalf("agents %s", got)
	}
}

// Ctrl+C ends the process, so nothing deferred runs: what is on disk while the
// question is open is what stays.
func TestStartOver_NoTemporaryFolderWhileAskingToDelete(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newStartOver(t, &out)
	o.Mockups = zipOf(t, nil, "home.png", "img")
	o.Interactive = true
	asked := false
	o.Confirm = func(question string) (bool, error) {
		if strings.HasPrefix(question, "Delete these files") {
			asked = true
			left, err := filepath.Glob(filepath.Join(root, "docs", ".prototype-*"))
			if err != nil || len(left) != 0 {
				t.Errorf("left behind by Ctrl+C: %v (%v)", left, err)
			}
			return true, nil
		}
		return false, nil // build on them
	}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := names(treeOf(t, root), PrototypeDir+"/"); !asked || !strings.Contains(got, "home.png") {
		t.Errorf("asked %v, prototype %q", asked, got)
	}
}
