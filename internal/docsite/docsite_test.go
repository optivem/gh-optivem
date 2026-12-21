package docsite

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/spec"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

const placeOrderMD = "---\nid: UC-001\ntitle: Place Order\n---\n\n# UC-001 Place Order\n\nActor: **Customer**. Uses `POST /orders`.\n\n## Main scenario\n1. Customer enters the SKU.\n2. System places the order.\n\n## Acceptance criteria\n- UC-001.1: A valid order is placed.\n- UC-001.2: Base price = unit price x quantity.\n"

const cancelOrderMD = "---\nid: UC-002\ntitle: Cancel Order\nstatus: planned\n---\n\n# UC-002 Cancel Order\n\nThe customer cancels an order <script>.\n"

func sampleInput(t *testing.T) Input {
	t.Helper()
	ucs := []UseCase{
		{Spec: spec.Parse("UC-001-place-order.md", placeOrderMD), Markdown: placeOrderMD},
		{Spec: spec.Parse("UC-002-cancel-order.md", cancelOrderMD), Markdown: cancelOrderMD},
	}
	tests := []generate.TestCase{
		{File: "tests/PlaceOrderTest.java", Line: 12, Name: "shouldPlaceOrder", Tags: []string{"UC-001.1"},
			Sections: []generate.Section{{Keyword: generate.KeywordWhen, Subject: generate.Call{Name: "placeOrder"}}, {Keyword: generate.KeywordThen, Subject: generate.Call{Name: "shouldSucceed"}}}},
		{File: "tests/PlaceOrderTest.java", Line: 30, Name: "shouldRecordTimestamp", Tags: []string{"UC-001.3"}, Wip: true},
	}
	return Input{
		Name:     "Shop",
		UseCases: ucs,
		Diagram:  "# Use cases\n\n| Screen | Use case |\n|---|---|\n| Cart | UC-001 |\n\n```mermaid\nflowchart LR\n  Customer --> UC001\n```\n",
		Tests:    tests,
		TestHref: func(file string) string { return "../" + file },
	}
}

func build(t *testing.T, in Input) map[string]string {
	t.Helper()
	pages, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	out := map[string]string{}
	for k, v := range pages {
		out[k] = string(v)
	}
	return out
}

func assertContains(t *testing.T, page, name string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(page, w) {
			t.Errorf("%s lacks %q", name, w)
		}
	}
}

func TestBuild_WritesIndexAndOnePagePerUseCase(t *testing.T) {
	pages := build(t, sampleInput(t))
	if len(pages) != 4 {
		t.Fatalf("files = %d, want 4 (index, uc-001, uc-002, mermaid.min.js)", len(pages))
	}
	for _, name := range []string{"index.html", "uc-001.html", "uc-002.html", MermaidFile} {
		if _, ok := pages[name]; !ok {
			t.Fatalf("missing page %s", name)
		}
	}
	assertContains(t, pages["index.html"], "index.html",
		`<a href="uc-001.html">UC-001</a>`, "Place Order", "Cancel Order",
		`<pre class="mermaid">flowchart LR`, `<script src="mermaid.min.js">`, "<th>Screen</th>", "<td>Cart</td>",
		`<span class="pill p-none">planned</span>`)
}

// TestBuild_MermaidOffline asserts no page holds a CDN URL for Mermaid and
// the bundled build is written once (optivem/gh-optivem#528).
func TestBuild_MermaidOffline(t *testing.T) {
	pages := build(t, sampleInput(t))
	if len(pages[MermaidFile]) < 100000 {
		t.Errorf("%s is missing or not the bundled build", MermaidFile)
	}
	for name, page := range pages {
		if name == MermaidFile {
			continue
		}
		if strings.Contains(page, "cdn.jsdelivr.net") || strings.Contains(page, "mermaid.esm") {
			t.Errorf("%s loads Mermaid from the CDN", name)
		}
	}
}

