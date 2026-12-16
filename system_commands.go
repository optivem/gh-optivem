// system_commands.go wires the `gh optivem system <verb>` subtree. The
// system noun spans the lifecycle verbs that operate on the scaffolded
// project's running containers (build, start, stop, clean) plus the
// source-level system tier compile.
//
// Working-dir contract: every command runs against the user's cwd and
// reads the systems config path from gh-optivem.yaml's system.config:
// field (legacy `.json` files still resolve via the loader's extension
// dispatch). An alternate gh-optivem.yaml can be selected via --config /
// -c. Missing gh-optivem.yaml or empty system.config: are hard errors.
// Helpers live in runner_helpers.go.
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/testselect"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// flagTakeOver is the --take-over flag of the stack lifecycle verbs (start,
// stop, clean).
const flagTakeOver = "take-over"

// newSystemCmd builds the `gh optivem system` parent. The parent has no Run,
// so invoking it without a subcommand prints help (Cobra default).
func newSystemCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "system",
		Short: "Operate on the system tier",
	}
	cmd.AddCommand(
		newSystemBuildCmd(),
		newSystemStartCmd(),
		newSystemStatusCmd(),
		newSystemStopCmd(),
		newSystemCleanCmd(),
		newSystemCompileCmd(),
	)
	return cmd
}

// newSystemBuildCmd implements `gh optivem system build [--rebuild]`.
// Builds every entry in systems[] via `docker compose build`. With --rebuild,
// every layer is rebuilt from scratch (internally `docker compose build
// --no-cache`). Analog of dotnet's --no-incremental and gradle's
// --rerun-tasks — outcome-oriented naming.
func newSystemBuildCmd() *cobra.Command {
	var rebuild bool
	cmd := &cobra.Command{
		Use:     "build",
		Short:   "docker compose build for every entry in systems.yaml",
		Example: `  gh optivem system build --rebuild`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system build", "there is no compose stack to build")
			resolved, err := resolveSystemPath()
			exitOnError(err)
			sys, err := loadSystemForCheckout(resolved)
			exitOnError(err)
			exitOnSystemError(runner.Build(sys, cwdForPath(resolved), runner.BuildOptions{Rebuild: rebuild}))
		},
	}
	cmd.Flags().BoolVar(&rebuild, "rebuild", false, "Force a full rebuild from scratch (no layer cache reuse)")
	return cmd
}

