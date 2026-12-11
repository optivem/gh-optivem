package generate

import (
	"fmt"
	"strings"
)

// Token kinds.
const (
	tokIdent    = "ident"
	tokNumber   = "number"
	tokString   = "string"
	tokTemplate = "template"
	tokPunct    = "punct"
)

// token is one lexeme. For strings and templates Text is the content without
// the quotes; for everything else it is the source text.
type token struct {
	Kind string
	Text string
	Line int
}

func (t token) is(kind, text string) bool { return t.Kind == kind && t.Text == text }

func (t token) punct(text string) bool { return t.is(tokPunct, text) }

func (t token) String() string {
	switch t.Kind {
	case tokString:
		return `"` + t.Text + `"`
	case tokTemplate:
		return "`" + t.Text + "`"
	}
	return t.Text
}

// lex tokenizes C-family source (Java, C#, TypeScript): comments are dropped,
// strings and template literals are single tokens, so parentheses and
// semicolons inside them never confuse the structural scan.
func lex(src string) ([]token, error) {
	lx := lexer{src: strings.ReplaceAll(src, "\r\n", "\n"), line: 1}
	for lx.i < len(lx.src) {
		if err := lx.step(); err != nil {
			return nil, err
		}
	}
	return lx.toks, nil
}

// lexer is the scan state of lex.
type lexer struct {
	src  string
	i    int
	line int
	toks []token
}

// step consumes the next token, comment or whitespace run.
func (lx *lexer) step() error {
	src, i := lx.src, lx.i
	c := src[i]
	switch {
	case c == '\n':
		lx.line++
		lx.i++
	case c == ' ' || c == '\t' || c == '\r' || c == '\f':
		lx.i++
	case strings.HasPrefix(src[i:], "//"):
		lx.lineComment()
	case strings.HasPrefix(src[i:], "/*"):
		return lx.blockComment()
	case c == '"' || c == '\'' || c == '`' || (c == '@' || c == '$') && i+1 < len(src) && src[i+1] == '"':
		return lx.literal(c)
	case isDigit(c):
		lx.number()
	case isIdentStart(c):
		lx.ident()
	default:
		lx.punct()
	}
	return nil
}

// lineComment skips a // comment up to (not including) the line break.
func (lx *lexer) lineComment() {
	for lx.i < len(lx.src) && lx.src[lx.i] != '\n' {
		lx.i++
	}
}

// blockComment skips a /* */ comment, counting the lines it spans.
func (lx *lexer) blockComment() error {
	src, i := lx.src, lx.i
	end := strings.Index(src[i+2:], "*/")
	if end < 0 {
		return fmt.Errorf("line %d: unterminated block comment", lx.line)
	}
	lx.line += strings.Count(src[i:i+2+end], "\n")
	lx.i += end + 4
	return nil
}

// literal scans a string or template literal that starts with c.
func (lx *lexer) literal(c byte) error {
	switch c {
	case '@': // C# verbatim string
		return lx.quoted(1, '"', false, tokString)
	case '$': // C# interpolated string
		return lx.quoted(1, '"', true, tokTemplate)
	case '`':
		return lx.template()
	default:
		return lx.quoted(0, c, true, tokString)
	}
}

// template scans a backtick template literal.
func (lx *lexer) template() error {
	src, i := lx.src, lx.i
	text, n, err := scanTemplate(src[i:])
	if err != nil {
		return fmt.Errorf("line %d: %w", lx.line, err)
	}
	lx.toks = append(lx.toks, token{tokTemplate, text, lx.line})
	lx.line += strings.Count(src[i:i+n], "\n")
	lx.i += n
	return nil
}

// number scans a numeric literal, including a decimal point followed by a digit.
func (lx *lexer) number() {
	src, j := lx.src, lx.i
	for j < len(src) && (isIdentByte(src[j]) || src[j] == '.' && j+1 < len(src) && isDigit(src[j+1])) {
		j++
	}
	lx.emit(tokNumber, j)
}

