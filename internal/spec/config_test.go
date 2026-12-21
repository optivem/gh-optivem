package spec

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseConfigFull(t *testing.T) {
	c, err := ParseConfig([]byte(`specDir: specs
threshold: 90
exclude: ["**/legacy/**"]
flags: [dark]
waivers:
  - id: UC-001.14
    reason: ERP sandbox unavailable
    approver: jane.doe
    until: 2026-12-31
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.SpecDir != "specs" || c.ThresholdValue() != 90 {
		t.Fatalf("%+v", c)
	}
	if len(c.Waivers) != 1 || c.Waivers[0].Until != "2026-12-31" || len(c.Exclude) != 1 || c.Flags[0] != "dark" {
		t.Fatalf("%+v", c)
	}
}

func TestParseConfigDefaultsAndList(t *testing.T) {
	c, err := ParseConfig([]byte("exclude: [a.xml, b.xml]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.SpecDir != DefaultSpecDir || c.ThresholdValue() != 100 || len(c.Exclude) != 2 {
		t.Fatalf("%+v", c)
	}
	if _, err := ParseConfig(nil); err != nil {
		t.Fatalf("empty: %v", err)
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := map[string]string{
		"unknown key":   "bogus: 1\n",
		"threshold":     "threshold: 120\n",
		"missing field": "waivers:\n  - id: UC-001.1\n    reason: r\n    until: 2026-01-01\n",
		"bad date":      "waivers:\n  - id: UC-001.1\n    reason: r\n    approver: a\n    until: soon\n",
		"duplicate":     "waivers:\n  - {id: UC-001.1, reason: r, approver: a, until: 2026-01-01}\n  - {id: UC-001.1, reason: r, approver: a, until: 2026-01-01}\n",
		"bad exclude":   "exclude: {a: b}\n",
	}
	for name, in := range cases {
		if _, err := ParseConfig([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

// LoadConfig reads the spec: section of the gh-optivem config: defaults with
// no section, the section's values when set.
func TestLoadConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), ProjectConfigFile)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("system-test:\n  lang: java\n")
	c, err := LoadConfig(p)
	if err != nil || c.Configured || c.SpecDir != "docs/use-cases" || c.ThresholdValue() != 100 {
		t.Fatalf("no spec: section: want the defaults, got %+v, %v", c, err)
	}
	write("system-test:\n  lang: java\nspec:\n")
	if c, err = LoadConfig(p); err != nil || c.SpecDir != DefaultSpecDir || c.ThresholdValue() != 100 {
		t.Fatalf("empty spec: section: want the defaults, got %+v, %v", c, err)
	}
	write("system-test:\n  lang: java\nspec:\n  # the gate\n  specDir: specs\n  threshold: 90\n  exclude: [\"**/legacy/**\"]\n")
	if c, err = LoadConfig(p); err != nil || !c.Configured || c.SpecDir != "specs" || c.ThresholdValue() != 90 || len(c.Exclude) != 1 {
		t.Fatalf("override: got %+v, %v", c, err)
	}
	write("spec:\n  threshold: 120\n")
	if _, err = LoadConfig(p); err == nil || !strings.Contains(err.Error(), "threshold") {
		t.Fatalf("invalid section: want a threshold error, got %v", err)
	}
	write("spec:\n  results: a/*.xml\n")
	if _, err = LoadConfig(p); err == nil {
		t.Fatal("the retired results key: want an error")
	}
	if _, err := LoadConfig(p + ".missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing config: want fs.ErrNotExist, got %v", err)
	}
}

func TestWaiverExpired(t *testing.T) {
	w := Waiver{Until: "2026-10-28"}
	if w.Expired(time.Date(2026, 10, 28, 23, 59, 0, 0, time.UTC)) {
		t.Error("valid through the until date inclusive")
	}
	if !w.Expired(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)) {
		t.Error("expired the day after")
	}
}

func TestParseConfigCriteriaAtGreen(t *testing.T) {
	for in, want := range map[string]string{
		"specDir: s\n":                          CriteriaDelete,
		"specDir: s\ncriteriaAtGreen: delete\n": CriteriaDelete,
		"specDir: s\ncriteriaAtGreen: keep\n":   CriteriaKeep,
	} {
		c, err := ParseConfig([]byte(in))
		if err != nil || c.CriteriaAtGreen != want {
			t.Errorf("%q: got %q, %v; want %q", in, c.CriteriaAtGreen, err, want)
		}
	}
	_, err := ParseConfig([]byte("criteriaAtGreen: remove\n"))
	if err == nil || !strings.Contains(err.Error(), "criteriaAtGreen") || !strings.Contains(err.Error(), "delete") || !strings.Contains(err.Error(), "keep") {
		t.Errorf("invalid value error = %v", err)
	}
}

func TestResultsGlobsPerLang(t *testing.T) {
	for _, tc := range []struct{ lang, dir, want string }{
		{"java", "system-test", "system-test/build/test-results/**/*.xml"},
		{"dotnet", "./system-test/dotnet/", "system-test/dotnet/SystemTests/TestResults/junit/*.xml"},
		{"typescript", ".", "junit-results/*.xml"},
		{"typescript", "", "junit-results/*.xml"},
	} {
		got, err := ResultsGlobs(tc.lang, tc.dir)
		if err != nil || len(got) != 1 || got[0] != tc.want {
			t.Errorf("ResultsGlobs(%q, %q) = %v, %v; want %q", tc.lang, tc.dir, got, err, tc.want)
		}
	}
	if _, err := ResultsGlobs("php", "x"); err == nil {
		t.Error("unknown lang: want an error")
	}
}

func TestResultsFromProject(t *testing.T) {
	dir := t.TempDir()
	if _, err := ResultsFromProject(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing gh-optivem.yaml: want fs.ErrNotExist, got %v", err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ProjectConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("system:\n  lang: java\n")
	if _, err := ResultsFromProject(dir); !errors.Is(err, ErrNoSystemTest) {
		t.Fatalf("no system-test: want ErrNoSystemTest, got %v", err)
	}
	write("schema-version: 3\nsystem-test:\n  path: system-test\n  lang: java\n  repo: acme/shop\n")
	got, err := ResultsFromProject(dir)
	if err != nil || len(got) != 1 || got[0] != "system-test/build/test-results/**/*.xml" {
		t.Fatalf("got %v, %v", got, err)
	}
}

// ResultsFromProjectFile reads the named config, not root's gh-optivem.yaml:
// a repo of several configs passes the one picked with -c / GH_OPTIVEM_CONFIG.
func TestResultsFromProjectFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gh-optivem-monolith-dotnet.yaml")
	if _, err := ResultsFromProjectFile(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing config: want fs.ErrNotExist, got %v", err)
	}
	if err := os.WriteFile(file, []byte("system-test:\n  path: system-test/dotnet\n  lang: dotnet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ResultsFromProjectFile(file)
	if err != nil || len(got) != 1 || got[0] != "system-test/dotnet/SystemTests/TestResults/junit/*.xml" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestStripResults(t *testing.T) {
	in := "# gate\nspecDir: s\nresults:\n  - a/*.xml\n  - b/*.xml\nexclude:\n  - \"**/legacy/**\"\nresults2: keep\nthreshold: 90\n"
	want := "# gate\nspecDir: s\nexclude:\n  - \"**/legacy/**\"\nresults2: keep\nthreshold: 90\n"
	if got := StripResults(in); got != want {
		t.Errorf("StripResults block list:\n%q\nwant\n%q", got, want)
	}
	if got := StripResults("results: \"x/*.xml\"\nthreshold: 90\n"); got != "threshold: 90\n" {
		t.Errorf("StripResults scalar = %q", got)
	}
}
