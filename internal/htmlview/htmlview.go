// Package htmlview renders the shared HTML shell of the local HTML views
// (run view, docs site, coverage; optivem/home#27): one page template and
// one stylesheet, taken from the approved prototype
// (docs/mockups/local-html-views.html), with light/dark themes and Mermaid
// diagrams. Each view renders its own body and hands it to Render.
package htmlview

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"
)

//go:embed style.css
var styleCSS string

//go:embed shell.html.tmpl
var shellTmpl string

// mermaidJS is the bundled Mermaid build (assets/mermaid.min.js, its version
// and source in assets/README.md) an Offline page inlines.
//
//go:embed assets/mermaid.min.js
var mermaidJS string

// MermaidURL is the ES module the shell loads when a page has diagrams.
const MermaidURL = "https://cdn.jsdelivr.net/npm/mermaid@11/dist/mermaid.esm.min.mjs"

var shell = template.Must(template.New("shell").Funcs(template.FuncMap{
	"inc": func(i int) int { return i + 1 },
}).Parse(shellTmpl))

// NavItem is one entry of the views rail at the top of the page.
type NavItem struct {
	Title   string
	Hint    string
	Href    string
	Current bool
}

// Page is what a view hands to the shell.
type Page struct {
	// Title is the browser tab title; required.
	Title string
	// Heading is the page's h1; defaults to Title.
	Heading string
	// Label is the small line above the heading (e.g. "gh optivem · run view").
	Label string
	// Theme forces "light" or "dark"; empty follows the system setting.
	Theme string
	// Nav is the views rail; empty leaves it out.
	Nav []NavItem
	// Stopped, when set, shows the "line stopped" banner with this text.
	Stopped string
	// Body is the view's own HTML, trusted: views build it from templates.
	Body template.HTML
	// Mermaid loads Mermaid and renders every <pre class="mermaid"> block.
	Mermaid bool
	// Offline makes the page work with no network access: Mermaid is
	// inlined from the bundled build instead of loaded from MermaidURL, and
	// no web fonts are loaded (the stylesheet falls back to system fonts).
	// The bundled build adds about 3.5 MB to a page with diagrams.
	Offline bool
	// MermaidScript, with Offline, is the URL of the bundled build the page
	// loads as a script instead of inlining it, so a site of many pages
	// carries one copy (write it with MermaidScriptSource).
	MermaidScript string
	// Footer is a short plain-text line at the bottom.
	Footer string
}

// MermaidScriptSource returns the bundled Mermaid build, for a site that
// writes it once and sets Page.MermaidScript.
func MermaidScriptSource() []byte { return []byte(mermaidJS) }

// Stylesheet returns the shared stylesheet.
func Stylesheet() string { return styleCSS }

// MermaidBlock returns a diagram block for a page body; src is Mermaid
// source, escaped here so the browser hands Mermaid the text unchanged.
// A page that uses it sets Page.Mermaid.
func MermaidBlock(src string) template.HTML {
	return template.HTML(`<pre class="mermaid">` + template.HTMLEscapeString(strings.TrimSpace(src)) + "</pre>")
}

// Render writes the page into w.
func Render(w io.Writer, p Page) error {
	if strings.TrimSpace(p.Title) == "" {
		return fmt.Errorf("htmlview: page title is required")
	}
	switch p.Theme {
	case "", "light", "dark":
	default:
		return fmt.Errorf("htmlview: theme %q is not supported, use \"light\", \"dark\" or empty (follow the system)", p.Theme)
	}
	heading := p.Heading
	if heading == "" {
		heading = p.Title
	}
	data := struct {
		Page
		Heading    string
		CSS        template.CSS
		MermaidURL string
		MermaidJS  template.JS
	}{Page: p, Heading: heading, CSS: template.CSS(styleCSS), MermaidURL: MermaidURL}
	if p.Offline && p.Mermaid {
		data.MermaidJS = template.JS(mermaidJS)
	}
	if err := shell.Execute(w, data); err != nil {
		return fmt.Errorf("htmlview: render %q: %w", p.Title, err)
	}
	return nil
}
