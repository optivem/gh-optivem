package runner

import (
	"fmt"
	"net/http"
	"time"

	"github.com/optivem/gh-optivem/internal/kernel/spinner"
)

// Default polling parameters for health checks. Mirrors the PS1 runner's
// behavior (30 attempts × 1s with a 2s per-request timeout).
const (
	defaultHealthAttempts = 30
	defaultHealthInterval = 1 * time.Second
	defaultHealthTimeout  = 2 * time.Second
)

// HealthOptions tunes the polling loop. Zero-values fall back to defaults.
type HealthOptions struct {
	Attempts int           // max attempts per URL
	Interval time.Duration // sleep between attempts
	Timeout  time.Duration // per-request timeout
}

func (o HealthOptions) attempts() int {
	if o.Attempts <= 0 {
		return defaultHealthAttempts
	}
	return o.Attempts
}

func (o HealthOptions) interval() time.Duration {
	if o.Interval <= 0 {
		return defaultHealthInterval
	}
	return o.Interval
}

func (o HealthOptions) timeout() time.Duration {
	if o.Timeout <= 0 {
		return defaultHealthTimeout
	}
	return o.Timeout
}

// WaitForURL polls url until it returns 200 OK or attempts is exhausted.
// Returns nil on success; an error including the URL on timeout.
func WaitForURL(url string, opts HealthOptions) error {
	if url == "" {
		return nil
	}
	client := &http.Client{Timeout: opts.timeout()}
	for i := 0; i < opts.attempts(); i++ {
		if Interrupted() != nil {
			return errInterrupted()
		}
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(opts.interval())
	}
	return fmt.Errorf("service at %s not ready after %d attempts", url, opts.attempts())
}

// UnhealthyError is WaitForSystem's failure: the component (or external
// system) whose probe never answered 200, and the last probe error.
type UnhealthyError struct {
	Component Component
	Err       error
}

func (e *UnhealthyError) Error() string { return fmt.Sprintf("%s: %v", e.Component.Name, e.Err) }

func (e *UnhealthyError) Unwrap() error { return e.Err }

// WaitForSystem polls every component+externalSystem URL in sys until each
// returns 200 OK. Components without a URL are skipped. Returns the first
// failure (with the failed URL) or nil on success.
func WaitForSystem(sys SystemEntry, opts HealthOptions) error {
	sp := spinner.Start(fmt.Sprintf("Waiting for system %q to be healthy", sys.Label))
	defer sp.Stop()
	for _, ext := range sys.ExternalSystems {
		sp.Update(fmt.Sprintf("checking %s", ext.Name))
		if err := WaitForURL(ext.probeURL(), opts); err != nil {
			return &UnhealthyError{Component: ext, Err: err}
		}
	}
	for _, comp := range sys.Components {
		if comp.probeURL() == "" {
			continue
		}
		sp.Update(fmt.Sprintf("checking %s", comp.Name))
		if err := WaitForURL(comp.probeURL(), opts); err != nil {
			return &UnhealthyError{Component: comp, Err: err}
		}
	}
	return nil
}

// IsAnyURLUp returns true if any of the URLs in sys responds with 200 OK
// inside a single short attempt. Used as a fast "is the system already
// running?" probe so we can skip a docker-compose restart when not needed.
func IsAnyURLUp(sys SystemEntry, opts HealthOptions) bool {
	client := &http.Client{Timeout: opts.timeout()}
	check := func(url string) bool {
		if url == "" {
			return false
		}
		resp, err := client.Get(url)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
	for _, ext := range sys.ExternalSystems {
		if check(ext.probeURL()) {
			return true
		}
	}
	for _, comp := range sys.Components {
		if check(comp.probeURL()) {
			return true
		}
	}
	return false
}
