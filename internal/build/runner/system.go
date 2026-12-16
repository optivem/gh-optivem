package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// defaultUpTimeout caps a single `docker compose up -d` attempt. Picked to be
// 3x the observed legitimate worst-case (~90s for a multi-service stack with
// fresh image pulls), so a stuck Docker Hub pull surfaces as a retryable
// failure instead of consuming the entire test budget.
const defaultUpTimeout = 5 * time.Minute

// SystemOptions tunes behavior of Up/Down. Zero-values are safe defaults.
type SystemOptions struct {
	// LogLines controls how many trailing lines of compose logs are dumped on
	// a health-probe failure during Up. Zero defaults to 50.
	LogLines int
	// Restart, when true, force-recreates every non-persistent service
	// (`--force-recreate --no-deps`) even when its image did not change, so
	// bind-mounted WireMock stub mappings are reloaded and Flyway re-runs, while
	// leaving the persistent services (postgres + its data volume) running. It is
	// also the prerequisite for ExternalOnly. When false, Up still rebuilds
	// (`up -d --build`) but Compose recreates only services whose image changed;
	// IsAnyURLUp merely decides whether a `down` runs first (not healthy) or not
	// (healthy).
	Restart bool
	// Health overrides default polling parameters.
	Health HealthOptions
	// UpTimeout caps a single `docker compose up -d` attempt. Zero uses
	// defaultUpTimeout. The Up retry loop treats a timeout as transient and
	// retries, so the effective ceiling is roughly UpTimeout * maxAttempts.
	UpTimeout time.Duration
	// ExternalOnly, valid only with Restart, narrows the recreate to the
	// external-system stand-in services (simulators / stubs): `up -d --build
	// --force-recreate --no-deps <stand-ins>`, then the usual health wait. The
	// system under test and postgres are left running untouched. Stand-ins are
	// selected deterministically by SelectStandInServices against StandInPaths.
	ExternalOnly bool
	// StandInPaths are the external-systems: registry stub.path /
	// simulator.path values (projectconfig.ExternalRegistryPaths). Required
	// (non-empty) when ExternalOnly is set.
	StandInPaths []string
	// StandInBaseDir is the absolute directory relative StandInPaths resolve
	// against (the directory holding gh-optivem.yaml).
	StandInBaseDir string
	// ExcludeServices names compose services left out of the start (and out of
	// the health wait): `system start --ui-dev` excludes the frontend, which the
	// hot-reloading dev server replaces on the host. Ignored with ExternalOnly.
	ExcludeServices []string
}

// Validate rejects inconsistent option combinations before any docker call.
func (o SystemOptions) Validate() error {
	if !o.ExternalOnly {
		return nil
	}
	if !o.Restart {
		return errors.New("--external-only requires --restart (it recreates the external-system stand-in services of an already-running stack)")
	}
	if len(o.StandInPaths) == 0 {
		return errors.New("--external-only: no external-system stand-in paths configured; declare stub.path / simulator.path under external-systems: in gh-optivem.yaml")
	}
	return nil
}

// BuildOptions tunes behavior of Build. Zero-values are safe defaults.
type BuildOptions struct {
	// Rebuild, when true, forces a full rebuild from scratch (every layer
	// rebuilt, no cache reuse). Maps to `docker compose build --no-cache`
	// under the hood. Analog of dotnet's `build --no-incremental` and
	// gradle's `--rerun-tasks` — outcome-oriented ("rebuild") rather than
	// mechanism-oriented ("skip cache").
	Rebuild bool
}

func (o SystemOptions) logLines() int {
	if o.LogLines <= 0 {
		return 50
	}
	return o.LogLines
}

func (o SystemOptions) upTimeout() time.Duration {
	if o.UpTimeout <= 0 {
		return defaultUpTimeout
	}
	return o.UpTimeout
}

// transientNetRE matches docker-compose pull/build errors that are usually
// resolved by retrying — DNS hiccups, Docker Hub blips, ECONNRESET, plus
// registry-side flakes (manifest 403/429, buildx metadata-resolve failures).
// Mirrors the bash/PS1 retry pattern.
var transientNetRE = regexp.MustCompile(
	`ECONNRESET|ETIMEDOUT|ECONNREFUSED|EAI_AGAIN|ENOTFOUND|i/o timeout|TLS handshake|` +
		`Bad Gateway|Service Unavailable|Gateway Timeout|` +
		// Registry-side flakes: docker buildx / compose pull failures that surface
		// as transient HTTP errors against image registries (Docker Hub, MCR, GHCR).
		// MCR returns intermittent 403 on public manifests during cache hiccups,
		// not as a real auth signal.
		`unexpected status from HEAD request|failed to resolve source metadata|` +
		`manifest unknown|429 Too Many Requests|403 Forbidden|toomanyrequests`)

