package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fatih/color"

	"github.com/optivem/gh-optivem/internal/build/stacklock"
	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/scaffolding/steps"
	"github.com/optivem/gh-optivem/internal/userstate"
)

// TestLoadProjectConfigForInit_DefaultPathFlagsMissingFileBuildsInMemory
// pins the central guarantee of the YAML-single-write fix: when init is
// invoked with the default path (no --config / GH_OPTIVEM_CONFIG), no
// pre-existing CWD copy, and YAML-affecting flags supplied, the config
// is built in memory and sourcePath is empty — no file appears in the
// CWD. Downstream, steps.WriteOptivemYAML is then the sole on-disk writer.
//
// Regression guard: before this change, configinit.Run would silently
// write `<CWD>/gh-optivem.yaml`, orphaning the file outside the scaffold
// dir on every run (and visibly on failure runs where Cleanup keeps the
// scaffold dir but never touches the CWD copy).
func TestLoadProjectConfigForInit_DefaultPathFlagsMissingFileBuildsInMemory(t *testing.T) {
	stubExistenceChecks(t)

	dir := t.TempDir()
	chdirForTest(t, dir)
	t.Setenv(projectconfig.EnvVar, "")

	f := &config.RawFlags{
		Owner:        "acme",
		Repo:         "page-turner",
		SystemName:   "Page Turner",
		Arch:         "monolith",
		RepoStrategy: "monorepo",
		Lang:         "java",
		TestLang:     "java",
		ProjectURL:   "https://github.com/acme/tracker",
		License:      projectconfig.LicenseMIT,
	}

	pc, sourcePath, err := loadProjectConfigForInit("", f)
	if err != nil {
		t.Fatalf("loadProjectConfigForInit: %v", err)
	}
	if pc == nil {
		t.Fatal("want non-nil pc")
	}
	if sourcePath != "" {
		t.Errorf("sourcePath: want empty (in-memory, default-path), got %q", sourcePath)
	}
	if _, statErr := os.Stat(filepath.Join(dir, projectconfig.Path)); !os.IsNotExist(statErr) {
		t.Errorf("gh-optivem.yaml must not be written to CWD on default-path init; stat err: %v", statErr)
	}
}

// TestLoadProjectConfigForInit_DefaultPathPreExistingFileLoaded confirms
// the pre-existing-file branch still loads from disk and reports the
// absolute path as sourcePath. Operator-authored CWD files are respected
// — the fix is "don't create the orphan", not "delete pre-existing files".
func TestLoadProjectConfigForInit_DefaultPathPreExistingFileLoaded(t *testing.T) {
	stubExistenceChecks(t)

	dir := t.TempDir()
	chdirForTest(t, dir)
	t.Setenv(projectconfig.EnvVar, "")

	path := filepath.Join(dir, projectconfig.Path)
	seed := &projectconfig.Config{
		Project: projectconfig.Project{Provider: projectconfig.ProviderGitHub, URL: "https://github.com/orgs/acme/projects/9"},
	}
	if err := projectconfig.WriteToPath(path, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}

	pc, sourcePath, err := loadProjectConfigForInit("", &config.RawFlags{})
	if err != nil {
		t.Fatalf("loadProjectConfigForInit: %v", err)
	}
	if pc == nil || pc.Project.URL != seed.Project.URL {
		t.Errorf("loaded config mismatch: %+v", pc)
	}
	abs, _ := filepath.Abs(path)
	if sourcePath != abs {
		t.Errorf("sourcePath: got %q, want %q", sourcePath, abs)
	}
}

// stubExistenceChecks swaps the package-level GitHub existence probes
// for no-ops so the test stays offline. Restored on t.Cleanup.
func stubExistenceChecks(t *testing.T) {
	t.Helper()
	prevOwner := config.CheckOwnerExistsFn
	config.CheckOwnerExistsFn = func(string) error { return nil }
	t.Cleanup(func() {
		config.CheckOwnerExistsFn = prevOwner
	})
}

