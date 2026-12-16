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