// tailWriter is an io.Writer that retains only the last cap bytes written to
// it. Used to capture a bounded tail of streamed subprocess output for
// error-pattern matching, without buffering the full stream.
type tailWriter struct {
	mu  sync.Mutex
	cap int
	buf []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.cap {
		t.buf = t.buf[len(t.buf)-t.cap:]
	}
	return len(p), nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// Build runs `docker compose -f <composeFile> build` for every entry in sys.
// cwd is the working directory the compose-file paths are resolved against
// (typically the system-test directory holding systems.json). When
// opts.Rebuild is true, `--no-cache` is appended so every layer is rebuilt.
func Build(sys *SystemConfig, cwd string, opts BuildOptions) error {
	for _, s := range sys.Systems {
		fmt.Fprintf(os.Stdout, "\n=== Build %s (%s) ===\n", s.Label, s.ComposeFile)
		args := []string{"-f", s.ComposeFile, "build"}
		if opts.Rebuild {
			args = append(args, "--no-cache")
		}
		if err := composeRun(cwd, args...); err != nil {
			return newComposeError("build", s, nil, err)
		}
	}
	return nil
}

// Up brings up every system in sys. For each entry, behavior depends on opts:
//
//   - opts.Restart=true     → incremental recreate: rebuild and force-recreate
//     every non-persistent service (`up -d --build --force-recreate --no-deps`)
//     while leaving postgres (and its data volume) running, then health-wait. On
//     a cold stack (postgres not up yet) it falls back to a full `up -d --build`
//     so postgres + deps start first. No `down`, so the loop stays fast.
//   - opts.Restart=true + opts.ExternalOnly=true → rebuild and force-recreate
//     only the external-system stand-in services (`up -d --build
//     --force-recreate --no-deps <stand-ins>`), then health-wait. Never skipped.
//   - opts.Restart=false    → never skipped, always `up -d --build` +
//     health-wait, so a stack is never run from an image older than its source
//     (Docker's layer cache keeps an unchanged rebuild to seconds). IsAnyURLUp
//     only picks the pre-up step: a healthy stack gets no `down` (Compose
//     recreates just the services whose image changed); a stack that is not
//     healthy is torn down first to clear stray containers.
//
// The `up` invocation is wrapped in a small retry loop for transient network
// errors.
func Up(sys *SystemConfig, cwd string, opts SystemOptions) error {
	if err := opts.Validate(); err != nil {
		return err
	}
	for _, s := range sys.Systems {
		if Interrupted() != nil {
			return errInterrupted()
		}
		fmt.Fprintf(os.Stdout, "\n=== System: %s ===\n", s.Label)
		healthy := !opts.Restart && IsAnyURLUp(s, opts.Health)
		if healthy {
			fmt.Fprintln(os.Stdout, "System is already running, rebuilding changed services in place")
		}
		if err := checkHostPorts(s, cwd); err != nil {
			return err
		}
		if err := upOne(s, cwd, opts, healthy); err != nil {
			return err
		}
	}
	return nil
}

// persistentServices are the compose services that a --restart must never
// recreate: they own durable state (postgres + its data volume), and recreating
// them would re-pay the healthcheck wait and risk the data. Hard-coded for v1 —
// matches every current shop stack. Upgrade path if a stack ever adds a
// differently-named stateful service: promote to an optional persistentServices
// field on SystemEntry, defaulting to {"postgres"}.
var persistentServices = map[string]bool{"postgres": true}

// Seams over the docker / HTTP side effects of upOne, so its failure paths are
// unit-testable without a daemon.
var (
	composeRun    = runCompose
	composeRunCtx = runComposeCtx
	waitForSystem = WaitForSystem
	upRetryDelay  = 10 * time.Second
)

func upOne(s SystemEntry, cwd string, opts SystemOptions, healthy bool) error {
	upArgs, err := upComposeArgs(s, cwd, opts, healthy)
	if err != nil {
		return newComposeError("up", s, nil, err)
	}

	const maxAttempts = 3
	retryDelay := upRetryDelay
	timeout := opts.upTimeout()
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err := composeRunCtx(cwd, timeout, upArgs...)
		if err == nil {
			lastErr = nil
			break
		}
		lastErr = err
		if Interrupted() != nil {
			break
		}
		retriable := errors.Is(err, context.DeadlineExceeded) || transientNetRE.MatchString(err.Error())
		if attempt < maxAttempts && retriable {
			reason := "transient network error"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = fmt.Sprintf("compose up exceeded %s", timeout)
			}
			fmt.Fprintf(os.Stderr, "warn: %s on attempt %d/%d, retrying in %s...\n",
				reason, attempt, maxAttempts, retryDelay)
			time.Sleep(retryDelay)
			continue
		}
		break
	}
	if lastErr != nil {
		return newComposeError("up", s, servicesFromUpArgs(upArgs), lastErr)
	}

	if err := waitForSystem(s, opts.Health); err != nil {
		return healthError(s, cwd, opts, err)
	}

	printEndpointsForEntry(os.Stdout, s)
	return nil
}

