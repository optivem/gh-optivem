package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestNewSystemCmd_HasStatusChild verifies that `gh optivem system status`
// is wired into the parent alongside the other lifecycle verbs. Cobra
// alphabetizes Commands() for help output regardless of AddCommand order, so
// this only asserts the set, not the order.
func TestNewSystemCmd_HasStatusChild(t *testing.T) {
	t.Parallel()
	parent := newSystemCmd()
	have := map[string]bool{}
	for _, c := range parent.Commands() {
		have[c.Use] = true
	}
	for _, want := range []string{"build", "clean", "compile", "start", "status", "stop"} {
		if !have[want] {
			t.Errorf("missing `system %s` child (have: %v)", want, have)
		}
	}
}

// TestNewSystemStatusCmd_HasExpectedFlagsAndUse: thin wiring check — the
// `status` command must declare --timeout and use "status" as its bare verb
// so the noun-first surface (`gh optivem system status`) holds.
func TestNewSystemStatusCmd_HasExpectedFlagsAndUse(t *testing.T) {
	t.Parallel()
	cmd := newSystemStatusCmd()
	if cmd.Use != "status" {
		t.Errorf("Use: got %q, want %q", cmd.Use, "status")
	}
	if cmd.Short == "" {
		t.Error("Short: must be non-empty (parent help lists this)")
	}
	if cmd.Flags().Lookup("timeout") == nil {
		t.Error("missing flag --timeout")
	}
}

// TestNewSystemStartCmd_HasExternalOnlyFlag: `system start` declares
// --external-only (default off) alongside --restart, and the help mentions it.
func TestNewSystemStartCmd_HasExternalOnlyFlag(t *testing.T) {
	t.Parallel()
	cmd := newSystemStartCmd()
	f := cmd.Flags().Lookup("external-only")
	if f == nil {
		t.Fatal("missing flag --external-only")
	}
	if f.DefValue != "false" {
		t.Errorf("--external-only default: got %q, want false", f.DefValue)
	}
	if cmd.Flags().Lookup("restart") == nil {
		t.Error("missing flag --restart")
	}
	if !strings.Contains(cmd.Example, "--restart --external-only") {
		t.Errorf("Example must show --restart --external-only: %q", cmd.Example)
	}
	if !strings.Contains(cmd.Long, "--external-only") {
		t.Error("Long must document --external-only")
	}
}