// ident scans an identifier.
func (lx *lexer) ident() {
	src, j := lx.src, lx.i
	for j < len(src) && isIdentByte(src[j]) {
		j++
	}
	lx.emit(tokIdent, j)
}

// punct scans a punctuation token, preferring the known multi-byte operators.
func (lx *lexer) punct() {
	n := 1
	for _, p := range []string{"=>", "->", "::", "...", "?.", "??", "===", "!==", "==", "!="} {
		if strings.HasPrefix(lx.src[lx.i:], p) {
			n = len(p)
			break
		}
	}
	lx.emit(tokPunct, lx.i+n)
}

// emit appends the token src[i:end] of the given kind and moves past it.
func (lx *lexer) emit(kind string, end int) {
	lx.toks = append(lx.toks, token{kind, lx.src[lx.i:end], lx.line})
	lx.i = end
}

// quoted scans a quoted literal that starts prefix bytes after the cursor,
// appends it as a token of the given kind and moves past it. Verbatim strings
// (no escapes) may span lines, so the line count follows their content.
func (lx *lexer) quoted(prefix int, q byte, escapes bool, kind string) error {
	text, n, err := scanQuoted(lx.src[lx.i+prefix:], q, escapes)
	if err != nil {
		return fmt.Errorf("line %d: %w", lx.line, err)
	}
	lx.toks = append(lx.toks, token{kind, text, lx.line})
	if !escapes {
		lx.line += strings.Count(lx.src[lx.i:lx.i+prefix+n], "\n")
	}
	lx.i += prefix + n
	return nil
}

// scanQuoted reads a quoted literal starting at s[0] == q and returns its
// content and the number of bytes consumed. With escapes, a backslash escapes
// the next byte; without (C# verbatim), a doubled quote is a literal quote.
func scanQuoted(s string, q byte, escapes bool) (string, int, error) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case escapes && c == '\\' && i+1 < len(s):
			b.WriteByte(c)
			b.WriteByte(s[i+1])
			i++
		case !escapes && c == q && i+1 < len(s) && s[i+1] == q:
			b.WriteByte(c)
			i++
		case c == q:
			return b.String(), i + 1, nil
		case escapes && c == '\n':
			return "", 0, fmt.Errorf("unterminated string literal")
		default:
			b.WriteByte(c)
		}
	}
	return "", 0, fmt.Errorf("unterminated string literal")
}

// scanTemplate reads a TS template literal, skipping over `${...}`
// interpolations so a backtick inside one does not end the literal.
func scanTemplate(s string) (string, int, error) {
	depth := 0
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case depth == 0 && s[i] == '`':
			return s[1:i], i + 1, nil
		case strings.HasPrefix(s[i:], "${"):
			depth++
			i++
		case depth > 0 && s[i] == '}':
			depth--
		}
	}
	return "", 0, fmt.Errorf("unterminated template literal")
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
func isIdentByte(c byte) bool { return isIdentStart(c) || isDigit(c) }

// matching returns the index of the bracket that closes toks[open]
// ("(", "[" or "{"), or -1.
func matching(toks []token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		if toks[i].Kind != tokPunct {
			continue
		}
		switch toks[i].Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// splitTop splits toks on sep at bracket depth 0. Empty trailing parts (a
// trailing comma) are dropped.
func splitTop(toks []token, sep string) [][]token {
	var parts [][]token
	depth, start := 0, 0
	for i, t := range toks {
		if t.Kind != tokPunct {
			continue
		}
		switch t.Text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case sep:
			if depth == 0 {
				parts = append(parts, toks[start:i])
				start = i + 1
			}
		}
	}
	if start < len(toks) {
		parts = append(parts, toks[start:])
	}
	return parts
}

func joinTokens(toks []token) string {
	parts := make([]string, len(toks))
	for i, t := range toks {
		parts[i] = t.String()
	}
	return strings.Join(parts, " ")
}