// healthError builds the health-wait failure: it dumps the compose logs (of
// the unhealthy service when known, else the whole stack) and folds their tail
// into the returned error. A failing `logs` call is reported in the error too,
// never dropped.
func healthError(s SystemEntry, cwd string, opts SystemOptions, err error) error {
	var services []string
	var unhealthy *UnhealthyError
	if errors.As(err, &unhealthy) && unhealthy.Component.Name != "" {
		services = []string{unhealthy.Component.Name}
	}
	logArgs := []string{"-f", s.ComposeFile, "logs", "--tail", fmt.Sprintf("%d", opts.logLines())}
	ce := newComposeError("health check", s, services, err)
	if logErr := composeRun(cwd, logArgs...); logErr != nil {
		ce.Detail = fmt.Sprintf("(could not read compose logs: %v)", logErr)
	}
	return ce
}

// ComposeError is a failed `docker compose` step of a system lifecycle command
// (build, up, health check). It names the compose file, the service when known
// and compose's own error text, so the failure is diagnosable from the error
// alone.
type ComposeError struct {
	Step        string
	System      string
	ComposeFile string
	// Services names the failed service(s) when known: the container compose
	// reported as failing, else the services the step targeted.
	Services []string
	// Detail is an extra note appended to Error() (e.g. a failed log dump).
	Detail string
	Err    error
}

// newComposeError wraps err for step on system s. fallbackServices are used
// when compose's own output does not name the failing container.
func newComposeError(step string, s SystemEntry, fallbackServices []string, err error) *ComposeError {
	ce := &ComposeError{Step: step, System: s.Label, ComposeFile: s.ComposeFile, Services: fallbackServices, Err: err}
	var ee *composeExecError
	if errors.As(err, &ee) {
		if c := failedContainerRE.FindStringSubmatch(ee.Tail); c != nil {
			ce.Services = []string{"container " + c[1]}
		}
	}
	return ce
}

// Error is the Summary line followed by the full underlying error (which, for
// a failed compose invocation, carries compose's stderr tail).
func (e *ComposeError) Error() string {
	msg := e.Summary() + "\n" + e.Err.Error()
	if d := strings.TrimSpace(e.Detail); d != "" {
		msg += "\n" + d
	}
	return msg
}

func (e *ComposeError) Unwrap() error { return e.Err }

// Summary is the one-line form: step, system, compose file, service (when
// known) and compose's own error line (else the underlying error).
func (e *ComposeError) Summary() string {
	where := "compose file " + e.ComposeFile
	if len(e.Services) > 0 {
		where += ", service " + strings.Join(e.Services, ", ")
	}
	cause := firstLine(e.Err.Error())
	var ee *composeExecError
	if errors.As(e.Err, &ee) {
		if l := composeErrorLine(ee.Tail); l != "" {
			cause = l
		}
		if errors.Is(ee.Err, context.DeadlineExceeded) {
			cause = "timed out (context deadline exceeded); last output: " + cause
		}
	}
	return fmt.Sprintf("system %s: docker compose %s failed (%s): %s", e.System, e.Step, where, cause)
}

