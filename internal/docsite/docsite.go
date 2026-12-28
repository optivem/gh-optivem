// Package docsite builds the docs site of the local HTML views
// (optivem/home#27): one page per use case with its narrative and its
// acceptance criteria, each criterion linked to the acceptance tests that
// carry its ID, plus an index page with the use case diagram. Each use case
// and criterion is colored by its coverage in the latest test results. The
// pages use the shared shell in internal/htmlview.
package docsite

import (
	"bytes"
	"fmt"
	"html/template"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/htmlview"
	"github.com/optivem/gh-optivem/internal/spec"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

// MermaidFile is the bundled Mermaid build the site writes once next to its
// pages when a page has diagrams; the pages load it from there, so they draw
// offline and none carries its own copy.
const MermaidFile = "mermaid.min.js"

// IndexPage is the site's start page.
const IndexPage = "index.html"

// footer ends every page of the site; it is also how a page Build wrote is
// told from any other file.
const footer = "Generated from the use cases and the acceptance-test sources by gh optivem docs build. Do not edit; build it again."

var useCasePageName = regexp.MustCompile(`^uc-\d+\.html$`)

// IsUseCasePageName reports whether name is that of a use case's page.
func IsUseCasePageName(name string) bool { return useCasePageName.MatchString(name) }

// IsBuiltPage reports whether data is a page Build wrote.
func IsBuiltPage(data []byte) bool { return bytes.Contains(data, []byte(footer)) }

// UseCase is one use case of the model.
type UseCase struct {
	// Spec is the parsed use case.
	Spec spec.UseCase
	// Markdown is the use case file's content; its body (after the front
	// matter and the title heading) is shown as the narrative.
	Markdown string
}

// Input is what Build renders.
type Input struct {
	// Name is the project name shown on every page; required.
	Name string
	// UseCases is the use case model, in the order the site lists it.
	UseCases []UseCase
	// Diagram is the use case diagram markdown (use-cases.md); "" leaves it out.
	Diagram string
	// Tests are the acceptance tests read from the test sources.
	Tests []generate.TestCase
	// TestHref returns the link to a test source file from the site
	// directory; required when there are tests.
	TestHref func(file string) string
	// Results are the latest test results; each criterion is colored by the
	// results of the tests that carry its ID. Empty colors every criterion
	// as having no test result.
	Results []spec.Test
	// ResultsSource names where the results were read from (e.g. their
	// globs); shown on the index page.
	ResultsSource string
	// Runs are the `gh optivem implement` runs; each use case page links to
	// the runs that touched it.
	Runs []Run
}

// Run is one `gh optivem implement` run with the use cases it touched.
type Run struct {
	// TS is the run's timestamp directory name, e.g. 20261221-143000.
	TS string
	// Status is the run's status (running, succeeded, failed, ended).
	Status string
	// Href links to the run's page (`gh optivem run view`) from the site
	// directory; "" shows the run without a link.
	Href string
	// UseCases are the IDs of the use cases the run touched.
	UseCases []string
}

// PageFile is the file name of a use case's page, e.g. "uc-001.html".
func PageFile(id string) string { return strings.ToLower(id) + ".html" }

// Build renders the site and returns its pages by file name. It fails on a
// use case with a front matter error, a duplicate use case ID, and a test
// tagged with a criterion of a use case the model does not have.
func Build(in Input) (map[string][]byte, error) {
	if strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("docsite: project name is required")
	}
	seen := map[string]string{}
	for _, uc := range in.UseCases {
		if uc.Spec.FrontErr != "" {
			return nil, fmt.Errorf("docsite: use case %s: %s", uc.Spec.File, uc.Spec.FrontErr)
		}
		if prev, dup := seen[uc.Spec.ID]; dup {
			return nil, fmt.Errorf("docsite: use case %s is defined in both %s and %s", uc.Spec.ID, prev, uc.Spec.File)
		}
		seen[uc.Spec.ID] = uc.Spec.File
	}
	if len(in.Tests) > 0 && in.TestHref == nil {
		return nil, fmt.Errorf("docsite: TestHref is required when there are tests")
	}
	byCriterion := map[string][]generate.TestCase{}
	for _, tc := range in.Tests {
		for _, id := range tc.Tags {
			ucID, _, _ := strings.Cut(id, ".")
			if _, ok := seen[ucID]; !ok {
				return nil, fmt.Errorf("docsite: %s:%d %s is tagged %s, but use case %s is not in the use case model", tc.File, tc.Line, tc.Name, id, ucID)
			}
			byCriterion[id] = append(byCriterion[id], tc)
		}
	}
	byUseCase := map[string][]siteCriterion{}
	for _, uc := range in.UseCases {
		byUseCase[uc.Spec.ID] = criteria(uc.Spec, byCriterion, in.Results)
	}
	pages := map[string][]byte{}
	index, err := in.indexPage(byUseCase)
	if err != nil {
		return nil, err
	}
	pages[IndexPage] = index
	for _, uc := range in.UseCases {
		page, err := in.useCasePage(uc, byUseCase)
		if err != nil {
			return nil, err
		}
		pages[PageFile(uc.Spec.ID)] = page
	}
	for _, page := range pages {
		if bytes.Contains(page, []byte(`class="mermaid"`)) {
			pages[MermaidFile] = htmlview.MermaidScriptSource()
			break
		}
	}
	return pages, nil
}