// newSystemStartCmd implements `gh optivem system start [--system <label>] [--suite <id>] [--restart [--external-only]] [--log-lines 50] [--up-timeout 5m]`.
// Brings up every entry in systems[] and waits for health. Pairs with
// `system stop`; `start` rather than `run` so the verb doesn't collide with
// `test run`. --external-only (with --restart) recreates only the
// external-system stand-ins (simulators / stubs), leaving the system under
// test running.
func newSystemStartCmd() *cobra.Command {
	var (
		restart      bool
		externalOnly bool
		logLines     int
		upTimeout    time.Duration
		wait         bool
		takeOver     bool
		uiDev        bool
		systems      []string
		suites       []string
	)
	cmd := &cobra.Command{
		Use:   "start",
		Short: "docker compose up --build + wait for health",
		Long: `Bring up every entry in systems[] (docker compose up -d --build) and wait for health.

Plain start always rebuilds, so a stack never runs an image older than its
source (Docker's layer cache keeps an unchanged rebuild to seconds). A stack
that already responds is not torn down: Compose recreates only the services
whose image changed. A stack that does not respond is torn down first.

--restart additionally force-recreates every non-persistent service even when
its image did not change, so bind-mounted stub mappings are reloaded and
database migrations re-run, while the database (and its data volume) keeps
running. It is the prerequisite for --external-only.

--system <label> limits the start to the systems[] entries with that label
(repeatable, or comma-separated); the other stacks are left as they are.
--suite <id> limits it to the systems the given test suites run against, read
from each suite's system: field in tests.yaml (group aliases such as
acceptance expand first). When a selected suite declares no system, the start
falls back to every system. Without either flag every system starts.

--restart --external-only narrows that recreate to the external-system
stand-ins only: the compose services whose build context or bind-mount source
lies under an external-systems: registry stub.path / simulator.path in
gh-optivem.yaml. The system under test and the database are not rebuilt or
recreated (--no-deps). It is an error if no service matches.

Before compose up, every host port the stack publishes is checked with
docker ps: a port held by a container of another compose project (e.g. a
second stack on the same docker host) fails the start right away, naming the
container and its compose project. Ports that are free or held by the stack's
own project pass.

The stack also has an owner record (the checkout root and systems config that
started it, kept until system stop / clean). Starting a stack that another
checkout or config owns and that is still running is refused; pass --take-over
to replace the owner. A record whose project has no running containers is
reclaimed silently. system-test run only warns about a different owner.

--ui-dev (multitier only) is the hot-reload UI mode for development: the
stack starts in Docker without its frontend service (the compose service named
frontend), then the frontend's dev server (npm run dev, after npm install when
node_modules is missing) runs in the foreground in system.frontend.path, so UI
edits reload in the browser. Ctrl-C stops the dev server; the Docker stack keeps
running until gh optivem system stop. See gh optivem system logs for its logs.

` + stackLockHelp,
		Example: `  gh optivem system start --ui-dev
  gh optivem system start --restart
  gh optivem system start --system stub
  gh optivem system start --restart --suite acceptance
  gh optivem system start --restart --external-only`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system start", "there is no compose stack to bring up")
			opts := runner.SystemOptions{LogLines: logLines, Restart: restart, UpTimeout: upTimeout, ExternalOnly: externalOnly}
			if externalOnly {
				paths, baseDir, err := externalStandInPaths()
				exitOnError(err)
				opts.StandInPaths = paths
				opts.StandInBaseDir = baseDir
			}
			exitOnError(opts.Validate())
			var frontendDir string
			if uiDev {
				exitOnError(validateUIDevFlags(externalOnly))
				cfg, cfgPath, err := loadProjectConfigForRunner()
				exitOnError(err)
				frontendDir, err = uiDevFrontendDir(cfg, filepath.Dir(cfgPath))
				exitOnError(err)
				opts.ExcludeServices = []string{uiDevFrontendService}
				// Fail before the slow Docker build when :5173 is taken.
				exitOnError(checkUIDevPortFree())
			}
			resolved, err := resolveSystemPath()
			exitOnError(err)
			sys, err := runner.LoadSystem(resolved)
			exitOnError(err)
			sys, err = limitSystems(sys, systems, suites)
			exitOnError(err)
			exitOnError(runner.ApplyCheckout(sys, cwdForPath(resolved)))
			// After the --system/--suite limit and ApplyCheckout (which adds a
			// linked checkout's port offset to the component URLs), so the dev
			// server is pointed at the stack that actually starts.
			var devEnv []string
			if uiDev {
				devEnv, err = uiDevEnv(sys)
				exitOnError(err)
				sys = withoutFrontendComponent(sys)
			}
			release, err := lockStack(sys, cwdForPath(resolved), wait)
			exitOnError(err)
			defer release()
			exitOnError(startOwner(sys, resolved, takeOver))
			exitOnSystemError(runner.Up(sys, cwdForPath(resolved), opts))
			// Record the owner only after a successful start, and not for
			// --external-only (it recreates stand-ins of a stack that is
			// already running and owned).
			if !externalOnly {
				exitOnError(recordOwner(sys, resolved))
			}
			printStartedURLs(os.Stdout, sys)
			if uiDev {
				exitOnError(runUIDevServer(frontendDir, devEnv))
			}
		},
	}
	cmd.Flags().BoolVar(&uiDev, "ui-dev", false, "Hot-reload UI mode (multitier): start the stack in Docker without the frontend service, then run the frontend dev server (npm run dev) in system.frontend.path in the foreground")
	cmd.Flags().BoolVar(&restart, "restart", false, "Also force-recreate every non-persistent service (reloads stub mappings, re-runs migrations) even when no image changed; keeps the database running")
	cmd.Flags().BoolVar(&externalOnly, "external-only", false, "With --restart: rebuild and recreate only the external-system stand-ins (simulators/stubs under the external-systems: registry paths); the system under test keeps running")
	cmd.Flags().IntVar(&logLines, "log-lines", 50, "Lines of compose logs to dump on health-probe failure")
	cmd.Flags().DurationVar(&upTimeout, "up-timeout", 0, "Per-attempt timeout for `docker compose up -d` (zero = 5m default)")
	cmd.Flags().BoolVar(&wait, "wait", false, waitFlagUsage)
	cmd.Flags().BoolVar(&takeOver, flagTakeOver, false, "Start the stack even though another checkout or systems config owns it and it is still running (its owner record is replaced)")
	cmd.Flags().StringSliceVar(&systems, "system", nil, "Start only the systems[] entries with this label (repeatable or comma-separated); default every system")
	cmd.Flags().StringSliceVar(&suites, "suite", nil, "Start only the systems these test suites run against (each suite's system: field in tests.yaml; group aliases expand); falls back to every system when a suite declares none")
	return cmd
}