// failedContainerRE pulls the container name out of compose / daemon failure
// lines, e.g. "driver failed programming external connectivity on endpoint
// shop-backend-1 (...)" or " Container shop-backend-1  Error".
var failedContainerRE = regexp.MustCompile(`(?:on endpoint|Container) ([A-Za-z0-9][A-Za-z0-9_.-]*)(?: \(|\s+Error)`)

// composeErrorLine returns compose's own error line from its output tail: the
// last line mentioning an error or failure, else the last non-empty line.
func composeErrorLine(tail string) string {
	lines := strings.Split(strings.TrimSpace(tail), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		low := strings.ToLower(l)
		if strings.Contains(low, "error") || strings.Contains(low, "failed") {
			return l
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// servicesFromUpArgs returns the explicit service names of an `up` argument
// list (the positional args after the flags), or nil for a whole-stack up.
func servicesFromUpArgs(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-f":
			i++
		case a == "up" || strings.HasPrefix(a, "-"):
		default:
			out = append(out, a)
		}
	}
	return out
}

// upComposeArgs decides how upOne brings one stack up and performs any required
// pre-up cleanup, returning the `docker compose` argument list for the retry
// loop.
//
//   - Non-restart (opts.Restart == false): plainStartArgs. When the stack is
//     not healthy, tear it down first (clearing stray containers); when it is
//     healthy, no `down`. Either way `up -d --build`.
//   - Restart: query the stack's services and which are running, then delegate
//     to buildUpArgs for the incremental-vs-cold-start decision. No `down`.
//     healthy is ignored.
//   - Restart + ExternalOnly: select the stand-in services from the resolved
//     compose config and recreate only those (externalOnlyUpArgs). No `down`.
func upComposeArgs(s SystemEntry, cwd string, opts SystemOptions, healthy bool) ([]string, error) {
	if !opts.Restart {
		args, down := plainStartArgs(s.ComposeFile, healthy)
		if down {
			if err := downOne(s, cwd); err != nil {
				// Down errors are not fatal — the system may already be down.
				fmt.Fprintf(os.Stderr, "warn: down %s: %v\n", s.Label, err)
			}
		}
		if len(opts.ExcludeServices) > 0 {
			services, err := composeServices(s.ComposeFile, cwd)
			if err != nil {
				return nil, err
			}
			kept, err := withoutServices(services, opts.ExcludeServices)
			if err != nil {
				return nil, err
			}
			args = append(args, kept...)
		}
		return args, nil
	}
	if opts.ExternalOnly {
		return externalOnlyUpArgs(s, cwd, opts)
	}
	services, err := composeServices(s.ComposeFile, cwd)
	if err != nil {
		return nil, err
	}
	if len(opts.ExcludeServices) > 0 {
		if services, err = withoutServices(services, opts.ExcludeServices); err != nil {
			return nil, err
		}
	}
	running, err := composeRunningServices(s.ComposeFile, cwd)
	if err != nil {
		return nil, err
	}
	return buildUpArgs(s.ComposeFile, services, running), nil
}

// withoutServices returns services minus exclude, in order. It is an error when
// an excluded name is not a service of the stack.
func withoutServices(services, exclude []string) ([]string, error) {
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[e] = true
	}
	var kept []string
	found := map[string]bool{}
	for _, svc := range services {
		if skip[svc] {
			found[svc] = true
			continue
		}
		kept = append(kept, svc)
	}
	for _, e := range exclude {
		if !found[e] {
			return nil, fmt.Errorf("compose service %q is not defined in the stack (services: %s)", e, strings.Join(services, ", "))
		}
	}
	return kept, nil
}

// externalOnlyUpArgs selects the stack's stand-in services from its resolved
// compose config and returns the stand-in-only recreate args.
func externalOnlyUpArgs(s SystemEntry, cwd string, opts SystemOptions) ([]string, error) {
	cfgJSON, err := composeConfigJSON(s.ComposeFile, cwd)
	if err != nil {
		return nil, err
	}
	// A linked checkout's generated compose file lives in the state dir: its
	// paths are resolved already, but the original's directory is still the
	// one relative stand-in paths are matched against.
	composeFile := s.ComposeFile
	if s.SourceComposeFile != "" {
		composeFile = s.SourceComposeFile
	}
	composeDir := filepath.Join(cwd, filepath.Dir(composeFile))
	if filepath.IsAbs(composeFile) {
		composeDir = filepath.Dir(composeFile)
	}
	if abs, err := filepath.Abs(composeDir); err == nil {
		composeDir = abs
	}
	standIns, err := SelectStandInServices(cfgJSON, composeDir, opts.StandInBaseDir, opts.StandInPaths)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stdout, "Restarting external-system stand-ins only: %s\n", strings.Join(standIns, ", "))
	return buildExternalOnlyUpArgs(s.ComposeFile, standIns), nil
}