// siteCriterion is one criterion of a use case page.
type siteCriterion struct {
	ID    string
	Text  string
	Group string
	// Delivered marks a criterion known only from its tests: its text was
	// deleted from the use case once its tests went green.
	Delivered bool
	Tests     []generate.TestCase
	Coverage  Coverage
}

// criteria lists the use case's criteria in file order, then the criteria
// only its tests carry, in ID order, each with its coverage in results.
func criteria(uc spec.UseCase, byCriterion map[string][]generate.TestCase, results []spec.Test) []siteCriterion {
	var out []siteCriterion
	known := map[string]bool{}
	for _, c := range uc.Criteria {
		known[c.ID] = true
		out = append(out, siteCriterion{ID: c.ID, Text: c.Text, Group: c.Group, Tests: byCriterion[c.ID]})
	}
	var delivered []string
	for id := range byCriterion {
		if ucID, _, _ := strings.Cut(id, "."); ucID == uc.ID && !known[id] {
			delivered = append(delivered, id)
		}
	}
	slices.SortFunc(delivered, func(a, b string) int { return criterionNumber(a) - criterionNumber(b) })
	for _, id := range delivered {
		out = append(out, siteCriterion{ID: id, Delivered: true, Tests: byCriterion[id]})
	}
	for i := range out {
		out[i].Coverage = criterionCoverage(out[i].ID, results)
	}
	return out
}

func criterionNumber(id string) int {
	_, n, _ := strings.Cut(id, ".")
	v, _ := strconv.Atoi(n)
	return v
}

func (in Input) render(file, title, heading, current string, body template.HTML, mermaid bool, byUseCase map[string][]siteCriterion) ([]byte, error) {
	var b bytes.Buffer
	err := htmlview.Render(&b, htmlview.Page{
		Title:         title,
		Heading:       heading,
		Label:         "gh optivem docs build · " + in.Name,
		Body:          template.HTML(siteCSS) + in.wiki(current, body, byUseCase),
		Mermaid:       mermaid,
		Offline:       true,
		MermaidScript: MermaidFile,
		Footer:        footer,
	})
	if err != nil {
		return nil, fmt.Errorf("docsite: %s: %w", file, err)
	}
	return b.Bytes(), nil
}