func TestBuild_LinksEachCriterionToItsTests(t *testing.T) {
	page := build(t, sampleInput(t))["uc-001.html"]
	assertContains(t, page, "uc-001.html",
		`<h1>UC-001 Place Order</h1>`,
		`<li id="UC-001.1" class="cov-none">`, "A valid order is placed.",
		`<a class="mono" href="../tests/PlaceOrderTest.java">tests/PlaceOrderTest.java:12</a>`,
		"Should place order", "@UC-001.1", "When place order",
		`<li id="UC-001.2" class="cov-none">`, "no acceptance test yet",
		// UC-001.3 is only in the tests: its text was deleted once green.
		`<li id="UC-001.3" class="cov-none">`, "the tests below are the spec", `<span class="pill p-run">wip</span>`,
		// narrative markdown
		"<b>Customer</b>", "<code>POST /orders</code>", "<h3>Main scenario</h3>", "<li>Customer enters the SKU.</li>")
	if strings.Count(page, "<h1>") != 1 {
		t.Errorf("want exactly one h1 (the title heading is dropped from the narrative)")
	}
	if strings.Index(page, `id="UC-001.2"`) > strings.Index(page, `id="UC-001.3"`) {
		t.Errorf("criteria from the use case must come before the ones known only from tests")
	}
	if strings.Contains(page, "mermaid.esm") {
		t.Errorf("a page without diagrams must not load Mermaid")
	}
}

func TestBuild_EscapesUseCaseText(t *testing.T) {
	page := build(t, sampleInput(t))["uc-002.html"]
	if strings.Contains(page, "order <script>") {
		t.Fatalf("narrative text is not escaped")
	}
	assertContains(t, page, "uc-002.html", "order &lt;script&gt;", "No acceptance criteria and no tagged acceptance tests yet.")
}