// plainStartArgs is the pure arg-selection core of plain `system start` (no
// --restart): it returns the `docker compose up` arguments and whether a `down`
// must run first. The stack always gets `up -d --build`; only a stack that is
// not healthy is torn down first.
//
// --build is deliberately unconditional — do not gate it on local vs pipeline.
// It only affects services that declare a `build:` section. The shop's pipeline
// compose files (docker-compose.pipeline.{real,stub}.yml) pull the system under
// test via `image:` only, with no `build:`, so pulled RC images are never
// rebuilt; the only buildable pipeline service is the external-system
// simulators, which a clean CI runner builds anyway.
func plainStartArgs(composeFile string, healthy bool) (args []string, down bool) {
	return []string{"-f", composeFile, "up", "-d", "--build"}, !healthy
}

// buildUpArgs is the pure arg-selection core of the --restart path: given the
// stack's full service list and the set of currently-running services, it
// returns the `docker compose up` arguments. Split out from upComposeArgs so the
// incremental / cold-start / degenerate decisions are unit-testable without
// docker. Service order from `services` is preserved.
func buildUpArgs(composeFile string, services []string, running map[string]bool) []string {
	const buildFlag = "--build"
	base := []string{"-f", composeFile, "up", "-d"}
	var recreate, persistentInStack []string
	for _, svc := range services {
		if persistentServices[svc] {
			persistentInStack = append(persistentInStack, svc)
		} else {
			recreate = append(recreate, svc)
		}
	}
	// No persistent service to protect, or nothing else to recreate → just bring
	// the whole stack up with a fresh build.
	if len(persistentInStack) == 0 || len(recreate) == 0 {
		return append(base, buildFlag)
	}
	// Cold start: a persistent service isn't running yet, so bring the whole
	// stack up so postgres + its dependents start in dependency order. The next
	// --restart then takes the incremental path below.
	for _, p := range persistentInStack {
		if !running[p] {
			return append(base, buildFlag)
		}
	}
	// Incremental: rebuild and force-recreate only the non-persistent services.
	// --no-deps keeps postgres (already running) out of the recreate, so its
	// healthcheck is not re-waited and its data volume is preserved. --build
	// picks up new app/simulator code; --force-recreate re-runs Flyway (new
	// migrations) and reloads WireMock's mounted mappings (changed stubs).
	args := append(base, buildFlag, "--force-recreate", "--no-deps")
	return append(args, recreate...)
}

// composeServices returns every service defined in the compose file, via
// `docker compose config --services`.
func composeServices(composeFile, cwd string) ([]string, error) {
	out, err := dockerCaptureChecked(cwd, "compose", "-f", composeFile, "config", "--services")
	if err != nil {
		return nil, fmt.Errorf("enumerate services for %s: %w", composeFile, err)
	}
	return strings.Fields(out), nil
}

// composeRunningServices returns the set of services with at least one running
// container, via `docker compose ps --services --status running`. An empty set
// (project never created, or all stopped) is a normal result, not an error.
func composeRunningServices(composeFile, cwd string) (map[string]bool, error) {
	out, err := dockerCaptureChecked(cwd, "compose", "-f", composeFile, "ps", "--services", "--status", "running")
	if err != nil {
		return nil, fmt.Errorf("list running services for %s: %w", composeFile, err)
	}
	set := make(map[string]bool)
	for _, name := range strings.Fields(out) {
		set[name] = true
	}
	return set, nil
}

// PrintEndpoints writes the component and external-system endpoint URLs for
// every system in sys to w, one per line, two-space indented. Empty URLs are
// skipped (mirrors WaitForSystem's component-with-no-URL skip).
func PrintEndpoints(w io.Writer, sys *SystemConfig) {
	for _, s := range sys.Systems {
		printEndpointsForEntry(w, s)
	}
}

