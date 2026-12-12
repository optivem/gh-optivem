package process_test

// The structural cycles keep behaviour (optivem/gh-optivem#344): the
// acceptance tests and the DSL interface stay unchanged.
// The walks reuse the Code & Architecture Review harness (runCodeReview) with
// the real record-behaviour-base / check-behaviour-unchanged actions over a
// temporary git repo.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

var structuralCycles = []string{
	"refactor-system-structure",
	"refactor-test-structure",
	"redesign-system-structure",
	"redesign-external-system-structure",
}

// behaviourGuardConfig is a mono-repo config whose acceptance tests, DSL
// interface and driver adapters live under system-test/.
func behaviourGuardConfig() *projectconfig.Config {
	return &projectconfig.Config{
		RepoStrategy: projectconfig.RepoStrategyMonoRepo,
		System: projectconfig.System{
			Architecture: projectconfig.ArchMonolith,
			Path:         "system/monolith",
			Repo:         "acme/shop",
		},
		SystemTest: projectconfig.TierSpec{
			Path: "system-test",
			Repo: "acme/shop",
			Lang: projectconfig.LangJava,
			Paths: map[string]string{
				"at-test":               "system-test/at",
				"dsl-port":              "system-test/dsl/port",
				"dsl-core":              "system-test/dsl/core",
				"system-driver-adapter": "system-test/driver/adapter",
			},
		},
	}
}

func writeAgentFiles(sc codeReviewScenario) error {
	for rel, content := range sc.agentWrites {
		p := filepath.Join(sc.repoPath, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// behaviourRepo is a git repo holding one acceptance test, one DSL port and
// one driver adapter, committed.
func behaviourRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"system-test/at/OrderTest.java":            "class OrderTest {}\n",
		"system-test/dsl/port/OrderDsl.java":       "interface OrderDsl {}\n",
		"system-test/driver/adapter/OrderApi.java": "class OrderApi {}\n",
		"system/monolith/App.java":                 "class App {}\n",
	}
	if err := writeAgentFiles(codeReviewScenario{repoPath: dir, agentWrites: files}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "initial"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// TestStructuralCycles_RefuseBehaviourChange: an acceptance-test or DSL-port
// change (an edit or a new untracked file) halts every structural cycle; a
// driver adapter change goes through.
func TestStructuralCycles_RefuseBehaviourChange(t *testing.T) {
	cases := []struct {
		name     string
		writes   map[string]string
		wantHalt bool
	}{
		{"acceptance test edited", map[string]string{"system-test/at/OrderTest.java": "class OrderTest { void renamed() {} }\n"}, true},
		{"acceptance test added", map[string]string{"system-test/at/NewTest.java": "class NewTest {}\n"}, true},
		{"DSL port edited", map[string]string{"system-test/dsl/port/OrderDsl.java": "interface OrderDsl { void more(); }\n"}, true},
		{"driver adapter edited", map[string]string{"system-test/driver/adapter/OrderApi.java": "class OrderApi { void tidy() {} }\n"}, false},
	}
	for _, cycle := range structuralCycles {
		for _, c := range cases {
			t.Run(cycle+"/"+c.name, func(t *testing.T) {
				run := runCodeReview(t, codeReviewScenario{process: cycle, repoPath: behaviourRepo(t), agentWrites: c.writes})
				if !c.wantHalt {
					if run.err != nil {
						t.Fatalf("RunProcess: %v", run.err)
					}
					return
				}
				if run.err == nil || !strings.Contains(run.err.Error(), "BEHAVIOUR_CHANGED_HALT") {
					t.Fatalf("err = %v, want BEHAVIOUR_CHANGED_HALT", run.err)
				}
			})
		}
	}
}

// TestRefactorTests_AcceptanceTestsAndDSLPortReadOnly: the test-refactorer
// reads the acceptance tests and the DSL interface but never writes them.
func TestRefactorTests_AcceptanceTestsAndDSLPortReadOnly(t *testing.T) {
	read, write, ok := loadSnapshot(t).Scope("refactor-tests")
	if !ok {
		t.Fatal("refactor-tests declares no scope")
	}
	for _, k := range []string{"at-test", "dsl-port"} {
		if !slices.Contains(read, k) {
			t.Errorf("read: %v lacks %s", read, k)
		}
		if slices.Contains(write, k) {
			t.Errorf("write: %v has %s; a structural change keeps it", write, k)
		}
	}
}