func TestBuild_Errors(t *testing.T) {
	cases := map[string]struct {
		mutate func(*Input)
		want   string
	}{
		"unknown use case": {func(in *Input) { in.Tests[0].Tags = []string{"UC-009.1"} }, "use case UC-009 is not in the use case model"},
		"duplicate id":     {func(in *Input) { in.UseCases[1].Spec.ID = "UC-001" }, "UC-001 is defined in both"},
		"front matter":     {func(in *Input) { in.UseCases[0].Spec.FrontErr = "missing id" }, "missing id"},
		"no name":          {func(in *Input) { in.Name = " " }, "project name is required"},
		"no href":          {func(in *Input) { in.TestHref = nil }, "TestHref is required"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			in := sampleInput(t)
			c.mutate(&in)
			_, err := Build(in)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

func TestMarkdownHTML_LinksOnlyWebTargets(t *testing.T) {
	out, _ := markdownHTML("See [the docs](https://example.com/a) and [evil](javascript:alert(1)).")
	got := string(out)
	if !strings.Contains(got, `<a href="https://example.com/a">the docs</a>`) || strings.Contains(got, "javascript:") {
		t.Fatalf("links rendered wrong: %s", got)
	}
}

func result(ids []string, statuses ...spec.Status) spec.Test {
	t := spec.Test{Class: "PlaceOrderTest", Method: "m", IDs: ids}
	for _, st := range statuses {
		t.Results = append(t.Results, spec.Result{Name: "m", Status: st})
	}
	return t
}

func TestCriterionCoverage(t *testing.T) {
	cases := map[string]struct {
		results []spec.Test
		want    Coverage
	}{
		"no result":            {nil, CoverageNone},
		"other criterion":      {[]spec.Test{result([]string{"UC-001.2"}, spec.StatusPassed)}, CoverageNone},
		"all passed":           {[]spec.Test{result([]string{"UC-001.1"}, spec.StatusPassed, spec.StatusPassed), result([]string{"UC-001.1", "UC-001.2"}, spec.StatusPassed)}, CoveragePassing},
		"one result failed":    {[]spec.Test{result([]string{"UC-001.1"}, spec.StatusPassed), result([]string{"UC-001.1"}, spec.StatusPassed, spec.StatusFailed)}, CoverageFailing},
		"only skipped":         {[]spec.Test{result([]string{"UC-001.1"}, spec.StatusSkipped)}, CoverageNone},
		"passed and skipped":   {[]spec.Test{result([]string{"UC-001.1"}, spec.StatusPassed), result([]string{"UC-001.1"}, spec.StatusSkipped)}, CoverageNone},
		"failed beats skipped": {[]spec.Test{result([]string{"UC-001.1"}, spec.StatusSkipped), result([]string{"UC-001.1"}, spec.StatusFailed)}, CoverageFailing},
	}
	for name, c := range cases {
		if got := criterionCoverage("UC-001.1", c.results); got != c.want {
			t.Errorf("%s: coverage = %s, want %s", name, got, c.want)
		}
	}
}

func TestUseCaseCoverage(t *testing.T) {
	cs := func(covs ...Coverage) []siteCriterion {
		var out []siteCriterion
		for _, c := range covs {
			out = append(out, siteCriterion{Coverage: c})
		}
		return out
	}
	cases := []struct {
		name        string
		criteria    []siteCriterion
		want        Coverage
		wantPassing int
	}{
		{"no criteria", nil, CoverageNone, 0},
		{"all passing", cs(CoveragePassing, CoveragePassing), CoveragePassing, 2},
		{"one failing", cs(CoveragePassing, CoverageFailing, CoverageNone), CoverageFailing, 1},
		{"partly tested", cs(CoveragePassing, CoverageNone), CoverageNone, 1},
	}
	for _, c := range cases {
		got, passing := useCaseCoverage(c.criteria)
		if got != c.want || passing != c.wantPassing {
			t.Errorf("%s: = %s %d, want %s %d", c.name, got, passing, c.want, c.wantPassing)
		}
	}
}

func TestBuild_ColorsUseCasesAndCriteriaByResults(t *testing.T) {
	in := sampleInput(t)
	in.ResultsSource = "build/test-results/**/*.xml"
	in.Results = []spec.Test{
		result([]string{"UC-001.1"}, spec.StatusPassed),
		result([]string{"UC-001.3"}, spec.StatusFailed),
	}
	pages := build(t, in)
	assertContains(t, pages["uc-001.html"], "uc-001.html",
		`<li id="UC-001.1" class="cov-passing">`, `<li id="UC-001.2" class="cov-none">`, `<li id="UC-001.3" class="cov-failing">`,
		`<div class="panel narr cov-failing">`, "1/3 criteria passing",
		`<span class="pill p-ok cov">passing</span>`, `<span class="pill p-bad cov">failing</span>`, `<span class="pill p-none cov">no test result</span>`)
	assertContains(t, pages["index.html"], "index.html",
		`<tr class="cov-failing"><td class="mono"><a href="uc-001.html">`, `<td class="num">1/3</td>`,
		`<tr class="cov-none"><td class="mono"><a href="uc-002.html">`,
		`<i class="dot failing" title="failing"></i>`, "latest results of 2 test(s) in build/test-results/**/*.xml")

	in.Results = []spec.Test{result([]string{"UC-001.1"}, spec.StatusPassed), result([]string{"UC-001.2", "UC-001.3"}, spec.StatusPassed)}
	assertContains(t, build(t, in)["uc-001.html"], "uc-001.html (all passing)", `<div class="panel narr cov-passing">`, "3/3 criteria passing")
}

func TestBuild_NoResultsSaysSo(t *testing.T) {
	in := sampleInput(t)
	in.ResultsSource = "junit-results/*.xml"
	assertContains(t, build(t, in)["index.html"], "index.html", "No test results found in junit-results/*.xml")
}

// TestBuild_LinksEachUseCaseToTheRunsThatTouchedIt asserts a use case page
// lists its runs newest first, linked to their run view, and says when a
// run has no page yet or no run touched the use case.
func TestBuild_LinksEachUseCaseToTheRunsThatTouchedIt(t *testing.T) {
	in := sampleInput(t)
	in.Runs = []Run{
		{TS: "20261220-090000", Status: "failed", Href: "../.gh-optivem/runs/20261220-090000/run-view.html", UseCases: []string{"UC-001"}},
		{TS: "20261221-143000", Status: "succeeded", UseCases: []string{"UC-001", "UC-009"}},
	}
	pages := build(t, in)
	uc1 := pages["uc-001.html"]
	assertContains(t, uc1, "uc-001.html",
		`<a class="mono" href="../.gh-optivem/runs/20261220-090000/run-view.html">20261220-090000</a> <span class="pill p-bad">failed</span>`,
		"gh optivem run view 20261221-143000 --once")
	if strings.Index(uc1, "20261221-143000") > strings.Index(uc1, "20261220-090000") {
		t.Errorf("runs are not newest first")
	}
	assertContains(t, pages["uc-002.html"], "uc-002.html", "No run has touched this use case yet.")
}
