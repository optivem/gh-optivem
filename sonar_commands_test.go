package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestSonarCmd_Registered(t *testing.T) {
	c, _, err := newRootCmd().Find([]string{"sonar"})
	if err != nil || c.Name() != "sonar" || c.Flags().Lookup("project") == nil || c.Flags().Lookup("property") == nil {
		t.Fatalf("sonar --project not registered: %v", err)
	}
}

func TestSolutionFiles(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"b.slnx", "a.sln", "x.csproj"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := solutionFiles(dir); !reflect.DeepEqual(got, []string{"a.sln", "b.slnx"}) {
		t.Errorf("solutionFiles = %v", got)
	}
}

// TestRunSonar_NeedsToken never reaches a scanner: the token check fails
// first, and the seeded project directory does not exist on disk.
func TestRunSonar_NeedsToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), projectconfig.Path)
	if _, err := configinit.Run(monolithMonorepoFlags(), path, false); err != nil {
		t.Fatalf("seed init: %v", err)
	}
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = path
	t.Setenv("SONAR_TOKEN", "")
	err := runSonar("system/monolith/java", nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "SONAR_TOKEN") {
		t.Errorf("want a SONAR_TOKEN error, got %v", err)
	}
	if err := runSonar("nope", nil, io.Discard); err == nil || !strings.Contains(err.Error(), "no project") {
		t.Errorf("want an unknown-project error, got %v", err)
	}
}

func TestMergeProperties(t *testing.T) {
	config := map[string]string{"sonar.exclusions": "**/a/**", "sonar.cpd.exclusions": "x"}
	got, err := mergeProperties(config, []string{"sonar.exclusions=**/Legacy/**", "sonar.issue.ignore.multicriteria=e1"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"sonar.exclusions": "**/Legacy/**", "sonar.cpd.exclusions": "x", "sonar.issue.ignore.multicriteria": "e1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mergeProperties = %v, want %v", got, want)
	}
	if config["sonar.exclusions"] != "**/a/**" {
		t.Error("the config's map was changed")
	}
	for _, bad := range []string{"novalue", "=v"} {
		if _, err := mergeProperties(nil, []string{bad}); err == nil {
			t.Errorf("--property %q accepted", bad)
		}
	}
}