// chdirForTest changes the working directory for the duration of the
// test and restores it afterward. Required for tests that exercise
// projectconfig.ResolvePath's default-path branch (which reads os.Getwd).
func chdirForTest(t *testing.T, dir string) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(prev)
	})
}

func TestWithPreview_ReordersRemoteWritesBehindPreview(t *testing.T) {
	mk := func(name, phase string) stepDef { return stepDef{name: name, phase: phase} }
	in := []stepDef{
		mk("Clone shop template", phasePrepare),
		mk("Create repositories", phaseSetupRepo),
		mk("Setup environments", phaseSetupRepo),
		mk("Clone repos", phaseApplyTemplate),
		mk("Apply template", phaseApplyTemplate),
		mk("Create SonarCloud projects", phaseApplyTemplate),
		mk("Commit and push", phasePushScaffold),
	}
	got := withPreview(&config.Config{}, in, mk("Preview changes", phasePreview), mk("Rewrite gh-optivem.yaml", phaseSetupRemote))

	var names []string
	phases := map[string]string{}
	for _, s := range got {
		names = append(names, s.name)
		phases[s.name] = s.phase
	}
	want := []string{
		"Clone shop template", "Create repositories", "Clone repos",
		"Capture existing repository content", "Apply template",
		"Preview changes", "Setup environments",
		"Create SonarCloud projects", "Rewrite gh-optivem.yaml", "Commit and push",
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("order:\n got %v\nwant %v", names, want)
	}
	for _, n := range []string{"Setup environments", "Create SonarCloud projects"} {
		if phases[n] != phaseSetupRemote {
			t.Errorf("%s phase = %q, want %q", n, phases[n], phaseSetupRemote)
		}
	}
}

