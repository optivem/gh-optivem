package componenttest

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestComponentLabel(t *testing.T) {
	if got := (Component{Name: "backend", Lang: "java"}).label(); got != "backend (java)" {
		t.Errorf("label = %q", got)
	}
	if got := (Component{Name: "monolith"}).label(); got != "monolith" {
		t.Errorf("label without lang = %q", got)
	}
}

func TestPickFilterValue(t *testing.T) {
	s := Suite{SampleTest: "the sample"}
	cases := []struct {
		name string
		opts Options
		want []string
	}{
		{"test wins over sample", Options{Test: []string{"T1"}, Sample: true}, []string{"T1"}},
		{"sample when set", Options{Sample: true}, []string{"the sample"}},
		{"nothing", Options{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pickFilterValue(s, tc.opts); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("pickFilterValue = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("sample empty when suite has no sampleTest", func(t *testing.T) {
		if got := pickFilterValue(Suite{}, Options{Sample: true}); got != nil {
			t.Errorf("expected nil, got %v", got)
		}
	})
}

func TestBuildCommand(t *testing.T) {
	gradle := Suite{
		ID:         "external-contract",
		Command:    "gradlew contractTest --tests '*StubParityContractTest' --tests '*StubConsumabilityContractTest'",
		SampleTest: "getProduct",
		TestFilter: "--tests '*.<test>'",
	}
	t.Run("no request leaves command untouched", func(t *testing.T) {
		got, err := buildCommand(gradle, Options{})
		if err != nil || got != gradle.Command {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("sample replaces existing --tests flags", func(t *testing.T) {
		got, err := buildCommand(gradle, Options{Sample: true})
		want := "gradlew contractTest --tests '*.getProduct'"
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	})
	t.Run("test on a bare command appends", func(t *testing.T) {
		s := Suite{ID: "unit", Command: "gradlew test", TestFilter: "--tests '*.<test>'"}
		got, err := buildCommand(s, Options{Test: []string{"a"}})
		if err != nil || got != "gradlew test --tests '*.a'" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("repeat join with several names", func(t *testing.T) {
		s := Suite{ID: "unit", Command: "gradlew test --tests 'x.*'", TestFilter: "--tests '*.<test>'", TestFilterJoin: "repeat"}
		got, err := buildCommand(s, Options{Test: []string{"a", "b"}})
		if err != nil || got != "gradlew test --tests '*.a' --tests '*.b'" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("filter requested without testFilter fails loud", func(t *testing.T) {
		s := Suite{ID: "unit", Command: "gradlew test", SampleTest: "x"}
		if _, err := buildCommand(s, Options{Sample: true}); err == nil || !strings.Contains(err.Error(), "no testFilter") {
			t.Fatalf("expected no-testFilter error, got %v", err)
		}
	})
	t.Run("sample without sampleTest fails loud", func(t *testing.T) {
		s := Suite{ID: "unit", Command: "gradlew test", TestFilter: "--tests '*.<test>'"}
		if _, err := buildCommand(s, Options{Sample: true}); err == nil || !strings.Contains(err.Error(), "no sampleTest") {
			t.Fatalf("expected no-sampleTest error, got %v", err)
		}
	})
}

func TestLoadCopiesTestFilterOntoSuites(t *testing.T) {
	cfg, err := Load(writeConfig(t, validConfig))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cfg.Suites {
		if s.TestFilter != cfg.TestFilter || s.TestFilterJoin != cfg.TestFilterJoin {
			t.Errorf("suite %s did not inherit testFilter", s.ID)
		}
	}
}

func TestSelectComponents(t *testing.T) {
	all := []Component{
		{Name: "backend", Path: "be"},
		{Name: "frontend", Path: "fe"},
	}

	t.Run("empty selects all", func(t *testing.T) {
		got, err := selectComponents(all, nil)
		if err != nil || !reflect.DeepEqual(got, all) {
			t.Fatalf("got %v, err %v", got, err)
		}
	})

	t.Run("filters by name", func(t *testing.T) {
		got, err := selectComponents(all, []string{"frontend"})
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if len(got) != 1 || got[0].Name != "frontend" {
			t.Errorf("got %v", got)
		}
	})

	t.Run("dedupes repeated request", func(t *testing.T) {
		got, err := selectComponents(all, []string{"backend", "backend"})
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if len(got) != 1 {
			t.Errorf("expected 1 component, got %v", got)
		}
	})

	t.Run("unknown name fails loud with available", func(t *testing.T) {
		_, err := selectComponents(all, []string{"bogus"})
		if err == nil || !strings.Contains(err.Error(), "component(s) not found: bogus") {
			t.Fatalf("expected not-found, got %v", err)
		}
		if !strings.Contains(err.Error(), "backend") || !strings.Contains(err.Error(), "frontend") {
			t.Errorf("error should list available, got %v", err)
		}
	})

	t.Run("no components at all", func(t *testing.T) {
		_, err := selectComponents(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "no components found") {
			t.Fatalf("expected no-components error, got %v", err)
		}
	})
}

// TestRunSuite_Pending verifies a pending suite is never executed: it returns a
// PENDING result with no error and runs no command (the bogus command would
// fail if it were run).
func TestRunSuite_Pending(t *testing.T) {
	s := Suite{ID: "integration", Name: "Narrow Integration", Pending: true, Command: "this-command-does-not-exist"}
	r, err := runSuite(Component{Name: "backend", Path: "."}, s, Options{})
	if err != nil {
		t.Fatalf("pending suite should not error, got: %v", err)
	}
	if r.status != "PENDING" {
		t.Errorf("status = %q, want PENDING", r.status)
	}
}

// TestRunSuite_RequiresDockerFailsFastWhenAbsent only asserts the fail-fast
// message when Docker is genuinely unavailable. When a daemon IS reachable the
// branch can't be exercised without actually running the suite command, so the
// test skips rather than executing an arbitrary command.
func TestRunSuite_RequiresDockerFailsFastWhenAbsent(t *testing.T) {
	if dockerAvailable() {
		t.Skip("docker daemon reachable; cannot exercise the absent-daemon branch in isolation")
	}
	s := Suite{ID: "component", Name: "Component", Command: "echo should-not-run", RequiresDocker: true}
	_, err := runSuite(Component{Name: "backend", Path: "."}, s, Options{})
	if err == nil || !strings.Contains(err.Error(), "requires Docker") {
		t.Fatalf("expected docker-required error, got: %v", err)
	}
}

func captureOut(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	w.Close()
	os.Stdout = old
	return <-done
}

// TestRunSuite_PrintsCounts: a suite ends with "<suite>: passed N, failed M,
// skipped K" read from its testCountPath report (or its machine-readable
// testReportPath), also when the suite fails, and with "counts unavailable
// (...)" when there is no report to read.
func TestRunSuite_PrintsCounts(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("count.xml", `<testsuite tests="5" failures="1" skipped="1"/>`)
	write("report.xml", `<testsuite tests="2"/>`)
	c := Component{Name: "backend", Path: dir}
	out := captureOut(t, func() {
		runSuite(c, Suite{ID: "a", Name: "unit", Command: "go version", TestCountPath: "count.xml"}, Options{})
		runSuite(c, Suite{ID: "b", Name: "viaReport", Command: "go version", TestReportPath: "report.xml"}, Options{})
		runSuite(c, Suite{ID: "c", Name: "failing", Command: "go no-such-subcommand", TestCountPath: "count.xml"}, Options{})
		runSuite(c, Suite{ID: "d", Name: "html", Command: "go version", TestReportPath: "index.html"}, Options{})
	})
	for _, want := range []string{
		"unit: passed 3, failed 1, skipped 1\n",
		"viaReport: passed 2, failed 0, skipped 0\n",
		"failing: passed 3, failed 1, skipped 1\n",
		"html: counts unavailable (no testCountPath in tests.yaml and testReportPath index.html is not a machine-readable report)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n%s", want, out)
		}
	}
}
