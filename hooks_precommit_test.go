package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/optivem/gh-optivem/internal/hooks"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func preCommitTestConfig() *projectconfig.Config {
	cfg := &projectconfig.Config{}
	cfg.System.Architecture = projectconfig.ArchMultitier
	cfg.System.Backend = projectconfig.TierSpec{Path: "backend", Lang: projectconfig.LangJava}
	cfg.System.Frontend = projectconfig.TierSpec{Path: "frontend", Lang: projectconfig.LangTypescript}
	return cfg
}

// fakeCompile fails the named projects and records which ones ran.
func fakeCompile(ran *[]string, failing ...string) func(string, hooks.Project) error {
	return func(_ string, p hooks.Project) error {
		*ran = append(*ran, p.Name)
		for _, f := range failing {
			if p.Name == f {
				return errors.New("compile failed")
			}
		}
		return nil
	}
}

func TestPreCommitCheck_StagedProjectFails_BlocksCommit(t *testing.T) {
	var ran []string
	err := preCommitCheck(preCommitTestConfig(), ".", []string{"frontend/src/a.ts"}, fakeCompile(&ran, "frontend"))
	if err == nil {
		t.Fatalf("expected an error (commit blocked) when the staged project fails")
	}
	if !reflect.DeepEqual(ran, []string{"frontend"}) {
		t.Errorf("compiled %v, want only the staged project [frontend]", ran)
	}
}

func TestPreCommitCheck_StagedProjectPasses_LetsCommitThrough(t *testing.T) {
	var ran []string
	if err := preCommitCheck(preCommitTestConfig(), ".", []string{"backend/A.java"}, fakeCompile(&ran, "frontend")); err != nil {
		t.Fatalf("expected nil when the staged project compiles, got %v", err)
	}
	if !reflect.DeepEqual(ran, []string{"backend"}) {
		t.Errorf("compiled %v, want [backend]", ran)
	}
}

func TestPreCommitCheck_NoStagedProject_CompilesNothing(t *testing.T) {
	var ran []string
	if err := preCommitCheck(preCommitTestConfig(), ".", []string{"README.md"}, fakeCompile(&ran, "backend", "frontend")); err != nil {
		t.Fatalf("expected nil with no staged project, got %v", err)
	}
	if len(ran) != 0 {
		t.Errorf("compiled %v, want nothing", ran)
	}
}

func TestStagedPaths_ListsStagedFilesRelativeToDir(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "staged")
	initTestRepo(t, repo)
	if err := os.MkdirAll(filepath.Join(repo, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"frontend/a.ts", "unstaged.txt"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", repo, "add", "frontend/a.ts").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	got, err := stagedPaths(repo)
	if err != nil {
		t.Fatalf("stagedPaths: %v", err)
	}
	if !reflect.DeepEqual(got, []string{"frontend/a.ts"}) {
		t.Errorf("stagedPaths = %v, want [frontend/a.ts]", got)
	}
}

// TestStagedPaths_KeepsNonASCIIPathsUnquoted guards against git's quoting: with
// core.quotepath on, a plain --name-only prints "frontend/caf\303\251.ts" (in
// quotes), which matches no project and lets the file skip its compile.
func TestStagedPaths_KeepsNonASCIIPathsUnquoted(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "quoted")
	initTestRepo(t, repo)
	if out, err := exec.Command("git", "-C", repo, "config", "core.quotepath", "true").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v\n%s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(repo, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	name := "frontend/caf\u00e9 menu.ts"
	if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(name)), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "add", "--", name).CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	got, err := stagedPaths(repo)
	if err != nil {
		t.Fatalf("stagedPaths: %v", err)
	}
	if !reflect.DeepEqual(got, []string{name}) {
		t.Errorf("stagedPaths = %q, want [%q]", got, name)
	}
}

func TestPreCommitConfigs_NoDefaultConfig_FindsEveryVariantConfig(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"gh-optivem-b.yaml", "gh-optivem-a.yaml", "gh-optivem-a-legacy.yaml", "gh-optivem-progress.yaml", "other.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := preCommitConfigs(dir, "")
	if err != nil {
		t.Fatalf("preCommitConfigs: %v", err)
	}
	var base []string
	for _, p := range got {
		base = append(base, filepath.Base(p))
	}
	want := []string{"gh-optivem-a-legacy.yaml", "gh-optivem-a.yaml", "gh-optivem-b.yaml"}
	if !reflect.DeepEqual(base, want) {
		t.Errorf("configs = %v, want %v", base, want)
	}
}

func TestPreCommitConfigs_DefaultConfigComesFirst(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"gh-optivem.yaml", "gh-optivem-a.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := preCommitConfigs(dir, "")
	if err != nil || len(got) != 2 || filepath.Base(got[0]) != "gh-optivem.yaml" {
		t.Errorf("got %v, %v; want gh-optivem.yaml first of two", got, err)
	}
}

func TestPreCommitConfigs_NoConfig_Errors(t *testing.T) {
	if _, err := preCommitConfigs(t.TempDir(), ""); err == nil {
		t.Fatal("expected an error with no config")
	}
}