// wiki wraps a page body with the site menu.
func (in Input) wiki(current string, body template.HTML, byUseCase map[string][]siteCriterion) template.HTML {
	var b strings.Builder
	link := func(href, text string) {
		cur := ""
		if href == current {
			cur = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s"%s>%s</a>`, template.HTMLEscapeString(href), cur, text)
	}
	b.WriteString(`<div class="wiki"><nav class="panel side" aria-label="Use case site"><h3>Overview</h3>`)
	link(IndexPage, "Use cases")
	b.WriteString("<h3>Use cases</h3>")
	for _, uc := range in.UseCases {
		cov, _ := useCaseCoverage(byUseCase[uc.Spec.ID])
		link(PageFile(uc.Spec.ID), `<i class="dot `+string(cov)+`" title="`+coverageLabel[cov]+`"></i><span class="mono">`+template.HTMLEscapeString(uc.Spec.ID)+"</span>"+template.HTMLEscapeString(uc.Spec.Title))
	}
	b.WriteString(`</nav><div class="stack">` + string(body) + "</div></div>")
	return template.HTML(b.String())
}

func statusPill(uc spec.UseCase) string {
	if uc.Planned() {
		return `<span class="pill p-none">planned</span>`
	}
	return `<span class="pill p-acc">implemented</span>`
}

func (in Input) indexPage(byUseCase map[string][]siteCriterion) ([]byte, error) {
	var b strings.Builder
	mermaid := false
	if strings.TrimSpace(in.Diagram) != "" {
		diagram, m := markdownHTML(in.Diagram)
		mermaid = m
		b.WriteString(`<div class="panel narr wide">` + string(diagram) + "</div>")
	}
	b.WriteString(`<div class="panel"><h2>Use cases</h2><div class="scroll"><table><thead><tr><th>ID</th><th>Use case</th><th>Status</th><th class="num">criteria</th><th class="num">tests</th><th>Coverage</th><th class="num">passing</th></tr></thead><tbody>`)
	for _, uc := range in.UseCases {
		cs := byUseCase[uc.Spec.ID]
		cov, passing := useCaseCoverage(cs)
		fmt.Fprintf(&b, `<tr class="cov-%s"><td class="mono"><a href="%s">%s</a></td><td>%s</td><td>%s</td><td class="num">%d</td><td class="num">%d</td><td>%s</td><td class="num">%d/%d</td></tr>`,
			cov, PageFile(uc.Spec.ID), template.HTMLEscapeString(uc.Spec.ID), template.HTMLEscapeString(uc.Spec.Title),
			statusPill(uc.Spec), len(cs), testCount(cs), coveragePill(cov), passing, len(cs))
	}
	b.WriteString("</tbody></table></div>")
	if len(in.UseCases) == 0 {
		b.WriteString(`<p class="muted small">The use case model has no use cases yet.</p>`)
	}
	b.WriteString(`<div class="legend">` + coveragePill(CoveragePassing) + coveragePill(CoverageFailing) + coveragePill(CoverageNone) + "</div>")
	if len(in.Results) == 0 {
		fmt.Fprintf(&b, `<p class="muted small">No test results found in %s, so no criterion has a test result. Run the tests and build the site again.</p>`, template.HTMLEscapeString(in.ResultsSource))
	} else {
		fmt.Fprintf(&b, `<p class="muted small">Coverage from the latest results of %d test(s) in %s.</p>`, len(in.Results), template.HTMLEscapeString(in.ResultsSource))
	}
	b.WriteString("</div>")
	return in.render(IndexPage, in.Name+" · use cases", in.Name+" · use cases", IndexPage, template.HTML(b.String()), mermaid, byUseCase)
}

// testCount counts the distinct tests linked to the criteria.
func testCount(cs []siteCriterion) int {
	seen := map[string]bool{}
	for _, c := range cs {
		for _, tc := range c.Tests {
			seen[tc.File+":"+strconv.Itoa(tc.Line)] = true
		}
	}
	return len(seen)
}

func (in Input) useCasePage(uc UseCase, byUseCase map[string][]siteCriterion) ([]byte, error) {
	id := uc.Spec.ID
	file := PageFile(id)
	narrative, mermaid := markdownHTML(narrativeBody(uc.Markdown))
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="crumbs"><a href="%s">%s</a> / <span class="mono">%s</span></div>`, IndexPage, template.HTMLEscapeString(in.Name), template.HTMLEscapeString(id))
	cs := byUseCase[id]
	cov, passing := useCaseCoverage(cs)
	fmt.Fprintf(&b, `<div class="panel narr cov-%s"><div class="row" style="margin-bottom:6px">%s%s<span class="small">%d/%d criteria passing</span><span class="mono muted small">%s</span></div>%s</div>`,
		cov, statusPill(uc.Spec), coveragePill(cov), passing, len(cs), template.HTMLEscapeString(uc.Spec.File), narrative)
	b.WriteString(`<div class="panel"><div class="between"><h2>Acceptance criteria</h2><span class="muted small">each criterion with the acceptance tests that carry its ID</span></div>`)
	if len(cs) == 0 {
		b.WriteString(`<p class="muted small">No acceptance criteria and no tagged acceptance tests yet.</p>`)
	} else {
		b.WriteString(`<ul class="crit">`)
		for _, c := range cs {
			in.writeCriterion(&b, c)
		}
		b.WriteString("</ul>")
	}
	b.WriteString("</div>")
	in.writeRuns(&b, id)
	title := id + " " + uc.Spec.Title
	return in.render(file, title+" · "+in.Name, title, file, template.HTML(b.String()), mermaid, byUseCase)
}

func (in Input) writeCriterion(b *strings.Builder, c siteCriterion) {
	fmt.Fprintf(b, `<li id="%s" class="cov-%s"><span class="cid">%s`, template.HTMLEscapeString(c.ID), c.Coverage, template.HTMLEscapeString(c.ID))
	if c.Group != "" {
		fmt.Fprintf(b, `<span class="src">%s</span>`, template.HTMLEscapeString(c.Group))
	}
	b.WriteString("</span><div>")
	if c.Delivered {
		b.WriteString(`<span class="muted">Built: its text was removed from the use case once its tests went green; the tests below are the spec.</span>`)
	} else {
		b.WriteString(inline(c.Text))
	}
	b.WriteString(`</div><div class="meta"><div>` + coveragePill(c.Coverage) + "</div>")
	if len(c.Tests) == 0 {
		b.WriteString(`<span class="pill p-none">no acceptance test yet</span>`)
	}
	for _, tc := range c.Tests {
		b.WriteString(`<details class="test"><summary>`)
		if tc.Wip {
			b.WriteString(`<span class="pill p-run">wip</span> `)
		}
		fmt.Fprintf(b, `%s <a class="mono" href="%s">%s:%d</a></summary><pre class="code">%s</pre></details>`,
			template.HTMLEscapeString(generate.Title(tc)), template.HTMLEscapeString(in.TestHref(tc.File)),
			template.HTMLEscapeString(tc.File), tc.Line, template.HTMLEscapeString(generate.Scenario(tc, "@"+c.ID)))
	}
	b.WriteString("</div></li>")
}

// writeRuns writes the panel of the runs that touched use case id, newest
// first.
func (in Input) writeRuns(b *strings.Builder, id string) {
	var runs []Run
	for _, r := range in.Runs {
		if slices.Contains(r.UseCases, id) {
			runs = append(runs, r)
		}
	}
	slices.SortFunc(runs, func(a, b Run) int { return strings.Compare(b.TS, a.TS) })
	b.WriteString(`<div class="panel"><div class="between"><h2>Runs</h2><span class="muted small">the gh optivem implement runs that touched this use case</span></div>`)
	if len(runs) == 0 {
		b.WriteString(`<p class="muted small">No run has touched this use case yet.</p></div>`)
		return
	}
	b.WriteString(`<ul class="runs">`)
	for _, r := range runs {
		ts := template.HTMLEscapeString(r.TS)
		if r.Href != "" {
			fmt.Fprintf(b, `<li><a class="mono" href="%s">%s</a> %s</li>`, template.HTMLEscapeString(r.Href), ts, runStatusPill(r.Status))
		} else {
			fmt.Fprintf(b, `<li><span class="mono">%s</span> %s <span class="muted small">no run page yet: gh optivem run view %s --once</span></li>`, ts, runStatusPill(r.Status), ts)
		}
	}
	b.WriteString("</ul></div>")
}

func runStatusPill(status string) string {
	cls := "p-none"
	switch status {
	case "succeeded":
		cls = "p-ok"
	case "failed":
		cls = "p-bad"
	case "running":
		cls = "p-run"
	}
	return `<span class="pill ` + cls + `">` + template.HTMLEscapeString(status) + "</span>"
}

// narrativeBody drops the front matter and the title heading (the page
// heading shows the title) from a use case file.
func narrativeBody(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				lines = lines[i+1:]
				break
			}
		}
	}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "# ") {
			lines = append(lines[:i:i], lines[i+1:]...)
		}
		break
	}
	return strings.Join(lines, "\n")
}

// siteCSS is the docs site's own part of the stylesheet, from the approved
// prototype's docs wiki; the shell carries the shared part.
const siteCSS = `<style>
.wiki{display:grid;grid-template-columns:230px minmax(0,1fr);gap:16px;align-items:start}
.side{position:sticky;top:12px;font-size:.86rem}
.side h3{font-size:.82rem;color:var(--muted);margin:10px 0 4px}
.side h3:first-child{margin-top:0}
.side a{display:block;padding:4px 8px;border-radius:4px;text-decoration:none;color:var(--fg)}
.side a:hover{background:var(--sunk)}
.side a[aria-current="page"]{background:var(--accent-soft);color:var(--accent);font-weight:600}
.side a .mono{color:var(--muted);margin-right:4px}
.crumbs{font-size:.86rem}
.narr{max-width:72ch} .narr.wide{max-width:none}
.narr h2,.narr h3,.narr h4{margin:14px 0 6px}
.narr ol,.narr ul{padding-left:22px;margin:6px 0}
.narr li{margin-bottom:3px}
pre.code{background:var(--sunk);border-radius:6px;padding:10px;overflow-x:auto;font-family:var(--mono);font-size:.8rem;margin:6px 0}
.crit{display:flex;flex-direction:column;gap:8px;list-style:none;margin:0;padding:0}
.runs{display:flex;flex-direction:column;gap:4px;list-style:none;margin:0;padding:0}
.crit li{display:grid;grid-template-columns:86px minmax(0,1fr);gap:4px 12px;padding:10px 12px;border:1px solid var(--line);border-radius:6px;background:var(--surface)}
.crit .cid{font-family:var(--mono);font-size:.8rem;font-weight:500}
.crit .src{display:block;font-family:var(--mono);font-size:.72rem;color:var(--muted)}
.crit .meta{grid-column:2;display:flex;flex-direction:column;gap:4px;font-size:.82rem}
.crit details summary{cursor:pointer}
.crit li.cov-passing{border-left:4px solid var(--ok)} .crit li.cov-failing{border-color:var(--bad);border-left:4px solid var(--bad)} .crit li.cov-none{border-left:4px solid var(--none)}
.narr.cov-passing{border-top:4px solid var(--ok)} .narr.cov-failing{border-top:4px solid var(--bad)} .narr.cov-none{border-top:4px solid var(--none)}
tr.cov-failing td:first-child{box-shadow:inset 3px 0 var(--bad)} tr.cov-passing td:first-child{box-shadow:inset 3px 0 var(--ok)} tr.cov-none td:first-child{box-shadow:inset 3px 0 var(--none)}
.dot{display:inline-block;width:8px;height:8px;border-radius:50%;margin-right:6px;vertical-align:middle}
.dot.passing{background:var(--ok)} .dot.failing{background:var(--bad)} .dot.none{background:var(--none)}
@media (max-width:980px){.wiki{grid-template-columns:minmax(0,1fr)}.side{position:static}}
@media (max-width:700px){.crit li{grid-template-columns:minmax(0,1fr)} .crit .meta{grid-column:1}}
</style>
`