// uiDevFrontendService is the compose service (and the systems.yaml component
// name) of the frontend that --ui-dev replaces with the host dev server.
const uiDevFrontendService = "frontend"

// validateUIDevFlags rejects flag combinations --ui-dev does not support.
func validateUIDevFlags(externalOnly bool) error {
	if externalOnly {
		return fmt.Errorf("--ui-dev cannot be combined with --external-only (it recreates only the stand-ins, there is no frontend to replace)")
	}
	return nil
}

// uiDevFrontendDir returns the absolute directory of the frontend tier for
// --ui-dev, relative to baseDir (the directory holding gh-optivem.yaml). It is
// an error unless the project is multitier with system.frontend.path set.
func uiDevFrontendDir(cfg *projectconfig.Config, baseDir string) (string, error) {
	if cfg.System.Architecture != projectconfig.ArchMultitier {
		return "", fmt.Errorf("--ui-dev needs system.architecture: multitier in gh-optivem.yaml (got %q): a monolith serves its UI from the same service, so there is no separate frontend to hot-reload", cfg.System.Architecture)
	}
	if cfg.System.Frontend.Path == "" {
		return "", fmt.Errorf("--ui-dev: system.frontend.path is not set in gh-optivem.yaml")
	}
	p := cfg.System.Frontend.Path
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	return p, nil
}

// withoutFrontendComponent returns a copy of sys whose entries drop the
// frontend component, so the health wait and the URL list skip the service
// the dev server replaces.
func withoutFrontendComponent(sys *runner.SystemConfig) *runner.SystemConfig {
	out := &runner.SystemConfig{}
	for _, e := range sys.Systems {
		var kept []runner.Component
		for _, c := range e.Components {
			if !strings.EqualFold(c.Name, uiDevFrontendService) {
				kept = append(kept, c)
			}
		}
		e.Components = kept
		out.Systems = append(out.Systems, e)
	}
	return out
}

// uiDevPort is the port the frontend dev server must own: the stack's backend
// (CORS) and Keycloak only accept the :5173 origin.
const uiDevPort = 5173

// Seams over the host side effects of --ui-dev, so they are unit-testable
// without a server or npm.
var (
	// uiDevPortInUse reports whether something answers on localhost:port.
	uiDevPortInUse = func(port int) bool {
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get(fmt.Sprintf("http://localhost:%d", port))
		if err != nil {
			return false
		}
		resp.Body.Close()
		return true
	}
	// uiDevExec runs a command in dir with extra env entries on top of the
	// current environment, wired to the terminal.
	uiDevExec = func(dir string, env []string, name string, args ...string) error {
		c := exec.Command(name, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), env...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c.Run()
	}
	uiDevNodeModulesPresent = func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, "node_modules"))
		return err == nil
	}
)

// uiDevDevArgs are the npm arguments of the dev server. --strictPort makes it
// fail when :5173 is taken instead of moving to another port, where the
// backend (CORS) and Keycloak would refuse it.
var uiDevDevArgs = []string{"run", "dev", "--", "--strictPort"}

