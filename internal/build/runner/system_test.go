package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestRunComposeError_SurfacesStderr is the canary regression: runCompose
// must fold a failing child's stderr into its returned error so the caller's
// FATAL line is self-contained, not just "exit status N".
//
// Skipped when docker is not on PATH. One positive case is sufficient — the
// sibling helpers (runDocker, runShell, RunPassthrough) share the same code
// shape and do not each need their own end-to-end test.
func TestRunComposeError_SurfacesStderr(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH")
	}

	// Deliberately failing invocation: a compose file path that does not exist.
	// docker compose's stderr will mention the missing file; we assert that
	// mention reaches the returned error.
	err := runCompose("", "--file", "/this/path/does/not/exist.yml", "config")
	if err == nil {
		t.Fatal("expected runCompose to fail on a nonexistent compose file, got nil")
	}

	msg := err.Error()
	if !strings.Contains(msg, "docker compose") {
		t.Errorf("error missing %q prefix from runCompose wrap: %s", "docker compose", msg)
	}
	if !strings.Contains(msg, "stderr tail:") {
		t.Errorf("error missing %q section from runCompose wrap: %s", "stderr tail:", msg)
	}
	// The exact stderr varies across docker versions and platforms, but every
	// docker-compose flavour mentions the path it could not open.
	if !strings.Contains(msg, "exist") && !strings.Contains(msg, "nonexistent") && !strings.Contains(msg, "no such file") {
		t.Errorf("error did not surface child stderr referencing the missing file: %s", msg)
	}
}

// TestBuildUpArgs pins the --restart arg-selection: postgres is always excluded
// from the recreate set, a running postgres takes the incremental path, and a
// not-yet-running (cold) or postgres-less stack falls back to a full `up --build`.
func TestBuildUpArgs(t *testing.T) {
	const file = "docker-compose.yml"
	cases := []struct {
		name     string
		services []string
		running  map[string]bool
		want     string
	}{
		{
			name:     "incremental recreate when postgres already running",
			services: []string{"postgres", "db-migrate", "external-system-stubs", "system"},
			running:  map[string]bool{"postgres": true},
			want:     "-f docker-compose.yml up -d --build --force-recreate --no-deps db-migrate external-system-stubs system",
		},
		{
			name:     "cold start falls back to full up --build when postgres not running",
			services: []string{"postgres", "db-migrate", "external-system-stubs", "system"},
			running:  map[string]bool{},
			want:     "-f docker-compose.yml up -d --build",
		},
		{
			name:     "multitier frontend joins the recreate set, order preserved",
			services: []string{"postgres", "db-migrate", "system", "frontend"},
			running:  map[string]bool{"postgres": true},
			want:     "-f docker-compose.yml up -d --build --force-recreate --no-deps db-migrate system frontend",
		},
		{
			name:     "stack without a persistent service just builds and ups",
			services: []string{"system", "external-system-simulators"},
			running:  map[string]bool{},
			want:     "-f docker-compose.yml up -d --build",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := strings.Join(buildUpArgs(file, c.services, c.running), " ")
			if got != c.want {
				t.Errorf("buildUpArgs() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestTransientNetRE(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		{
			name: "MCR 403 manifest fetch",
			msg:  "unexpected status from HEAD request to https://mcr.microsoft.com/v2/dotnet/aspnet/manifests/8.0: 403 Forbidden",
			want: true,
		},
		{
			name: "buildx failed to resolve source metadata",
			msg:  "failed to solve: failed to resolve source metadata for mcr.microsoft.com/dotnet/aspnet:8.0",
			want: true,
		},
		{
			name: "Docker Hub rate limit (lowercase)",
			msg:  "toomanyrequests: You have reached your pull rate limit",
			want: true,
		},
		{
			name: "Docker Hub rate limit (HTTP phrase)",
			msg:  "received unexpected HTTP status: 429 Too Many Requests",
			want: true,
		},
		{
			name: "manifest unknown",
			msg:  "manifest unknown: manifest tag not found",
			want: true,
		},
		{
			name: "ECONNRESET",
			msg:  "read tcp: connection reset by peer ECONNRESET",
			want: true,
		},
		{
			name: "503 Service Unavailable",
			msg:  "Service Unavailable from upstream registry",
			want: true,
		},
		{
			name: "non-network exit code",
			msg:  "exit status 1",
			want: false,
		},
		{
			name: "yaml parse error",
			msg:  "yaml: line 12: did not find expected key",
			want: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := transientNetRE.MatchString(c.msg); got != c.want {
				t.Errorf("MatchString(%q) = %v, want %v", c.msg, got, c.want)
			}
		})
	}
}

// TestPlainStartArgs pins plain `system start` (no --restart): it always
// rebuilds, and only a stack that is not healthy is torn down first.
func TestPlainStartArgs(t *testing.T) {
	cases := []struct {
		name     string
		healthy  bool
		wantDown bool
	}{
		{name: "healthy stack rebuilds in place without down", healthy: true, wantDown: false},
		{name: "unhealthy stack is torn down then rebuilt", healthy: false, wantDown: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args, down := plainStartArgs("docker-compose.yml", c.healthy)
			if got, want := strings.Join(args, " "), "-f docker-compose.yml up -d --build"; got != want {
				t.Errorf("args = %q, want %q", got, want)
			}
			if down != c.wantDown {
				t.Errorf("down = %v, want %v", down, c.wantDown)
			}
		})
	}
}

