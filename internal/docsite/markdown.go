package docsite

import (
	"html/template"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/htmlview"
)

// The use case markdown uses a small subset of markdown: headings, lists,
// tables, fenced blocks (Mermaid and Gherkin) and paragraphs with inline
// code, bold and links. markdownHTML renders that subset; anything else is
// shown as escaped text, never dropped.

var (
	mdHeading  = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	mdBullet   = regexp.MustCompile(`^\s*[-*+]\s+(.*)$`)
	mdNumbered = regexp.MustCompile(`^\s*\d+[.)]\s+(.*)$`)
	mdFence    = regexp.MustCompile("^\\s*(```+|~~~+)\\s*([\\w-]*)")
	mdTableSep = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	mdCode     = regexp.MustCompile("`([^`]+)`")
	mdBold     = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdLink     = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	mdComment  = regexp.MustCompile(`^\s*<!--.*-->\s*$`)
)

// markdownHTML renders markdown into HTML for a page body. Headings move one
// level down (the page heading is the only h1). mermaid reports whether a
// Mermaid block was rendered, so the page loads Mermaid.
func markdownHTML(src string) (out template.HTML, mermaid bool) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var b strings.Builder
	var para []string
	list := ""
	flushPara := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>\n")
			para = nil
		}
	}
	closeList := func() {
		if list != "" {
			b.WriteString("</" + list + ">\n")
			list = ""
		}
	}
	openList := func(tag string) {
		flushPara()
		if list != tag {
			closeList()
			b.WriteString("<" + tag + ">\n")
			list = tag
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if m := mdFence.FindStringSubmatch(line); m != nil {
			flushPara()
			closeList()
			var body []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), m[1][:3]); i++ {
				body = append(body, lines[i])
			}
			text := strings.Join(body, "\n")
			if strings.EqualFold(m[2], "mermaid") {
				b.WriteString(string(htmlview.MermaidBlock(text)) + "\n")
				mermaid = true
				continue
			}
			b.WriteString(`<pre class="code">` + template.HTMLEscapeString(text) + "</pre>\n")
			continue
		}
		switch {
		case trimmed == "" || mdComment.MatchString(line):
			flushPara()
			closeList()
		case mdHeading.MatchString(line):
			flushPara()
			closeList()
			m := mdHeading.FindStringSubmatch(line)
			level := min(len(m[1])+1, 6)
			tag := "h" + string(rune('0'+level))
			b.WriteString("<" + tag + ">" + inline(m[2]) + "</" + tag + ">\n")
		case strings.HasPrefix(trimmed, "|") && i+1 < len(lines) && mdTableSep.MatchString(lines[i+1]):
			flushPara()
			closeList()
			b.WriteString(`<div class="scroll"><table><thead><tr>`)
			for _, c := range tableCells(trimmed) {
				b.WriteString("<th>" + inline(c) + "</th>")
			}
			b.WriteString("</tr></thead><tbody>\n")
			for i += 2; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				b.WriteString("<tr>")
				for _, c := range tableCells(strings.TrimSpace(lines[i])) {
					b.WriteString("<td>" + inline(c) + "</td>")
				}
				b.WriteString("</tr>\n")
			}
			i--
			b.WriteString("</tbody></table></div>\n")
		case mdBullet.MatchString(line):
			openList("ul")
			b.WriteString("<li>" + inline(mdBullet.FindStringSubmatch(line)[1]) + "</li>\n")
		case mdNumbered.MatchString(line):
			openList("ol")
			b.WriteString("<li>" + inline(mdNumbered.FindStringSubmatch(line)[1]) + "</li>\n")
		default:
			closeList()
			para = append(para, trimmed)
		}
	}
	flushPara()
	closeList()
	return template.HTML(b.String()), mermaid
}

// tableCells splits one markdown table row into its cells.
func tableCells(row string) []string {
	row = strings.TrimSuffix(strings.TrimPrefix(row, "|"), "|")
	cells := strings.Split(row, "|")
	for i, c := range cells {
		cells[i] = strings.TrimSpace(c)
	}
	return cells
}

// inline escapes text and renders inline code, bold and links. Only http and
// https links become anchors; any other target keeps its text only.
func inline(s string) string {
	var b strings.Builder
	parts := mdCode.Split(s, -1)
	codes := mdCode.FindAllStringSubmatch(s, -1)
	for i, p := range parts {
		b.WriteString(inlineText(p))
		if i < len(codes) {
			b.WriteString("<code>" + template.HTMLEscapeString(codes[i][1]) + "</code>")
		}
	}
	return b.String()
}

func inlineText(s string) string {
	s = template.HTMLEscapeString(s)
	s = mdBold.ReplaceAllString(s, "<b>$1</b>")
	return mdLink.ReplaceAllStringFunc(s, func(m string) string {
		sub := mdLink.FindStringSubmatch(m)
		if strings.HasPrefix(sub[2], "https://") || strings.HasPrefix(sub[2], "http://") {
			return `<a href="` + sub[2] + `">` + sub[1] + "</a>"
		}
		return sub[1]
	})
}