// checkUIDevPortFree fails when something already answers on the dev port.
func checkUIDevPortFree() error {
	if uiDevPortInUse(uiDevPort) {
		return fmt.Errorf("--ui-dev: port %d is already in use (probably an earlier Vite dev server): the backend and Keycloak only accept the http://localhost:%d origin. Stop it (Ctrl+C in its terminal, or end its node process), then run gh optivem system start --ui-dev again", uiDevPort, uiDevPort)
	}
	return nil
}

// originOf returns scheme://host:port of a component URL.
func originOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("cannot read a host from URL %q", raw)
	}
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), u.Port()), nil
}

// uiDevEnv derives the dev server's environment from the components of the one
// selected system (call it after --system/--suite limiting and ApplyCheckout,
// so a linked checkout's port offset is already in the URLs). Several selected
// systems are an error: pick one with --system <label>. The components are: BACKEND_API_URL from the component whose
// containerName is backend (always required), VITE_KEYCLOAK_URL from the one
// whose containerName is keycloak (only when the system has one). The host
// ports come from the config, so a linked checkout's port offset applies.
func uiDevEnv(sys *runner.SystemConfig) ([]string, error) {
	if len(sys.Systems) == 0 {
		return nil, fmt.Errorf("--ui-dev: no system selected")
	}
	if len(sys.Systems) > 1 {
		var labels []string
		for _, e := range sys.Systems {
			labels = append(labels, e.Label)
		}
		return nil, fmt.Errorf("--ui-dev runs against one system but %d are selected (%s): pick one with --system <label>, e.g. --system %s", len(sys.Systems), strings.Join(labels, ", "), labels[0])
	}
	entry := sys.Systems[0]
	var env []string
	var haveBackend bool
	for _, c := range entry.Components {
		var key string
		switch strings.ToLower(c.ContainerName) {
		case "backend":
			key = "BACKEND_API_URL"
			haveBackend = true
		case "keycloak":
			key = "VITE_KEYCLOAK_URL"
		default:
			continue
		}
		origin, err := originOf(c.URL)
		if err != nil {
			return nil, fmt.Errorf("--ui-dev: system %q component %q: %w", entry.Label, c.Name, err)
		}
		env = append(env, key+"="+origin)
	}
	if !haveBackend {
		return nil, fmt.Errorf("--ui-dev: system %q has no component with containerName: backend and a url in systems.yaml, so the dev server cannot be pointed at the backend", entry.Label)
	}
	return env, nil
}

// runUIDevServer runs the frontend dev server in dir in the foreground:
// npm install first when node_modules is missing, then npm run dev -- --strictPort
// with env. It returns when the server exits (Ctrl-C included).
func runUIDevServer(dir string, env []string) error {
	npm, err := exec.LookPath("npm")
	if err != nil {
		return fmt.Errorf("--ui-dev needs npm on PATH to run the frontend dev server: %w", err)
	}
	return runUIDevWith(npm, dir, env)
}

// runUIDevWith is runUIDevServer once npm is located.
func runUIDevWith(npm, dir string, env []string) error {
	if !uiDevNodeModulesPresent(dir) {
		fmt.Fprintf(os.Stdout, "\nInstalling frontend dependencies in %s\n", dir)
		if err := uiDevExec(dir, nil, npm, "install"); err != nil {
			return fmt.Errorf("npm install in %s: %w", dir, err)
		}
	}
	fmt.Fprintf(os.Stdout, "\nStarting the frontend dev server in %s on http://localhost:%d (Ctrl-C stops it; the Docker stack keeps running until `gh optivem system stop`)\n", dir, uiDevPort)
	if err := uiDevExec(dir, env, npm, uiDevDevArgs...); err != nil {
		if runner.Interrupted() != nil {
			return nil
		}
		return fmt.Errorf("npm run dev in %s: %w", dir, err)
	}
	return nil
}

