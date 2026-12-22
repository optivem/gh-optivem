package pluginsettings

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", "optivem.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (home, repo string) {
	home, repo = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home, repo
}

func TestBranchingStrategy_DefaultUserRepoOrder(t *testing.T) {
	home, repo := setup(t)
	check := func(want string) {
		t.Helper()
		s, err := Load(repo)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.BranchingStrategy(); err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
	check(TrunkBased)
	write(t, home, `{"branchingStrategy":"feature-branching","sonar":{"a":1,"b":1}}`)
	check(FeatureBranching)
	write(t, repo, `{"branchingStrategy":"scaled-trunk-based","sonar":{"b":2}}`)
	check(ScaledTrunkBased)
	s, _ := Load(repo)
	sonar := s["sonar"].(map[string]any)
	if sonar["a"] != 1.0 || sonar["b"] != 2.0 {
		t.Errorf("nested objects must merge, got %v", sonar)
	}
}

func TestLoad_BadFileOrStrategyIsAnError(t *testing.T) {
	_, repo := setup(t)
	for _, body := range []string{`{`, `[]`, `null`} {
		write(t, repo, body)
		if _, err := Load(repo); err == nil {
			t.Errorf("%q: want an error", body)
		}
	}
	write(t, repo, `{"branchingStrategy":"gitflow"}`)
	s, err := Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BranchingStrategy(); err == nil {
		t.Error("an unknown strategy must be an error")
	}
}