// printEndpointsForEntry writes one system's endpoint URLs to w. Empty URLs
// are skipped. Shared by upOne (single entry) and PrintEndpoints (all entries)
// so the format stays in lockstep.
func printEndpointsForEntry(w io.Writer, s SystemEntry) {
	for _, c := range s.Components {
		if c.URL == "" {
			continue
		}
		fmt.Fprintf(w, "  %s: %s\n", c.Name, c.URL)
	}
	for _, e := range s.ExternalSystems {
		if e.URL == "" {
			continue
		}
		fmt.Fprintf(w, "  %s: %s\n", e.Name, e.URL)
	}
}

// Down brings down every system in sys (compose down + container cleanup).
// Errors per-system are reported but do not short-circuit the loop, so a
// partial cleanup still proceeds. Down is cleanup: it also runs after an
// interrupt (it does not return errInterrupted), with its own bounded context.
func Down(sys *SystemConfig, cwd string) error {
	var firstErr error
	for _, s := range sys.Systems {
		fmt.Fprintf(os.Stdout, "\n=== Stop %s ===\n", s.Label)
		if err := downOne(s, cwd); err != nil {
			fmt.Fprintf(os.Stderr, "warn: down %s: %v\n", s.Label, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// Clean tears down every system and removes its named volumes plus locally-
// built images (`docker compose down -v --rmi local`). External images pulled
// from registries are left alone — same scope as `./gradlew clean`, which
// deletes build outputs but not the dependency cache.
//
// Like Down, errors are logged per-system but do not short-circuit the loop.
func Clean(sys *SystemConfig, cwd string) error {
	var firstErr error
	for _, s := range sys.Systems {
		fmt.Fprintf(os.Stdout, "\n=== Clean %s ===\n", s.Label)
		ctx, cancel := cleanupContext()
		err := cleanupCompose(ctx, cwd, "-f", s.ComposeFile, "down", "-v", "--rmi", "local")
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: clean %s: %v\n", s.Label, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// cleanupTimeout bounds each stop/clean command, so a hung docker after Ctrl+C
// cannot block the CLI forever (a second signal also exits at once).
var cleanupTimeout = 5 * time.Minute

// cleanupContext is the context of the stop/clean commands: not bound to the
// interrupt context, so they still run after Ctrl+C (see newChildCmd).
func cleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), cleanupTimeout)
}

// The docker calls of stop/clean, vars so tests need no docker.
var (
	cleanupCompose = runComposeCtx0
	cleanupCapture = dockerCaptureCtx
	cleanupDocker  = runDockerCtx
)

func downOne(s SystemEntry, cwd string) error {
	// `down` ignores its own exit code in PS1 (`2>$null`); we surface it here
	// because the caller (Up) decides what to do with it.
	ctx, cancel := cleanupContext()
	defer cancel()
	if err := cleanupCompose(ctx, cwd, "-f", s.ComposeFile, "down"); err != nil {
		return err
	}
	if s.ContainerName == "" {
		return nil
	}
	// Force-remove any stray containers matching the project name. Filter
	// "name=" is a substring match in docker, so this catches sibling/orphan
	// containers from previous runs. A container of another compose project is
	// left alone: a linked checkout's stack (`<name>-<suffix>`, ApplyCheckout)
	// matches the main checkout's name too.
	out, err := cleanupCapture(ctx, cwd, "ps", "-a", "--filter", "name="+s.ContainerName,
		"--format", `{{.ID}}\t{{.Label "`+composeProjectLabel+`"}}`)
	if err != nil {
		return nil // probe-only; don't fail Down on a missing daemon
	}
	ids := strayContainers(out, ComposeProjectName(s, cwd))
	if len(ids) == 0 {
		return nil
	}
	args := append([]string{"rm", "-f"}, ids...)
	_ = cleanupDocker(ctx, cwd, args...)
	return nil
}

// strayContainers returns the container ids of a `docker ps --format
// '{{.ID}}\t{{.Label "com.docker.compose.project"}}'` listing that are not
// compose containers or belong to project.
func strayContainers(out, project string) []string {
	var ids []string
	for _, line := range strings.Split(out, "\n") {
		id, label, _ := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		id, label = strings.TrimSpace(id), strings.TrimSpace(label)
		if id == "" || (label != "" && label != project) {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// runCompose executes `docker compose <args...>` from cwd. stdout+stderr are
// streamed to os.Stdout/os.Stderr so the user sees live progress; the last
// 16 KB are also mirrored into the returned error message so a failure's
// FATAL line is self-contained — the live stream may have scrolled off or
// been redirected to a log file the user does not look at.
func runCompose(cwd string, args ...string) error {
	return runComposeCtx0(currentInterruptCtx(), cwd, args...)
}

// runComposeCtx0 is runCompose with an explicit ctx (callers pass the interrupt ctx or their own).
func runComposeCtx0(ctx context.Context, cwd string, args ...string) error {
	full := append([]string{"compose"}, args...)
	cmd := newChildCmd(ctx, "docker", full...)
	cmd.Dir = cwd
	tail := &tailWriter{cap: 16 * 1024}
	cmd.Stdout = io.MultiWriter(os.Stdout, tail)
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	if err := cmd.Run(); err != nil {
		return &composeExecError{Args: args, Err: err, Tail: tail.String()}
	}
	return nil
}

// composeExecError is a failed `docker compose` invocation: its arguments, the
// process error and the last 16 KB of its combined output (compose's own
// error text). ComposeError reads Tail to name the cause.
type composeExecError struct {
	Args []string
	Err  error
	Tail string
}

func (e *composeExecError) Error() string {
	return fmt.Sprintf("docker compose %s: %v\nstderr tail:\n%s", strings.Join(e.Args, " "), e.Err, e.Tail)
}

func (e *composeExecError) Unwrap() error { return e.Err }

// runComposeCtx is runCompose with a hard deadline. If the deadline elapses,
// the process is killed and the returned error wraps context.DeadlineExceeded
// so the caller's retry loop can recognise it as transient.
//
// Compose streams build/pull errors (registry 403, ECONNRESET, etc.) to its
// stdio, not to its exit code. To make those visible to the caller's retry
// regex, the last 16KB of stdio are mirrored into the returned error message.
func runComposeCtx(cwd string, timeout time.Duration, args ...string) error {
	ctx, cancel := withInterrupt(timeout)
	defer cancel()
	full := append([]string{"compose"}, args...)
	cmd := newChildCmd(ctx, "docker", full...)
	cmd.Dir = cwd
	tail := &tailWriter{cap: 16 * 1024}
	cmd.Stdout = io.MultiWriter(os.Stdout, tail)
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return &composeExecError{Args: args, Err: context.DeadlineExceeded, Tail: tail.String()}
	}
	if err != nil {
		return &composeExecError{Args: args, Err: err, Tail: tail.String()}
	}
	return nil
}

// runDocker executes `docker <args...>` with output streamed to the user
// and the last 16 KB mirrored into the returned error.
func runDocker(cwd string, args ...string) error {
	return runDockerCtx(currentInterruptCtx(), cwd, args...)
}

// runDockerCtx is runDocker with an explicit ctx (callers pass the interrupt ctx or their own).
func runDockerCtx(ctx context.Context, cwd string, args ...string) error {
	cmd := newChildCmd(ctx, "docker", args...)
	cmd.Dir = cwd
	tail := &tailWriter{cap: 16 * 1024}
	cmd.Stdout = io.MultiWriter(os.Stdout, tail)
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker %s: %w\nstderr tail:\n%s",
			strings.Join(args, " "), err, tail.String())
	}
	return nil
}

// dockerCapture runs `docker <args...>` and returns its stdout. Used for
// machine-readable docker queries (e.g. `docker ps -aq`).
func dockerCapture(cwd string, args ...string) (string, error) {
	return dockerCaptureCtx(currentInterruptCtx(), cwd, args...)
}

// dockerCaptureCtx is dockerCapture with an explicit ctx (callers pass the interrupt ctx or their own).
func dockerCaptureCtx(ctx context.Context, cwd string, args ...string) (string, error) {
	cmd := newChildCmd(ctx, "docker", args...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	return string(out), err
}

// dockerCaptureChecked is dockerCapture for queries whose failure must surface:
// it captures stdout and, on a non-zero exit, folds the child's stderr into the
// returned error so the cause (bad compose file, daemon down) is self-contained
// rather than a bare "exit status N".
func dockerCaptureChecked(cwd string, args ...string) (string, error) {
	cmd := newChildCmd(currentInterruptCtx(), "docker", args...)
	cmd.Dir = cwd
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w\nstderr:\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out), nil
}