// limitSystems narrows sys to the --system labels plus the systems the --suite
// ids run against. With neither flag sys is returned unchanged. When a --suite
// selection includes a suite with no system: label (or an unknown id), the
// start needs every system, so sys is returned unchanged with a note.
func limitSystems(sys *runner.SystemConfig, systems, suites []string) (*runner.SystemConfig, error) {
	if len(suites) == 0 {
		return sys.Limit(systems)
	}
	resolvedTests, err := resolveTestsPath()
	if err != nil {
		return nil, err
	}
	tests, err := runner.LoadTests(resolvedTests)
	if err != nil {
		return nil, err
	}
	return limitSystemsForSuites(os.Stderr, sys, tests, systems, suites)
}

// limitSystemsForSuites is the pure core of limitSystems once tests.yaml is
// loaded.
func limitSystemsForSuites(w io.Writer, sys *runner.SystemConfig, tests *runner.TestsConfig, systems, suites []string) (*runner.SystemConfig, error) {
	ids := testselect.ExpandSuiteGroups(suites, tests.SuiteGroups, nil)
	labels, ok, err := tests.SystemsForSuites(ids)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Every system starts, which covers any --system labels too; still
		// reject a --system label that matches no system.
		if _, err := sys.Limit(systems); err != nil {
			return nil, err
		}
		fmt.Fprintf(w, "note: not every suite in --suite %s declares a system: in tests.yaml; starting every system\n", strings.Join(suites, ","))
		return sys, nil
	}
	return sys.Limit(append(append([]string(nil), systems...), labels...))
}

// externalStandInPaths returns the external-systems: registry stub.path +
// simulator.path values (deduplicated, sorted) and the absolute directory of
// gh-optivem.yaml they are relative to.
func externalStandInPaths() ([]string, string, error) {
	cfg, path, err := loadProjectConfigForRunner()
	if err != nil {
		return nil, "", err
	}
	return standInPathsFromConfig(cfg), filepath.Dir(path), nil
}