// TestStandInPathsFromConfig merges stub + simulator registry paths, deduped
// and sorted; an absent registry yields none (caller then errors).
func TestStandInPathsFromConfig(t *testing.T) {
	t.Parallel()
	cfg := &projectconfig.Config{ExternalSystems: projectconfig.ExternalSystems{
		"erp": {RealKind: projectconfig.RealKindSimulator,
			Stub:      projectconfig.ExternalSpec{Path: "external-systems/stubs"},
			Simulator: projectconfig.ExternalSpec{Path: "external-systems/simulators"}},
		"clock": {RealKind: projectconfig.RealKindTestInstance,
			Stub: projectconfig.ExternalSpec{Path: "external-systems/stubs"}},
	}}
	got := standInPathsFromConfig(cfg)
	want := []string{"external-systems/simulators", "external-systems/stubs"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := standInPathsFromConfig(&projectconfig.Config{}); len(got) != 0 {
		t.Errorf("empty registry: got %v, want none", got)
	}
}

// TestSystemErrorAnnotation_ComposeFailure: a compose failure from
// `system start` / `system build` gets a single-line ::error:: annotation
// carrying the compose file, the service and the cause; other errors get none.
func TestSystemErrorAnnotation_ComposeFailure(t *testing.T) {
	t.Parallel()
	ce := &runner.ComposeError{
		Step:        "health check",
		System:      "shop",
		ComposeFile: "docker-compose.local.yml",
		Services:    []string{"backend"},
		Err:         errors.New("backend: 50% of probes failed\nsecond line"),
	}
	got := systemErrorAnnotation(fmt.Errorf("wrapped: %w", ce))
	if !strings.HasPrefix(got, "::error::") {
		t.Fatalf("want ::error:: prefix, got %q", got)
	}
	for _, want := range []string{"docker-compose.local.yml", "service backend", "50%25 of probes failed"} {
		if !strings.Contains(got, want) {
			t.Errorf("annotation missing %q: %q", want, got)
		}
	}
	if strings.ContainsAny(got, "\r\n") {
		t.Errorf("annotation must be a single line: %q", got)
	}
	if got := systemErrorAnnotation(errors.New("config: system.config not set")); got != "" {
		t.Errorf("non-compose error: want no annotation, got %q", got)
	}
}

// TestLimitSystemsForSuites covers system start's --system / --suite limit: a
// stub-only start for the acceptance group, the default (every system) and the
// fallback when a suite declares no system.
func TestLimitSystemsForSuites(t *testing.T) {
	sys := &runner.SystemConfig{Systems: []runner.SystemEntry{{Label: "real"}, {Label: "stub"}}}
	tests := &runner.TestsConfig{Suites: []runner.Suite{
		{ID: "acceptance-parallel-api", System: "stub"},
		{ID: "acceptance-isolated-api", System: "stub"},
		{ID: "acceptance-parallel-ui", System: "stub"},
		{ID: "acceptance-isolated-ui", System: "stub"},
		{ID: "contract-real", System: "real"},
		{ID: "e2e-api"},
	}}
	labels := func(c *runner.SystemConfig) string {
		var out []string
		for _, s := range c.Systems {
			out = append(out, s.Label)
		}
		return strings.Join(out, ",")
	}
	cases := []struct {
		name     string
		systems  []string
		suites   []string
		want     string
		wantNote bool
	}{
		{name: "acceptance group starts only stub", suites: []string{"acceptance"}, want: "stub"},
		{name: "--system stub", systems: []string{"stub"}, want: "stub"},
		{name: "--system plus --suite union", systems: []string{"stub"}, suites: []string{"contract-real"}, want: "real,stub"},
		{name: "default starts every system", want: "real,stub"},
		{name: "unlabelled suite falls back to every system", suites: []string{"e2e-api"}, want: "real,stub", wantNote: true},
	}
	for _, bad := range []struct {
		name            string
		systems, suites []string
	}{
		{"unknown suite id", nil, []string{"nope"}},
		{"unknown --system with unlabelled suite", []string{"stbu"}, []string{"e2e-api"}},
	} {
		if _, err := limitSystemsForSuites(&strings.Builder{}, sys, tests, bad.systems, bad.suites); err == nil {
			t.Errorf("%s: want an error, got none", bad.name)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			var got *runner.SystemConfig
			var err error
			if len(tc.suites) == 0 {
				got, err = sys.Limit(tc.systems)
			} else {
				got, err = limitSystemsForSuites(&buf, sys, tests, tc.systems, tc.suites)
			}
			if err != nil {
				t.Fatal(err)
			}
			if l := labels(got); l != tc.want {
				t.Fatalf("systems = %s, want %s", l, tc.want)
			}
			if hasNote := strings.Contains(buf.String(), "starting every system"); hasNote != tc.wantNote {
				t.Fatalf("note = %q, wantNote %v", buf.String(), tc.wantNote)
			}
		})
	}
}

// TestSystemStartCmd_HasLimitFlags: --system and --suite are wired on start.
func TestSystemStartCmd_HasLimitFlags(t *testing.T) {
	cmd := newSystemStartCmd()
	for _, f := range []string{"system", "suite"} {
		if cmd.Flags().Lookup(f) == nil {
			t.Errorf("system start is missing --%s", f)
		}
	}
}

