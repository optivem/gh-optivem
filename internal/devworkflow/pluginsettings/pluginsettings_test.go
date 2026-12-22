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

func TestSettings_TypedValues(t *testing.T) {
	s := Settings{
		"a":    map[string]any{"n": 3.0, "zero": 0.0, "half": 1.5, "neg": -1.0, "on": true},
		"name": "x", "empty": "", "list": []any{"p", 1.0, "q"},
	}
	for key, want := range map[string]int{"a.n": 3, "a.zero": 0, "a.half": 9, "a.neg": 9, "a.none": 9, "name": 9, "name.n": 9} {
		if got := s.Int(key, 9); got != want {
			t.Errorf("Int(%s) = %d, want %d", key, got, want)
		}
	}
	if s.String("name", "d") != "x" || s.String("empty", "d") != "d" || s.String("a", "d") != "d" {
		t.Error("String must fall back to the default when unset, empty or not text")
	}
	if !s.Bool("a.on") || s.Bool("name") {
		t.Error("Bool is true only for true")
	}
	if got := s.Strings("list"); len(got) != 2 || got[1] != "q" {
		t.Errorf("Strings = %v", got)
	}
}
