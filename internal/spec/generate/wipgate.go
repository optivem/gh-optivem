package generate

import (
	"fmt"
	"regexp"
	"strings"
)

// StripWipGates removes the WIP gate (GH_OPTIVEM_RUN_WIP_TESTS) from one test
// source, for the migration off the gate (optivem/gh-optivem#348, #391).
// The gate is an annotation or attribute (Java `@EnabledIfEnvironmentVariable`,
// C# `[...]`) or a statement in the test body (C# / TypeScript); the whole
// annotation, attribute or statement is deleted, line by line. It returns the
// new source and the names of the tests that were gated, in source order,
// without repeats. A source with no gate is returned unchanged with no names.
// A gate that cannot be tied to a test, or that shares an attribute list with
// another attribute, is an error and nothing is changed.
func StripWipGates(path string, src []byte) ([]byte, []string, error) {
	text := string(src)
	toks, err := lex(text)
	if err != nil {
		return nil, nil, ParseError{File: path, Reason: err.Error()}
	}
	var gates []int
	for i, t := range toks {
		if isWipGate(t) {
			gates = append(gates, i)
		}
	}
	if len(gates) == 0 {
		return src, nil, nil
	}
	del := map[int]bool{}
	var removed []string // annotation or attribute names removed, for import cleanup
	var held []gate
	for _, g := range gates {
		s, e, annotation, aname, err := gateRange(toks, g)
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%d: %w", path, toks[g].Line, err)
		}
		held = append(held, gate{toks[g].Line, toks[s].Line, toks[e].Line, annotation})
		for l := toks[s].Line; l <= toks[e].Line; l++ {
			del[l] = true
		}
		if aname != "" {
			removed = append(removed, aname)
		}
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	blanked := make([]string, len(lines))
	for i, l := range lines {
		if !del[i+1] {
			kept = append(kept, l)
			blanked[i] = l
		}
	}
	// The parser rejects the gate, so the tests are read with the gated lines
	// blanked, which keeps every other line number.
	cases, errs, _ := ParseFile(path, []byte(strings.Join(blanked, "\n")))
	if len(errs) > 0 {
		return nil, nil, fmt.Errorf("%s: cannot read the tests, so no gate was removed: %v", path, errs[0])
	}
	var names []string
	for _, h := range held {
		name := gatedTest(cases, h.annotation, h.start, h.end)
		if name == "" {
			return nil, nil, fmt.Errorf("%s:%d: the WIP gate belongs to no test", path, h.line)
		}
		if !contains(names, name) {
			names = append(names, name)
		}
	}
	kept = dropUnusedJavaImports(path, kept, removed)
	return []byte(strings.Join(kept, "\n")), names, nil
}

// gate is the line of one WIP gate and the lines of what holds it.
type gate struct {
	line, start, end int
	annotation       bool
}

// gatedTest is the test an annotation or attribute ending on endLine gates
// (the first test declared after it), or that a body statement starting on
// startLine gates (the last test declared before it).
func gatedTest(cases []TestCase, annotation bool, startLine, endLine int) string {
	name, best := "", 0
	for _, c := range cases {
		switch {
		case annotation && c.Line >= endLine && (name == "" || c.Line < best),
			!annotation && c.Line <= startLine && (name == "" || c.Line >= best):
			name, best = c.Name, c.Line
		}
	}
	return name
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// gateRange returns the token range [s, e] of the annotation, attribute or
// statement holding the gate at toks[g].
func gateRange(toks []token, g int) (s, e int, annotation bool, name string, err error) {
	for p := g - 1; p >= 0; p-- {
		t := toks[p]
		switch {
		case t.punct("@") && p+1 < len(toks) && toks[p+1].Kind == tokIdent:
			a, next, rerr := readJavaAnnotation(toks, p)
			if rerr != nil || next-1 < g {
				return 0, 0, false, "", fmt.Errorf("cannot read the annotation holding the WIP gate")
			}
			return p, next - 1, true, a.name, nil
		case t.punct("[") && attributePosition(toks, p):
			end := matching(toks, p)
			if end < g {
				return 0, 0, false, "", fmt.Errorf("cannot read the attribute holding the WIP gate")
			}
			attrs := readCSharpAttributes(toks[p+1 : end])
			if len(attrs) != 1 {
				return 0, 0, false, "", fmt.Errorf("the WIP gate shares an attribute list with other attributes; remove it by hand")
			}
			return p, end, true, "", nil
		case t.punct(";") || t.punct("{") || t.punct("}"):
			s = p + 1
			depth := 0
			for q := g; q < len(toks); q++ {
				switch {
				case toks[q].punct("("):
					depth++
				case toks[q].punct(")"):
					depth--
				case toks[q].punct(";") && depth <= 0:
					return s, q, false, "", nil
				}
			}
			return 0, 0, false, "", fmt.Errorf("the statement holding the WIP gate has no end")
		}
	}
	return 0, 0, false, "", fmt.Errorf("cannot find what holds the WIP gate")
}

// dropUnusedJavaImports removes the `import ...<Name>;` line of each removed
// Java annotation that nothing else in the file uses.
func dropUnusedJavaImports(path string, lines []string, names []string) []string {
	if !strings.HasSuffix(strings.ToLower(path), ".java") {
		return lines
	}
	for _, n := range names {
		imp := regexp.MustCompile(`^\s*import\s+[\w.]+\.` + regexp.QuoteMeta(n) + `;\s*$`)
		use := regexp.MustCompile(`\b` + regexp.QuoteMeta(n) + `\b`)
		idx, others := -1, false
		for i, l := range lines {
			switch {
			case imp.MatchString(l):
				idx = i
			case use.MatchString(l):
				others = true
			}
		}
		if idx >= 0 && !others {
			lines = append(lines[:idx], lines[idx+1:]...)
		}
	}
	return lines
}