func TestPrintStartedURLs(t *testing.T) {
	sys := &runner.SystemConfig{Systems: []runner.SystemEntry{
		{Label: "real", Components: []runner.Component{{Name: "frontend", URL: "http://localhost:3001"}, {Name: "db"}}},
		{Label: "stub", Components: []runner.Component{{Name: "backend", URL: "http://localhost:8082/health"}}},
	}}
	var b strings.Builder
	printStartedURLs(&b, sys)
	got := b.String()
	for _, want := range []string{"Up:", "  real frontend: http://localhost:3001", "  stub backend: http://localhost:8082/health", "Stop with: gh optivem system stop"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "db") {
		t.Errorf("a component without a URL is listed:\n%s", got)
	}
	b.Reset()
	printStartedURLs(&b, &runner.SystemConfig{})
	if b.Len() != 0 {
		t.Errorf("no URLs: want no output, got %q", b.String())
	}
}

func TestUIDevFrontendDir(t *testing.T) {
	t.Parallel()
	multi := &projectconfig.Config{}
	multi.System.Architecture = projectconfig.ArchMultitier
	multi.System.Frontend.Path = "system/multitier/frontend"
	got, err := uiDevFrontendDir(multi, "/proj")
	if err != nil || filepath.ToSlash(got) != "/proj/system/multitier/frontend" {
		t.Errorf("multitier: got %q, %v", got, err)
	}
	noPath := &projectconfig.Config{}
	noPath.System.Architecture = projectconfig.ArchMultitier
	if _, err := uiDevFrontendDir(noPath, "/proj"); err == nil || !strings.Contains(err.Error(), "frontend.path") {
		t.Errorf("missing path: got %v", err)
	}
	mono := &projectconfig.Config{}
	mono.System.Architecture = projectconfig.ArchMonolith
	if _, err := uiDevFrontendDir(mono, "/proj"); err == nil || !strings.Contains(err.Error(), "multitier") {
		t.Errorf("monolith: got %v", err)
	}
}

func TestWithoutFrontendComponent(t *testing.T) {
	t.Parallel()
	sys := &runner.SystemConfig{Systems: []runner.SystemEntry{{
		Label:      "real",
		Components: []runner.Component{{Name: "frontend", URL: "http://x:3000"}, {Name: "backend", URL: "http://x:8080"}},
	}}}
	got := withoutFrontendComponent(sys)
	if len(got.Systems[0].Components) != 1 || got.Systems[0].Components[0].Name != "backend" {
		t.Errorf("got %+v", got.Systems[0].Components)
	}
	if len(sys.Systems[0].Components) != 2 {
		t.Errorf("input mutated: %+v", sys.Systems[0].Components)
	}
}

func TestValidateUIDevFlags(t *testing.T) {
	t.Parallel()
	if err := validateUIDevFlags(true); err == nil {
		t.Error("--ui-dev with --external-only must be rejected")
	}
	if err := validateUIDevFlags(false); err != nil {
		t.Errorf("unexpected: %v", err)
	}
}

func TestUIDevEnv(t *testing.T) {
	t.Parallel()
	sys := &runner.SystemConfig{Systems: []runner.SystemEntry{{
		Label: "real",
		Components: []runner.Component{
			{Name: "Frontend", URL: "http://localhost:3311", ContainerName: "frontend"},
			{Name: "Backend API", URL: "http://localhost:8311/health", ContainerName: "backend"},
			{Name: "Keycloak", URL: "http://localhost:8391/realms/shop", ContainerName: "keycloak"},
		},
	}}}
	got, err := uiDevEnv(sys)
	want := "BACKEND_API_URL=http://localhost:8311 VITE_KEYCLOAK_URL=http://localhost:8391"
	if err != nil || strings.Join(got, " ") != want {
		t.Errorf("got %v, %v; want %s", got, err, want)
	}
	// No Keycloak: only the backend URL.
	sys.Systems[0].Components = sys.Systems[0].Components[:2]
	got, err = uiDevEnv(sys)
	if err != nil || strings.Join(got, " ") != "BACKEND_API_URL=http://localhost:8311" {
		t.Errorf("no keycloak: got %v, %v", got, err)
	}
	// No backend: error.
	sys.Systems[0].Components = sys.Systems[0].Components[:1]
	if _, err := uiDevEnv(sys); err == nil {
		t.Error("missing backend component must be an error")
	}
}

