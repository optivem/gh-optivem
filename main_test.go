package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
		ProjectURL:   "https://github.com/orgs/acme/projects/1",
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
	prevProject := config.CheckProjectExistsFn
	config.CheckOwnerExistsFn = func(string) error { return nil }
	config.CheckProjectExistsFn = func(string) error { return nil }
	t.Cleanup(func() {
		config.CheckOwnerExistsFn = prevOwner
		config.CheckProjectExistsFn = prevProject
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
		mk("Ensure project board", phaseSetupRepo),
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
		"Preview changes", "Ensure project board", "Setup environments",
		"Create SonarCloud projects", "Rewrite gh-optivem.yaml", "Commit and push",
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("order:\n got %v\nwant %v", names, want)
	}
	for _, n := range []string{"Ensure project board", "Setup environments", "Create SonarCloud projects"} {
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
