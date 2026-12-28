package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDocsBuild_WritesSite(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	out := filepath.Join(filepath.Dir(cfg), "site")
	var stdout bytes.Buffer
	if err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: out, Name: "Shop"}, &stdout); err != nil {
		t.Fatalf("runDocsBuild: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, "uc-001.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"UC-001 Place Order", `<li id="UC-001.1" class="cov-none">`, `href="../tests/PlaceOrderTest.java"`, "When place order with quantity 5"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("uc-001.html lacks %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "index.html")); err != nil {
		t.Errorf("index.html: %v", err)
	}
	if !strings.Contains(stdout.String(), "Wrote 2 page(s)") {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestDocsBuild_UnparseableTestWritesNothing(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder();`)
	out := filepath.Join(filepath.Dir(cfg), "site")
	err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: out}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "read acceptance tests") {
		t.Fatalf("err = %v, want a test parse error", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("site dir was written despite the error")
	}
}

func TestDocsBuild_ColorsByLatestResults(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	dir := filepath.Dir(cfg)
	if err := os.MkdirAll(filepath.Join(dir, "results"), 0o755); err != nil {
		t.Fatal(err)
	}
	junit := `<testsuite><testcase classname="PlaceOrderTest" name="shouldPlaceOrder()"><properties><property name="tag" value="UC-001.1"/></properties><failure message="boom"/></testcase></testsuite>`
	if err := os.WriteFile(filepath.Join(dir, "results", "TEST-PlaceOrderTest.xml"), []byte(junit), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "site")
	if err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: out}, &bytes.Buffer{}); err != nil {
		t.Fatalf("runDocsBuild: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, "uc-001.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<li id="UC-001.1" class="cov-failing">`) {
		t.Errorf("UC-001.1 is not colored failing")
	}
	index, err := os.ReadFile(filepath.Join(out, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), "latest results of 1 test(s) in results/*.xml") {
		t.Errorf("index does not name the results source")
	}
}

func TestDocsBuild_MalformedResultsFail(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	dir := filepath.Dir(cfg)
	if err := os.MkdirAll(filepath.Join(dir, "results"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "results", "bad.xml"), []byte("<testsuite"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: filepath.Join(dir, "site")}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "parse JUnit XML") {
		t.Fatalf("err = %v, want a JUnit parse error", err)
	}
}

func TestDocsBuild_NoSystemTestNeedsResultsFlag(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Out: filepath.Join(filepath.Dir(cfg), "site")}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "pass --results") {
		t.Fatalf("err = %v, want the missing results path named", err)
	}
}

// TestDocsBuild_LinksUseCasesAndRunsBothWays asserts the use case page links
// to the run that touched it, and the run view links back to the use case.
func TestDocsBuild_LinksUseCasesAndRunsBothWays(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	repo := filepath.Dir(cfg)
	const ts = "20261221-143000"
	run := filepath.Join(repo, ".gh-optivem", "runs", ts)
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "001-refiner.outputs.jsonl"), []byte(`{"key":"use-case","value":"UC-001"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "summary.md"), []byte("**Result:** ✅ succeeded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, repo)
	stubRunViewSeams(t, func() { t.Fatal("--once must not wait") })
	if err := runView(&bytes.Buffer{}, repo, []string{ts}, false, true, "site", 5*time.Second, time.Hour); err != nil {
		t.Fatalf("runView: %v", err)
	}
	out := filepath.Join(repo, "site")
	if err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: out, Name: "Shop"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("runDocsBuild: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, "uc-001.html"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `href="../.gh-optivem/runs/` + ts + `/run-view.html">` + ts + `</a>`; !strings.Contains(string(page), want) {
		t.Errorf("uc-001.html lacks the run link %q", want)
	}
	view, err := os.ReadFile(filepath.Join(run, "run-view.html"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `href="../../../site/uc-001.html">UC-001</a>`; !strings.Contains(string(view), want) {
		t.Errorf("run-view.html lacks the use case link %q", want)
	}
	if !strings.Contains(string(view), "No docs site at") {
		t.Errorf("run-view.html does not say the site was not built yet")
	}
}

// TestDocsBuild_EscapesLinks asserts a test file whose path holds characters
// that mean something in a URL still gets a link that opens it.
func TestDocsBuild_EscapesLinks(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	repo := filepath.Dir(cfg)
	odd := filepath.Join(tests, "a #1 100%")
	if err := os.MkdirAll(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(tests, "PlaceOrderTest.java"), filepath.Join(odd, "PlaceOrderTest.java")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(repo, "site")
	if err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: out}, &bytes.Buffer{}); err != nil {
		t.Fatalf("runDocsBuild: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, "uc-001.html"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `href="../tests/a%20%231%20100%25/PlaceOrderTest.java"`; !strings.Contains(string(page), want) {
		t.Errorf("uc-001.html lacks the test link %s", want)
	}
}

func TestRelativeHref(t *testing.T) {
	dir := t.TempDir()
	got, err := relativeHref(filepath.Join(dir, "site"), filepath.Join(dir, "a #1?", "b%20.java"))
	if want := "../a%20%231%3F/b%2520.java"; err != nil || got != want {
		t.Errorf("relativeHref = %q, %v; want %q", got, err, want)
	}
}

func TestRelativeHref_UnresolvablePathIsNamed(t *testing.T) {
	prev := absPath
	t.Cleanup(func() { absPath = prev })
	absPath = func(string) (string, error) { return "", errors.New("no working directory") }
	if _, err := relativeHref(t.TempDir(), "tests/PlaceOrderTest.java"); err == nil || !strings.Contains(err.Error(), "tests/PlaceOrderTest.java") {
		t.Errorf("err = %v, want the path named", err)
	}
}

// TestDocsBuild_RemovesStaleUseCasePages asserts a rebuild removes the page of
// a use case that is gone, says so, and leaves every file it did not write.
func TestDocsBuild_RemovesStaleUseCasePages(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	repo := filepath.Dir(cfg)
	gone := writeTestFile(t, repo, "specs/UC-002-cancel.md", "---\nid: UC-002\ntitle: Cancel Order\n---\n")
	out := filepath.Join(repo, "site")
	own := []string{"uc-009.html", "notes.html"}
	for _, name := range own {
		writeTestFile(t, out, name, "<p>mine</p>")
	}
	opts := docsBuildOptions{Config: cfg, Tests: []string{tests}, Results: []string{"results/*.xml"}, Out: out}
	if err := runDocsBuild(opts, &bytes.Buffer{}); err != nil {
		t.Fatalf("runDocsBuild: %v", err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if err := runDocsBuild(opts, &stdout); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	stale := filepath.Join(out, "uc-002.html")
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("uc-002.html is still there (stat: %v)", err)
	}
	if !strings.Contains(stdout.String(), "Removed "+stale) {
		t.Errorf("stdout = %q, want the removed page named", stdout.String())
	}
	for _, name := range append(own, "uc-001.html", "index.html") {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