// TestExecuteSteps_FailedStepReleasesVerifyStackLock: a failing step after
// Start system skips Stop/Clean system (not alwaysRun), and runInit then exits
// with os.Exit(1), which skips defers. executeSteps must already have released
// the verify stack lock.
func TestExecuteSteps_FailedStepReleasesVerifyStackLock(t *testing.T) {
	state := t.TempDir()
	t.Setenv("LOCALAPPDATA", state)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("COMPOSE_PROJECT_NAME", "initfailrelease")
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := "systems:\n  - label: real\n    composeFile: docker-compose.yml\n    containerName: web\n    components: []\n"
	if err := os.WriteFile(filepath.Join(repo, "docker", "systems.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{RepoDir: repo}
	stopRan := false
	list := []stepDef{
		{name: "Start system", fn: func() {
			if err := steps.EnsureVerifyStackLock(cfg); err != nil {
				panic(err)
			}
		}},
		{name: "Run tests", fn: func() { log.Fatalf("Run tests failed!") }},
		{name: "Stop system", fn: func() { stopRan = true }},
	}
	var note string
	errs, _ := executeSteps(list, &note)
	if errs != 1 || stopRan {
		t.Fatalf("errors=%d stopRan=%v, want 1 / false", errs, stopRan)
	}
	dir, err := userstate.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if h, ok := stacklock.Read(filepath.Join(dir, "stacks"), "initfailrelease"); ok {
		t.Fatalf("stack lock still held after a failed step: %+v", h)
	}
}

func fakeRelease(tag string, err error) releaseLookup {
	return func(context.Context) (string, error) { return tag, err }
}

func hungRelease(ctx context.Context) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestLatestLine(t *testing.T) {
	neverCalled := func(context.Context) (string, error) {
		t.Error("lookup called for a development build")
		return "", nil
	}
	tests := []struct {
		name, installed string
		lookup          releaseLookup
		want            string
	}{
		{"latest", "v1.17.0", fakeRelease("v1.17.0", nil), "latest:    yes"},
		{"outdated", "v1.16.0", fakeRelease("v1.17.0", nil), "latest:    v1.17.0 (run: gh extension upgrade optivem)"},
		{"lookup failed", "v1.16.0", fakeRelease("", errors.New("gh: API rate limit exceeded (HTTP 403)")), "latest:    could not check (gh: API rate limit exceeded (HTTP 403))"},
		{"no tag", "v1.16.0", fakeRelease("", nil), "latest:    could not check (GitHub returned no release tag)"},
		{"timeout", "v1.16.0", hungRelease, "latest:    could not check (no answer within 10ms)"},
		{"development build", "dev-44d9d27-dirty", neverCalled, "latest:    not checked (development build)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := latestLine(tt.installed, tt.lookup, 10*time.Millisecond); got != tt.want {
				t.Errorf("latestLine() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCheckForUpdate_Warnings(t *testing.T) {
	tests := []struct {
		name   string
		lookup releaseLookup
		want   string
	}{
		{"latest", fakeRelease("v1.16.0", nil), ""},
		{"outdated", fakeRelease("v1.17.0", nil), "Update available: v1.16.0 → v1.17.0"},
		{"lookup failed", fakeRelease("", errors.New("offline")), "Could not check for a newer version: offline"},
		{"timeout", hungRelease, "Could not check for a newer version: no answer within 10ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := color.Error
			color.Error = &buf
			t.Cleanup(func() { color.Error = prev })

			checkForUpdate("v1.16.0", tt.lookup, 10*time.Millisecond)

			got := buf.String()
			if tt.want == "" {
				if got != "" {
					t.Errorf("output = %q, want none", got)
				}
				return
			}
			if !strings.Contains(got, tt.want) || strings.Count(got, "\n") != 1 {
				t.Errorf("output = %q, want one line with %q", got, tt.want)
			}
		})
	}
}

// hungChildEnv makes the test binary act as a hung command: "parent" starts a
// "grandchild" that inherits its output pipes, records its PID in the file
// named by hungChildPIDEnv, and both then sleep.
const (
	hungChildEnv    = "GH_OPTIVEM_TEST_HUNG_CHILD"
	hungChildPIDEnv = "GH_OPTIVEM_TEST_HUNG_CHILD_PID_FILE"
)

func TestHungChildProcess(t *testing.T) {
	switch os.Getenv(hungChildEnv) {
	case "parent":
		cmd := exec.Command(os.Args[0], "-test.run=^TestHungChildProcess$")
		cmd.Env = append(os.Environ(), hungChildEnv+"=grandchild")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv(hungChildPIDEnv), []byte(strconv.Itoa(cmd.Process.Pid)), 0o644); err != nil {
			t.Fatal(err)
		}
	case "grandchild":
	default:
		return
	}
	time.Sleep(time.Minute)
}

// The timeout bounds the whole lookup: killing the child is not enough while a
// grandchild still holds the output pipes.
func TestLatestRelease_HungChildProcess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Setenv(hungChildEnv, "parent")
	t.Setenv(hungChildPIDEnv, pidFile)
	// The grandchild holds the test binary open; end it before go test
	// removes the binary.
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			t.Errorf("grandchild never started: %v", err)
			return
		}
		pid, err := strconv.Atoi(string(raw))
		if err != nil {
			t.Error(err)
			return
		}
		p, err := os.FindProcess(pid)
		if err != nil {
			t.Error(err)
			return
		}
		if err := p.Kill(); err != nil {
			t.Error(err)
		}
		// Waits on Windows; elsewhere it fails at once for a non-child,
		// where a running binary can be removed anyway.
		_, _ = p.Wait()
	})

	start := time.Now()
	_, err := latestRelease(func(ctx context.Context) (string, error) {
		return commandOutput(ctx, os.Args[0], "-test.run=^TestHungChildProcess$")
	}, releaseLookupTimeout)

	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("lookup took %s", elapsed)
	}
	if err == nil || err.Error() != "no answer within 2s" {
		t.Errorf("error = %v, want the timeout", err)
	}
}
