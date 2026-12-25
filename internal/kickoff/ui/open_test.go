package ui

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// load requests the state with the page's key, as the page does when a browser
// loaded it.
func load(url string) error {
	base, secret, _ := strings.Cut(url, "/#")
	req, err := http.NewRequest("GET", base+"/api/state?seen=-1", nil)
	if err != nil {
		return err
	}
	req.Header.Set(secretHeader, secret)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// A page nobody has to have is given up when the browser didn't load it, before
// kickoff did anything.
func TestAPageThatDoesNotOpenIsGivenUp(t *testing.T) {
	defer func(d time.Duration) { openWait = d }(openWait)
	openWait = 50 * time.Millisecond
	for _, tc := range []struct {
		name string
		open func(string) error
		want string
	}{
		{"the opener fails", func(string) error { return errors.New("no display") }, "no display"},
		{"nothing loads it", func(string) error { return nil }, "not loaded within 50ms"},
	} {
		p := projectWithoutContext(t)
		var out bytes.Buffer
		p.opts.Stdout = &out
		err := Run(context.Background(), p.opts, Browser{Open: tc.open})
		if !errors.Is(err, ErrNotOpened) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v", tc.name, err)
		}
		if p.agents.ran() != "" || strings.Contains(out.String(), "http://") {
			t.Errorf("%s: kickoff started: %q\n%s", tc.name, p.agents.ran(), out.String())
		}
	}
}

func TestAPageTheBrowserLoadsRunsKickoff(t *testing.T) {
	p := projectWithoutContext(t)
	b := &browser{t: t, agents: p.agents, done: make(chan error, 1)}
	url := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		b.done <- Run(ctx, p.opts, Browser{Open: func(u string) error { url <- u; return load(u) }})
	}()
	b.base, b.secret, _ = strings.Cut(<-url, "/#")
	b.until(statusWaiting, kickoff.PhaseContext)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
}

func TestWaitingForTheBrowserEndsWithTheRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	err := Run(ctx, projectWithoutContext(t).opts, Browser{Open: func(string) error { cancel(); return nil }})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotOpened) {
		t.Errorf("error = %v", err)
	}
}
