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

func TestLoadConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(p, []byte("threshold: 90\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p + ".missing"); err == nil || !strings.Contains(err.Error(), "read") {
		t.Fatalf("err: %v", err)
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

func TestResolveResults_LegacyKeyHonouredWithWarning(t *testing.T) {
	c, err := ParseConfig([]byte("specDir: s\nresults: [\"a/*.xml\", \"b/*.xml\"]\n"))
	if err != nil {
		t.Fatalf("the deprecated results key must still parse: %v", err)
	}
	var warn strings.Builder
	got, err := c.ResolveResults(t.TempDir(), &warn)
	if err != nil || strings.Join(got, ",") != "a/*.xml,b/*.xml" {
		t.Fatalf("got %v, %v", got, err)
	}
	if w := warn.String(); strings.Count(w, "\n") != 1 || !strings.Contains(w, "deprecated") || !strings.Contains(w, "gh optivem migrate spec") {
		t.Errorf("want one deprecation warning naming migrate spec, got %q", w)
	}
}

func TestResolveResults_AbsentKeyDerivedWithoutWarning(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ProjectConfigFile), []byte("system-test:\n  path: st\n  lang: typescript\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warn strings.Builder
	got, err := Config{}.ResolveResults(dir, &warn)
	if err != nil || len(got) != 1 || got[0] != "st/junit-results/*.xml" {
		t.Fatalf("got %v, %v", got, err)
	}
	if warn.Len() != 0 {
		t.Errorf("no warning expected, got %q", warn.String())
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
	got, err := Config{}.ResolveResultsFrom(filepath.Dir(file), file, nil)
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
