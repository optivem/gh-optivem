package pipelines

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// API answers one GitHub REST GET (a path such as
// "repos/o/r/actions/workflows") with the response body.
type API func(path string) ([]byte, error)

const (
	callTimeout  = 60 * time.Second
	maxParallel  = 8
	apiVersion   = "X-GitHub-Api-Version: 2026-03-10"
	retryBackoff = 2 * time.Second
)

// GH returns an API that calls `gh api`, at most maxParallel calls at once. A
// server error or a timeout is tried once more. log, when set, is told of
// every call.
func GH(log func(path string, ok bool)) API {
	slots := make(chan struct{}, maxParallel)
	var mu sync.Mutex
	return func(path string) ([]byte, error) {
		slots <- struct{}{}
		defer func() { <-slots }()
		body, err := ghCall(path)
		if err != nil && transient(err) {
			time.Sleep(retryBackoff)
			body, err = ghCall(path)
		}
		if log != nil {
			mu.Lock()
			log(path, err == nil)
			mu.Unlock()
		}
		return body, err
	}
}

func transient(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "HTTP 5")
}

func ghCall(path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "api", "-H", apiVersion, path)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("gh api %s timed out after %s: %w", path, callTimeout, ctx.Err())
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if first, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n"); first != "" {
			return nil, errors.New(strings.TrimSpace(first))
		}
	}
	return nil, fmt.Errorf("gh api %s: %w", path, err)
}