// standInPathsFromConfig merges the stub and simulator registry paths.
func standInPathsFromConfig(cfg *projectconfig.Config) []string {
	set := map[string]bool{}
	var out []string
	for _, key := range []string{projectconfig.ExternalStubPathKey, projectconfig.ExternalSimulatorPathKey} {
		paths, _ := cfg.ExternalRegistryPaths(key)
		for _, p := range paths {
			if !set[p] {
				set[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// newSystemStatusCmd implements `gh optivem system status [--timeout 2s]`.
// Probes each component + external-system URL once and prints OK/DOWN per
// entry. Does not start or stop anything; exits non-zero if any component
// is DOWN so it can be used in shell pipelines.
func newSystemStatusCmd() *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:     "status",
		Short:   "Probe every component URL once and print OK/DOWN per entry",
		Example: `  gh optivem system status`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system status", "there are no component URLs to probe")
			resolved, err := resolveSystemPath()
			exitOnError(err)
			sys, err := loadSystemForCheckout(resolved)
			exitOnError(err)
			down := runner.Status(os.Stdout, sys, runner.StatusOptions{Timeout: timeout})
			if down > 0 {
				os.Exit(1)
			}
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Per-URL probe timeout (zero = 2s default)")
	return cmd
}

// newSystemStopCmd implements `gh optivem system stop`.
// Tears down every entry in systems[] and force-removes stray containers.
func newSystemStopCmd() *cobra.Command {
	var wait, takeOver, reclaim bool
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "docker compose down + container cleanup",
		Long:  "Tear down every entry in systems[] (docker compose down) and remove stray containers.\n\nA stack that another checkout or systems config owns (see system start) and that is still running is not stopped from here unless --take-over is passed.\n\nOn Windows with Docker on WSL2 the WSL VM keeps the memory the stack grew (vmmem) after stop. --reclaim-memory frees it by running wsl --shutdown after compose down, but only when no other container is running (it would stop them, and every WSL distro); otherwise it skips and says why. Docker restarts on demand. On other OSes the flag is a no-op with a one-line note. Without the flag, stop on Windows prints a hint with the VM's current memory.\n\n" + stackLockHelp,
		Example: `  gh optivem system stop
  gh optivem system stop --reclaim-memory`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system stop", "there is no compose stack to tear down")
			resolved, err := resolveSystemPath()
			exitOnError(err)
			sys, err := loadSystemForCheckout(resolved)
			exitOnError(err)
			release, err := lockStack(sys, cwdForPath(resolved), wait)
			exitOnError(err)
			defer release()
			exitOnError(checkStopOwner(sys, resolved, takeOver))
			exitOnError(runner.Down(sys, cwdForPath(resolved)))
			exitOnError(stopOwner(sys, resolved))
			exitOnError(reclaimMemory(newReclaimEnv(os.Stdout), reclaim))
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, waitFlagUsage)
	cmd.Flags().BoolVar(&reclaim, "reclaim-memory", false, "Windows/WSL2: run wsl --shutdown after stopping to free the VM's memory, only when no other container is running (no-op on other OSes)")
	cmd.Flags().BoolVar(&takeOver, flagTakeOver, false, "Stop the stack even though another checkout or systems config owns it and it is still running")
	return cmd
}

// newSystemCleanCmd implements `gh optivem system clean`.
// Tears down every entry in systems[] and removes its named volumes plus
// locally-built images (`docker compose down -v --rmi local`). Analog of
// `dotnet clean` and `./gradlew clean` — deletes build outputs without
// touching dependency caches (registry-pulled images are kept).
func newSystemCleanCmd() *cobra.Command {
	var wait, takeOver bool
	cmd := &cobra.Command{
		Use:     "clean",
		Short:   "docker compose down -v --rmi local (delete volumes + locally-built images)",
		Long:    "Tear down every entry in systems[] and delete its volumes and locally-built images (docker compose down -v --rmi local).\n\nA stack that another checkout or systems config owns (see system start) and that is still running is not cleaned from here unless --take-over is passed.\n\n" + stackLockHelp,
		Example: `  gh optivem system clean && gh optivem system-test run`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system clean", "there are no compose volumes or images to remove")
			resolved, err := resolveSystemPath()
			exitOnError(err)
			sys, err := loadSystemForCheckout(resolved)
			exitOnError(err)
			release, err := lockStack(sys, cwdForPath(resolved), wait)
			exitOnError(err)
			defer release()
			exitOnError(checkStopOwner(sys, resolved, takeOver))
			exitOnError(runner.Clean(sys, cwdForPath(resolved)))
			exitOnError(stopOwner(sys, resolved))
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, waitFlagUsage)
	cmd.Flags().BoolVar(&takeOver, flagTakeOver, false, "Clean the stack even though another checkout or systems config owns it and it is still running")
	return cmd
}

// newSystemCompileCmd implements `gh optivem system compile`. Compiles only
// the system tier. Helpers (compileSystem, loadProjectConfigOrExit) live in
// compile_commands.go since they are also used by the bare `compile` verb.
func newSystemCompileCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "compile",
		Short:   "Compile the system tier(s)",
		Long:    `Compile the system source. Monolith projects compile the single system tier; multitier projects compile backend then frontend in sequence, halting on first failure.`,
		Example: `  gh optivem system compile`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system compile", "there is no system tier to compile (use `gh optivem compile` to compile the component)")
			sum := newCompileSummary()
			log.PhaseHeader(1, 1, "Compile system")
			err := compileSystem(loadProjectConfigOrExit(), sum)
			sum.Print()
			exitOnError(err)
		},
	}
}

// printStartedURLs lists where each started system answers, so a start from
// the working copy ends with the URLs to open, then how to stop it.
func printStartedURLs(w io.Writer, sys *runner.SystemConfig) {
	var lines []string
	for _, e := range sys.Systems {
		for _, c := range e.Components {
			if c.URL != "" {
				lines = append(lines, fmt.Sprintf("  %s %s: %s", e.Label, c.Name, c.URL))
			}
		}
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(w, "\nUp:")
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	fmt.Fprintln(w, "Stop with: gh optivem system stop")
}
