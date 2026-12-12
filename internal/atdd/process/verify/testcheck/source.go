// Package testcheck holds the static and dynamic checks the ATDD flows run on
// the acceptance tests an agent just wrote, after those tests pass:
//
//   - weak.go: every new test asserts an outcome, not only success / no error
//     (optivem/gh-optivem#287);
//   - live.go: flipping a new test's expected value makes it fail
//     (optivem/gh-optivem#310).
//
// Both are reusable: characterize calls them after a use case's tests pass,
// and the story flow can call them after its test side. They work on the
// languages gh-optivem scaffolds: Java, C# (dotnet) and TypeScript.
//
// This file is the shared source scanner: it masks comments and string
// literals (so a brace or a call name inside them never counts), finds the
// test methods by name and lists the calls inside a test body.
package testcheck

import (
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

// Extensions maps a system-test language to its test source extension.
var Extensions = map[string]string{
	projectconfig.LangJava:       ".java",
	projectconfig.LangDotnet:     ".cs",
	projectconfig.LangTypescript: ".ts",
}

// TestCase is one test found in a source file. Body is the byte range of the
// test body, braces included: src[BodyStart:BodyEnd] is "{ ... }".
//
// ParamsStart / ParamsEnd is the byte range of the test's parameter list,
// parentheses excluded (Java / C#: the method's; TypeScript: the test
// callback's); both are 0 when there is none.
type TestCase struct {
	Name        string
	BodyStart   int
	BodyEnd     int
	ParamsStart int
	ParamsEnd   int
}

// maskSource returns src with every comment replaced by spaces and the
// contents of every string or char literal replaced by spaces (the quotes
// stay), keeping every byte offset and newline. Brace matching and call
// scanning then run on plain code.
func maskSource(src string) string {
	b := []byte(src)
	blank := func(i int) {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		switch {
		case c == '/' && i+1 < n && src[i+1] == '/':
			for i < n && src[i] != '\n' {
				blank(i)
				i++
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			stop := n
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				blank(i)
			}
		case c == '@' && i+1 < n && src[i+1] == '"': // C# verbatim string
			i += 2
			for i < n {
				if src[i] == '"' {
					if i+1 < n && src[i+1] == '"' {
						blank(i)
						blank(i + 1)
						i += 2
						continue
					}
					break
				}
				blank(i)
				i++
			}
			i++
		case c == '"' || c == '\'' || c == '`':
			i++
			for i < n && src[i] != c {
				if src[i] == '\\' && i+1 < n {
					blank(i)
					i++
				}
				if c != '`' && src[i] == '\n' { // unterminated: stop at line end
					break
				}
				blank(i)
				i++
			}
			i++
		default:
			i++
		}
	}
	return string(b)
}

// matchClose returns the index of the bracket closing the one at open in the
// masked source, or -1.
func matchClose(mask string, open int) int {
	o := mask[open]
	var cl byte
	switch o {
	case '{':
		cl = '}'
	case '(':
		cl = ')'
	default:
		return -1
	}
	depth := 0
	for i := open; i < len(mask); i++ {
		switch mask[i] {
		case o:
			depth++
		case cl:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

var (
	javaTestRE   = regexp.MustCompile(`\bvoid\s+([A-Za-z_]\w*)\s*\(`)
	dotnetTestRE = regexp.MustCompile(`\b(?:Task|void)\s+([A-Za-z_]\w*)\s*\(`)
	tsTestRE     = regexp.MustCompile(`\btest(\.each|\.eachAlsoFirstRow)?\s*\(`)
)

// FindTests returns every test declared in src, in source order. Java and C#
// tests are methods (`void name(` / `Task Name(`); TypeScript tests are
// `test('title', ...)` calls, the parameterised `test.each(rows)('title', ...)`
// included. A TypeScript title with `$param` placeholders also answers to
// its stripped name (generate.StripTitleParams), as remove-wip-gate does.
func FindTests(lang, src string) []TestCase {
	mask := maskSource(src)
	switch lang {
	case projectconfig.LangJava:
		return findMethodTests(src, mask, javaTestRE)
	case projectconfig.LangDotnet:
		return findMethodTests(src, mask, dotnetTestRE)
	case projectconfig.LangTypescript:
		return findTSTests(src, mask)
	}
	return nil
}

func findMethodTests(src, mask string, re *regexp.Regexp) []TestCase {
	var out []TestCase
	for _, m := range re.FindAllStringSubmatchIndex(mask, -1) {
		paren := m[1] - 1
		closeParen := matchClose(mask, paren)
		if closeParen < 0 {
			continue
		}
		rest := mask[closeParen+1:]
		brace := strings.IndexAny(rest, "{;=")
		if brace < 0 || rest[brace] != '{' {
			continue // abstract / interface / expression-bodied
		}
		open := closeParen + 1 + brace
		end := matchClose(mask, open)
		if end < 0 {
			continue
		}
		out = append(out, TestCase{Name: src[m[2]:m[3]], BodyStart: open, BodyEnd: end + 1, ParamsStart: paren + 1, ParamsEnd: closeParen})
	}
	return out
}

func findTSTests(src, mask string) []TestCase {
	var out []TestCase
	for _, m := range tsTestRE.FindAllStringSubmatchIndex(mask, -1) {
		open := m[1] - 1
		if m[2] >= 0 { // test.each(rows)( — the title follows the second paren
			closeRows := matchClose(mask, open)
			if closeRows < 0 {
				continue
			}
			k := skipSpace(mask, closeRows+1)
			if k >= len(mask) || mask[k] != '(' {
				continue
			}
			open = k
		}
		callEnd := matchClose(mask, open)
		if callEnd < 0 {
			continue
		}
		q := skipSpace(mask, open+1)
		if q >= len(mask) || !strings.ContainsRune("'\"`", rune(mask[q])) {
			continue
		}
		qe := strings.IndexByte(mask[q+1:], mask[q])
		if qe < 0 {
			continue
		}
		title := src[q+1 : q+1+qe]
		after := q + 1 + qe + 1
		seg := mask[after:callEnd]
		from := after
		if arrow := strings.Index(seg, "=>"); arrow >= 0 {
			from = after + arrow + 2
		}
		brace := strings.IndexByte(mask[from:callEnd], '{')
		if brace < 0 {
			continue
		}
		bs := from + brace
		be := matchClose(mask, bs)
		if be < 0 {
			continue
		}
		tc := TestCase{Name: title, BodyStart: bs, BodyEnd: be + 1}
		tc.ParamsStart, tc.ParamsEnd = tsCallbackParams(mask, after, bs)
		out = append(out, tc)
	}
	return out
}

// tsCallbackParams finds the parameter list of a test callback in
// mask[from:body]: `(a, { b })` in `(a, { b }) => {` or `function (a) {`,
// or the bare parameter of `a => {`. It returns 0, 0 when there is none.
func tsCallbackParams(mask string, from, body int) (int, int) {
	seg := mask[from:body]
	arrow := strings.LastIndex(seg, "=>")
	if open := strings.IndexByte(seg, '('); open >= 0 {
		if close := matchClose(mask, from+open); close > 0 && close < body {
			return from + open + 1, close
		}
	}
	if arrow < 0 {
		return 0, 0
	}
	end := from + arrow
	start := end
	for start > from && (isIdent(mask[start-1]) || mask[start-1] == ' ' || mask[start-1] == '\t') {
		start--
	}
	if strings.TrimSpace(mask[start:end]) == "" {
		return 0, 0
	}
	return start, end
}

// matches reports whether the found test answers to a wanted name.
func (t TestCase) matches(want map[string]bool) (string, bool) {
	if want[t.Name] {
		return t.Name, true
	}
	if s := generate.StripTitleParams(t.Name); want[s] {
		return s, true
	}
	return "", false
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// call is one method call inside a test body (offsets into the file).
type call struct {
	name      string
	start     int // offset of the name
	open      int // offset of "("
	close     int // offset of the matching ")", or -1
	receiver  string
	hasArgs   bool
	afterThen bool // a DSL `then()` / `Then()` came earlier in the body
}

var callRE = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*(?:<[^<>()]*>)?\s*\(`)

// calls lists the calls in mask[from:to] in source order.
func calls(mask string, from, to int) []call {
	var out []call
	seenThen := false
	for _, m := range callRE.FindAllStringSubmatchIndex(mask[from:to], -1) {
		c := call{
			name:      mask[from+m[2] : from+m[3]],
			start:     from + m[2],
			open:      from + m[1] - 1,
			afterThen: seenThen,
		}
		c.close = matchClose(mask, c.open)
		k := skipSpace(mask, c.open+1)
		c.hasArgs = k < len(mask) && mask[k] != ')'
		c.receiver = receiverOf(mask, c.start)
		out = append(out, c)
		if c.name == "then" || c.name == "Then" {
			seenThen = true
		}
	}
	return out
}

// receiverOf returns the dotted text right before a call name: "Assert" for
// `Assert.Equal(`, "not" for `.not.toThrow(`, "" when there is none.
func receiverOf(mask string, start int) string {
	i := start - 1
	for i >= 0 && (mask[i] == ' ' || mask[i] == '\t' || mask[i] == '\n' || mask[i] == '\r') {
		i--
	}
	if i < 0 || mask[i] != '.' {
		return ""
	}
	i--
	for i >= 0 && (mask[i] == ' ' || mask[i] == '\t' || mask[i] == '\n' || mask[i] == '\r') {
		i--
	}
	end := i + 1
	for i >= 0 && (isIdent(mask[i])) {
		i--
	}
	return mask[i+1 : end]
}

func isIdent(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