func TestCheckUIDevPortFree(t *testing.T) {
	old := uiDevPortInUse
	t.Cleanup(func() { uiDevPortInUse = old })
	uiDevPortInUse = func(port int) bool { return port == 5173 }
	err := checkUIDevPortFree()
	if err == nil || !strings.Contains(err.Error(), "5173") || !strings.Contains(err.Error(), "Stop it") {
		t.Errorf("taken port: got %v", err)
	}
	uiDevPortInUse = func(int) bool { return false }
	if err := checkUIDevPortFree(); err != nil {
		t.Errorf("free port: got %v", err)
	}
}

func TestRunUIDevWith_ArgsAndEnv(t *testing.T) {
	oldExec, oldNM := uiDevExec, uiDevNodeModulesPresent
	t.Cleanup(func() { uiDevExec, uiDevNodeModulesPresent = oldExec, oldNM })
	type call struct {
		dir  string
		env  []string
		args []string
	}
	var calls []call
	uiDevExec = func(dir string, env []string, name string, args ...string) error {
		calls = append(calls, call{dir, env, args})
		return nil
	}
	uiDevNodeModulesPresent = func(string) bool { return false }
	env := []string{"BACKEND_API_URL=http://localhost:8311"}
	if err := runUIDevWith("npm", "/fe", env); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || strings.Join(calls[0].args, " ") != "install" {
		t.Fatalf("calls: %+v", calls)
	}
	if got := strings.Join(calls[1].args, " "); got != "run dev -- --strictPort" {
		t.Errorf("dev args: %q", got)
	}
	if len(calls[1].env) != 1 || calls[1].env[0] != env[0] || calls[1].dir != "/fe" {
		t.Errorf("dev call: %+v", calls[1])
	}
}

func TestUIDevEnv_SeveralSystemsNeedSystemFlag(t *testing.T) {
	t.Parallel()
	comps := func(port string) []runner.Component {
		return []runner.Component{{Name: "Backend API", URL: "http://localhost:" + port + "/health", ContainerName: "backend"}}
	}
	sys := &runner.SystemConfig{Systems: []runner.SystemEntry{
		{Label: "stub", Components: comps("8112")},
		{Label: "real", Components: comps("8111")},
	}}
	_, err := uiDevEnv(sys)
	if err == nil || !strings.Contains(err.Error(), "--system") || !strings.Contains(err.Error(), "stub, real") {
		t.Fatalf("several systems: got %v", err)
	}
	limited, err := sys.Limit([]string{"real"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := uiDevEnv(limited)
	if err != nil || strings.Join(got, " ") != "BACKEND_API_URL=http://localhost:8111" {
		t.Errorf("--system real: got %v, %v", got, err)
	}
}

// A linked checkout's offset is already in the component URLs when uiDevEnv
// runs (ApplyCheckout rewrites them), so the env carries the offset ports.
func TestUIDevEnv_UsesOffsetURLs(t *testing.T) {
	t.Parallel()
	sys := &runner.SystemConfig{Systems: []runner.SystemEntry{{
		Label:      "real",
		PortOffset: 1000,
		Components: []runner.Component{{Name: "Backend API", URL: "http://localhost:9311/health", ContainerName: "backend"}},
	}}}
	got, err := uiDevEnv(sys)
	if err != nil || strings.Join(got, " ") != "BACKEND_API_URL=http://localhost:9311" {
		t.Errorf("got %v, %v", got, err)
	}
}