// stubComposeSeams replaces upOne's docker/HTTP seams for one test.
func stubComposeSeams(t *testing.T, run func(cwd string, args ...string) error, runCtx func(cwd string, timeout time.Duration, args ...string) error, wait func(SystemEntry, HealthOptions) error) {
	t.Helper()
	origRun, origRunCtx, origWait, origDelay := composeRun, composeRunCtx, waitForSystem, upRetryDelay
	t.Cleanup(func() {
		composeRun, composeRunCtx, waitForSystem, upRetryDelay = origRun, origRunCtx, origWait, origDelay
	})
	composeRun, composeRunCtx, waitForSystem, upRetryDelay = run, runCtx, wait, 0
}

var failTestSystem = SystemEntry{Label: "shop", ComposeFile: "docker-compose.local.yml"}

const portConflictTail = ` Container shop-backend-1  Starting
Error response from daemon: failed to set up container networking: driver failed programming external connectivity on endpoint shop-backend-1 (e3ea984a): Bind for 0.0.0.0:8192 failed: port is already allocated`

// TestUpOne_ComposeUpFailure_ReturnsComposeError pins the port-conflict case:
// a failing `docker compose up` must come back as an error (never success)
// naming the compose file, the failing container and compose's own error
// line, without running the health wait.
func TestUpOne_ComposeUpFailure_ReturnsComposeError(t *testing.T) {
	waited := false
	stubComposeSeams(t,
		func(string, ...string) error { t.Fatal("unexpected compose call"); return nil },
		func(_ string, _ time.Duration, args ...string) error {
			return &composeExecError{Args: args, Err: errors.New("exit status 1"), Tail: portConflictTail}
		},
		func(SystemEntry, HealthOptions) error { waited = true; return nil },
	)

	err := upOne(failTestSystem, ".", SystemOptions{}, true)
	if err == nil {
		t.Fatal("upOne returned nil for a failed compose up")
	}
	if waited {
		t.Error("health wait ran after compose up failed")
	}
	var ce *ComposeError
	if !errors.As(err, &ce) {
		t.Fatalf("want *ComposeError, got %T: %v", err, err)
	}
	sum := ce.Summary()
	for _, want := range []string{"docker compose up failed", "docker-compose.local.yml", "container shop-backend-1", "port is already allocated"} {
		if !strings.Contains(sum, want) {
			t.Errorf("Summary() missing %q: %s", want, sum)
		}
	}
	if !strings.Contains(err.Error(), "stderr tail:") {
		t.Errorf("Error() should carry compose's stderr tail: %s", err)
	}
}

// TestUpOne_TimeoutExhaustsRetries_ReturnsError: every attempt timing out
// must surface as a timeout error after the retries, not as success.
func TestUpOne_TimeoutExhaustsRetries_ReturnsError(t *testing.T) {
	attempts := 0
	stubComposeSeams(t,
		func(string, ...string) error { return nil },
		func(_ string, _ time.Duration, args ...string) error {
			attempts++
			return &composeExecError{Args: args, Err: context.DeadlineExceeded}
		},
		func(SystemEntry, HealthOptions) error { t.Fatal("health wait ran after timeouts"); return nil },
	)

	err := upOne(failTestSystem, ".", SystemOptions{}, true)
	if err == nil {
		t.Fatal("upOne returned nil after every attempt timed out")
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("want error wrapping context.DeadlineExceeded, got %v", err)
	}
	var ce *ComposeError
	if !errors.As(err, &ce) || !strings.Contains(ce.Summary(), "timed out") {
		t.Errorf("want a ComposeError summary naming the timeout, got %v", err)
	}
}

