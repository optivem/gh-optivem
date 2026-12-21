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
	if len(pages) != 3 {
		t.Fatalf("pages = %d, want 3 (index, uc-001, uc-002)", len(pages))
	}
	for _, name := range []string{"index.html", "uc-001.html", "uc-002.html"} {
		if _, ok := pages[name]; !ok {
			t.Fatalf("missing page %s", name)
		}
	}
	assertContains(t, pages["index.html"], "index.html",
		`<a href="uc-001.html">UC-001</a>`, "Place Order", "Cancel Order",
		`<pre class="mermaid">flowchart LR`, `mermaid.esm.min.mjs`, "<th>Screen</th>", "<td>Cart</td>",
		`<span class="pill p-none">planned</span>`)
}

func TestBuild_LinksEachCriterionToItsTests(t *testing.T) {
	page := build(t, sampleInput(t))["uc-001.html"]
	assertContains(t, page, "uc-001.html",
		`<h1>UC-001 Place Order</h1>`,
		`<li id="UC-001.1">`, "A valid order is placed.",
		`<a class="mono" href="../tests/PlaceOrderTest.java">tests/PlaceOrderTest.java:12</a>`,
		"Should place order", "@UC-001.1", "When place order",
		`<li id="UC-001.2">`, "no acceptance test yet",
		// UC-001.3 is only in the tests: its text was deleted once green.
		`<li id="UC-001.3">`, "the tests below are the spec", `<span class="pill p-run">wip</span>`,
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
