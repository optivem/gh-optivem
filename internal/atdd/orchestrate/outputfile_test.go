package orchestrate

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

type recordingClaude struct{ ran bool }

func (c *recordingClaude) Run(context.Context, clauderun.RunOpts) (clauderun.RunResult, error) {
	c.ran = true
	return clauderun.RunResult{}, nil
}

func TestLaunch_TheStaleOutputFile(t *testing.T) {
	launch := func(t *testing.T, prepare func(path string)) (*recordingClaude, string, error) {
		r := gitRepo(t)
		claude := &recordingClaude{}
		r.Cfg, r.LogDir, r.Tracker = shopConfig(t), t.TempDir(), &boardStub{body: "## Acceptance Criteria\n- UC-001.4 ..."}
		r.Claude = clauderun.Deps{Claude: claude}
		job := Job{Setting: Settings()[0], Ticket: Ticket{ID: "72", Title: "Cancel an order"}, Attempt: 1, Attempts: 2}
		opts, err := r.agentOptions(context.Background(), job)
		if err != nil {
			t.Fatal(err)
		}
		if prepare != nil {
			prepare(opts.OutputFilePath)
		}
		_, err = r.Launch(context.Background(), job)
		return claude, opts.OutputFilePath, err
	}

	t.Run("missing", func(t *testing.T) {
		claude, _, err := launch(t, nil)
		if err != nil || !claude.ran {
			t.Fatalf("a missing output file is normal: ran = %v, err = %v", claude.ran, err)
		}
	})

	t.Run("cannot be removed", func(t *testing.T) {
		// A non-empty directory cannot be removed with os.Remove.
		claude, path, err := launch(t, func(path string) { write(t, filepath.Dir(path), filepath.Base(path)+"/stale", "x") })
		if claude.ran {
			t.Error("the agent must not run over a stale output file")
		}
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("want an error naming %s, got %v", path, err)
		}
	})
}