// TestUpOne_HealthWaitFailure_NamesServiceAndLogsFailure: a health-wait
// failure names the unhealthy service, and a failed log dump is reported in
// the error rather than dropped.
func TestUpOne_HealthWaitFailure_NamesServiceAndLogsFailure(t *testing.T) {
	var logArgs []string
	stubComposeSeams(t,
		func(_ string, args ...string) error {
			logArgs = args
			return errors.New("daemon unreachable")
		},
		func(string, time.Duration, ...string) error { return nil },
		func(SystemEntry, HealthOptions) error {
			return &UnhealthyError{Component: Component{Name: "backend"}, Err: errors.New("service at http://localhost:8192 not ready after 30 attempts")}
		},
	)

	err := upOne(failTestSystem, ".", SystemOptions{LogLines: 7}, true)
	if err == nil {
		t.Fatal("upOne returned nil for a failed health wait")
	}
	if want := []string{"-f", "docker-compose.local.yml", "logs", "--tail", "7"}; strings.Join(logArgs, " ") != strings.Join(want, " ") {
		t.Errorf("logs args = %v, want %v", logArgs, want)
	}
	var ce *ComposeError
	if !errors.As(err, &ce) {
		t.Fatalf("want *ComposeError, got %T: %v", err, err)
	}
	sum := ce.Summary()
	for _, want := range []string{"health check failed", "docker-compose.local.yml", "service backend", "not ready"} {
		if !strings.Contains(sum, want) {
			t.Errorf("Summary() missing %q: %s", want, sum)
		}
	}
	if !strings.Contains(err.Error(), "could not read compose logs: daemon unreachable") {
		t.Errorf("Error() should report the failed log dump: %s", err)
	}
}

// TestBuild_ComposeFailure_ReturnsComposeError: `system build` surfaces a
// failed compose build with the compose file and compose's error line.
func TestBuild_ComposeFailure_ReturnsComposeError(t *testing.T) {
	stubComposeSeams(t,
		func(_ string, args ...string) error {
			return &composeExecError{Args: args, Err: errors.New("exit status 1"), Tail: "#5 ERROR: failed to solve: process \"/bin/sh -c mvn package\" did not complete successfully"}
		},
		nil, nil,
	)
	err := Build(&SystemConfig{Systems: []SystemEntry{failTestSystem}}, ".", BuildOptions{})
	var ce *ComposeError
	if !errors.As(err, &ce) {
		t.Fatalf("want *ComposeError, got %T: %v", err, err)
	}
	if sum := ce.Summary(); !strings.Contains(sum, "docker-compose.local.yml") || !strings.Contains(sum, "failed to solve") {
		t.Errorf("Summary() should name the compose file and compose's error: %s", sum)
	}
}

func TestServicesFromUpArgs(t *testing.T) {
	got := servicesFromUpArgs([]string{"-f", "c.yml", "up", "-d", "--build", "--force-recreate", "--no-deps", "backend", "frontend"})
	if strings.Join(got, ",") != "backend,frontend" {
		t.Errorf("got %v, want [backend frontend]", got)
	}
	if got := servicesFromUpArgs([]string{"-f", "c.yml", "up", "-d", "--build"}); len(got) != 0 {
		t.Errorf("whole-stack up: got %v, want none", got)
	}
}

func TestDownRunsAfterInterrupt(t *testing.T) {
	Interrupt(os.Interrupt)
	t.Cleanup(ResetInterrupt)
	var ran []string
	origC, origP, origD := cleanupCompose, cleanupCapture, cleanupDocker
	t.Cleanup(func() { cleanupCompose, cleanupCapture, cleanupDocker = origC, origP, origD })
	cleanupCompose = func(ctx context.Context, cwd string, args ...string) error {
		if ctx == nil || ctx.Err() != nil {
			t.Errorf("cleanup ctx must be live, got %v", ctx)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("cleanup ctx must be bounded")
		}
		ran = append(ran, strings.Join(args, " "))
		return nil
	}
	cleanupCapture = func(context.Context, string, ...string) (string, error) { return "", nil }
	cleanupDocker = func(context.Context, string, ...string) error { return nil }
	sys := &SystemConfig{Systems: []SystemEntry{{Label: "a", ComposeFile: "a.yml"}, {Label: "b", ComposeFile: "b.yml"}}}
	if err := Down(sys, "."); err != nil {
		t.Fatalf("Down after interrupt must run, got %v", err)
	}
	if len(ran) != 2 {
		t.Fatalf("both systems must be stopped, ran %v", ran)
	}
	if err := Clean(sys, "."); err != nil || len(ran) != 4 {
		t.Fatalf("Clean after interrupt: %v ran %v", err, ran)
	}
}

func TestWithoutServices(t *testing.T) {
	got, err := withoutServices([]string{"postgres", "backend", "frontend"}, []string{"frontend"})
	if err != nil || strings.Join(got, ",") != "postgres,backend" {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := withoutServices([]string{"backend"}, []string{"frontend"}); err == nil {
		t.Error("an excluded service missing from the stack must be an error")
	}
}
