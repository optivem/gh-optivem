package testcheck

// Liveness check (optivem/gh-optivem#310, delta C8 of optivem/gh-optivem#301).
//
// A characterization test must pass against the existing code, so right red
// cannot show it checks anything. After a use case's tests pass, this check
// takes each new test and changes the expected value it asserts, in its first
// outcome assertion with an argument it can flip:
//
//   - a literal (a string, a number or a boolean) is changed in place;
//   - a parameter of a parameterised test (Java @ParameterizedTest, C#
//     [Theory], TypeScript test.each) is changed at the top of the test body,
//     by its declared type (Java / C#) or its runtime type (TypeScript);
//   - an enum constant (an enum declared under the roots) becomes another
//     value of the enum (optivem/gh-optivem#336).
//
// The flipped tests of one file are written together and run in one batch,
// then the file is restored. Each flipped test must fail; a test that still
// passes checks nothing and fails the gate.
//
// Running tests is behind TestRunner, so the check itself needs no
// toolchain: the flow wires a runner that calls `gh optivem system-test run`;
// unit tests fake it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestRunner runs a batch of acceptance tests by name in one run. failed
// holds the tests that ran and failed (a test not in it passed); err means
// the run gave no verdict at all.
type TestRunner interface {
	RunTests(ctx context.Context, lang string, names []string) (failed map[string]bool, err error)
}

// Liveness is the result for one test.
type Liveness int

const (
	// Live: the flipped test failed.
	Live Liveness = iota
	// NotLive: the flipped test still passed.
	NotLive
	// Unflippable: no expected value to flip (no literal, parameter or enum
	// constant argument in an outcome assertion); the test is not run.
	Unflippable
)

// LiveResult is the check's verdict on one test.
type LiveResult struct {
	Test     string
	File     string
	Liveness Liveness
	// From / To describe the flip ("\"100.00\"" -> "\"100.00-flipped\"").
	From, To string
}

// flip is one planned change of an expected value: src[start:end] becomes
// to. from, when set, describes the change instead of src[start:end] (an
// inserted rebinding of a parameter).
type flip struct {
	start, end int
	to         string
	from       string
}

// describe returns the flip's From / To for a LiveResult.
func (f flip) describe(src string) (string, string) {
	if f.from != "" {
		return f.from, strings.TrimSpace(f.to)
	}
	return src[f.start:f.end], f.to
}

var (
	numberRE = regexp.MustCompile(`^-?\d+(\.\d+)?[mMdDfFlL]?$`)
	tokenRE  = regexp.MustCompile(`[A-Za-z_$][\w$]*|\d+(?:\.\d+)?[mMdDfFlL]?`)
)

// planFlip finds the expected value to flip in a test, in the first outcome
// assertion that has one: its first literal argument, else its first argument
// that is a parameter of the test, else its first argument that is an enum
// constant (enums: the enum types declared under the roots).
func planFlip(lang, src string, t TestCase, enums map[string]bool) (flip, bool) {
	mask := maskSource(src)
	cs, st := assertionCalls(mask, t)
	params := testParams(lang, src, mask, t)
	for i, c := range cs {
		if st[i] != Outcome || c.close < 0 || !c.hasArgs {
			continue
		}
		if f, ok := firstLiteral(lang, src, mask, c.open+1, c.close); ok {
			return f, true
		}
		for _, a := range topArgs(mask, c.open+1, c.close) {
			arg := strings.TrimSpace(src[a[0]:a[1]])
			if p, ok := params[arg]; ok {
				if f, ok := flipParam(lang, t, p, enums); ok {
					return f, true
				}
			}
			if f, ok := flipEnumConstant(lang, src, a, enums); ok {
				return f, true
			}
		}
	}
	return flip{}, false
}

// param is one test parameter: its name, its declared type (Java / C#; empty
// in TypeScript) and whether it may be assigned.
type param struct {
	name, typ  string
	assignable bool
}

var (
	annotationRE = regexp.MustCompile(`@[\w.]+(\s*\([^()]*\))?|\[[^\[\]]*\]`)
	identRE      = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
	enumConstRE  = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\s*\.\s*([A-Za-z_$][\w$]*)$`)
	enumDeclRE   = regexp.MustCompile(`\benum\s+([A-Za-z_$][\w$]*)`)
)

// testParams lists the test's parameters by name.
func testParams(lang, src, mask string, t TestCase) map[string]param {
	out := map[string]param{}
	if t.ParamsEnd <= t.ParamsStart {
		return out
	}
	for _, a := range topArgs(mask, t.ParamsStart, t.ParamsEnd) {
		decl := strings.TrimSpace(src[a[0]:a[1]])
		if lang == projectconfig.LangTypescript {
			for _, n := range tsParamNames(decl) {
				out[n] = param{name: n, assignable: true}
			}
			continue
		}
		decl = strings.TrimSpace(annotationRE.ReplaceAllString(decl, " "))
		if eq := strings.IndexByte(decl, '='); eq >= 0 { // C# default value
			decl = strings.TrimSpace(decl[:eq])
		}
		fields := strings.Fields(decl)
		if len(fields) < 2 || !identRE.MatchString(fields[len(fields)-1]) {
			continue
		}
		p := param{name: fields[len(fields)-1], assignable: true}
		var typ []string
		for _, f := range fields[:len(fields)-1] {
			switch f {
			case "final", "in", "ref", "out", "params", "this":
				p.assignable = false
			default:
				typ = append(typ, f)
			}
		}
		p.typ = strings.Join(typ, "")
		out[p.name] = p
	}
	return out
}

// tsParamNames returns the names a TypeScript parameter binds: `a`,
// `a: string`, `a = 1`, or each name of a destructured `{ a, b: c }` /
// `[a, b]` (a nested pattern is left alone).
func tsParamNames(decl string) []string {
	decl = strings.TrimSpace(decl)
	if decl == "" {
		return nil
	}
	if decl[0] == '{' || decl[0] == '[' {
		close := strings.LastIndexAny(decl, "}]")
		if close <= 0 {
			return nil
		}
		var out []string
		for _, part := range strings.Split(decl[1:close], ",") {
			part = strings.TrimSpace(part)
			if eq := strings.IndexByte(part, '='); eq >= 0 {
				part = strings.TrimSpace(part[:eq])
			}
			if colon := strings.IndexByte(part, ':'); colon >= 0 && decl[0] == '{' {
				part = strings.TrimSpace(part[colon+1:]) // renamed: { a: b } binds b
			}
			part = strings.TrimPrefix(part, "...")
			if identRE.MatchString(part) {
				out = append(out, part)
			}
		}
		return out
	}
	if i := strings.IndexAny(decl, ":="); i >= 0 {
		decl = decl[:i]
	}
	fields := strings.Fields(decl)
	if len(fields) == 0 {
		return nil
	}
	n := strings.TrimSuffix(strings.TrimPrefix(fields[len(fields)-1], "..."), "?")
	if identRE.MatchString(n) {
		return []string{n}
	}
	return nil
}

// flipParam plans the rebinding of a parameter at the top of the test body,
// so every case of a parameterised test runs with its expectation changed.
func flipParam(lang string, t TestCase, p param, enums map[string]bool) (flip, bool) {
	if !p.assignable {
		return flip{}, false
	}
	n := p.name
	var stmt string
	switch lang {
	case projectconfig.LangTypescript:
		stmt = n + " = (typeof " + n + " === 'string' ? " + n + " + '-flipped' : typeof " + n + " === 'number' ? " + n + " + 1 : typeof " + n + " === 'boolean' ? !" + n + " : 'flipped') as any;"
	default:
		typ := strings.TrimSuffix(p.typ, "?")
		switch {
		case typ == "String" || typ == "string":
			stmt = n + " += \"-flipped\";"
		case numericTypes[typ]:
			stmt = n + " += 1;"
		case typ == "boolean" || typ == "Boolean" || typ == "bool":
			stmt = n + " = !" + n + ";"
		case lang == projectconfig.LangJava && (typ == "BigDecimal" || typ == "java.math.BigDecimal"):
			stmt = n + " = " + n + ".add(java.math.BigDecimal.ONE);"
		case enums[typ] && lang == projectconfig.LangJava:
			stmt = n + " = " + typ + ".values()[(" + n + ".ordinal() + 1) % " + typ + ".values().length];"
		case enums[typ] && lang == projectconfig.LangDotnet && p.typ == typ:
			stmt = n + " = (" + typ + ")((int)" + n + " + 1);"
		default:
			return flip{}, false
		}
	}
	at := t.BodyStart + 1
	return flip{start: at, end: at, to: " " + stmt, from: "parameter " + n}, true
}

// numericTypes are the Java and C# number types `x += 1` changes.
var numericTypes = map[string]bool{
	"int": true, "long": true, "short": true, "byte": true, "double": true, "float": true,
	"Integer": true, "Long": true, "Short": true, "Byte": true, "Double": true, "Float": true,
	"decimal": true, "uint": true, "ulong": true, "ushort": true, "sbyte": true,
}

// flipEnumConstant plans the change of an `Enum.CONSTANT` argument to another
// value of the enum.
func flipEnumConstant(lang, src string, a [2]int, enums map[string]bool) (flip, bool) {
	raw := src[a[0]:a[1]]
	m := enumConstRE.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil || !enums[m[1]] {
		return flip{}, false
	}
	start := a[0] + strings.Index(raw, strings.TrimSpace(raw))
	end := start + len(strings.TrimSpace(raw))
	e, c := m[1], m[0]
	var to string
	switch lang {
	case projectconfig.LangJava:
		to = e + ".values()[(" + c + ".ordinal() + 1) % " + e + ".values().length]"
	case projectconfig.LangDotnet:
		to = "((" + e + ")((int)" + c + " + 1))"
	default:
		to = "((" + c + " as any) + 1)"
	}
	return flip{start: start, end: end, to: to}, true
}

// topArgs splits mask[from:to] (an argument or parameter list) at its
// top-level commas, returning each part's range.
func topArgs(mask string, from, to int) [][2]int {
	var out [][2]int
	depth, start := 0, from
	for i := from; i < to; i++ {
		switch mask[i] {
		case '(', '[', '{', '<':
			depth++
		case ')', ']', '}', '>':
			if mask[i] == '>' && i > from && mask[i-1] == '=' {
				continue // an arrow, not a closing angle bracket
			}
			depth--
		case ',':
			if depth == 0 {
				out = append(out, [2]int{start, i})
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(mask[start:to]) != "" {
		out = append(out, [2]int{start, to})
	}
	return out
}

// findEnums lists the enum types declared in the language's sources under
// the roots and the source roots. A source root that does not exist is
// skipped.
func findEnums(in Inputs) (map[string]bool, error) {
	out := map[string]bool{}
	ext := Extensions[in.Lang]
	for _, root := range append(append([]string{}, in.Roots...), in.SourceRoots...) {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if path == root && errors.Is(err, fs.ErrNotExist) {
					return filepath.SkipDir
				}
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if filepath.Ext(path) != ext {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range enumDeclRE.FindAllStringSubmatch(maskSource(string(b)), -1) {
				out[m[1]] = true
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scanning %s for enums: %w", root, err)
		}
	}
	return out, nil
}

// firstLiteral returns the flip of the first literal in src[from:to] at the
// top level of the argument list (literals nested in an inner call are the
// actual value's computation, not the expectation).
func firstLiteral(lang, src, mask string, from, to int) (flip, bool) {
	depth := 0
	for i := from; i < to; i++ {
		c := mask[i]
		switch {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case depth > 0:
		case c == '"' || c == '`' || (c == '\'' && lang == projectconfig.LangTypescript):
			end := strings.IndexByte(mask[i+1:to], c)
			if end < 0 {
				return flip{}, false
			}
			close := i + 1 + end
			start := i
			if i > 0 && (mask[i-1] == '@' || mask[i-1] == '$') {
				start = i - 1
			}
			content := src[i+1 : close]
			return flip{start: start, end: close + 1, to: src[start:i+1] + flipString(content) + string(c)}, true
		case c == '\'': // Java / C# char literal: skip it
			if end := strings.IndexByte(mask[i+1:to], '\''); end >= 0 {
				i += end + 1
			}
		case isIdent(c) && (i == 0 || (!isIdent(mask[i-1]) && mask[i-1] != '.')):
			loc := tokenRE.FindStringIndex(mask[i:to])
			if loc == nil || loc[0] != 0 {
				continue
			}
			tok := mask[i : i+loc[1]]
			switch {
			case tok == "true":
				return flip{start: i, end: i + 4, to: "false"}, true
			case tok == "false":
				return flip{start: i, end: i + 5, to: "true"}, true
			case numberRE.MatchString(tok):
				return flip{start: i, end: i + len(tok), to: flipNumber(tok)}, true
			}
			i += loc[1] - 1
		}
	}
	return flip{}, false
}

// flipString changes a string expectation so neither equality nor
// containment can still hold.
func flipString(s string) string {
	if s == "" {
		return "flipped"
	}
	return s + "-flipped"
}

// flipNumber adds one to the integer part, keeping the decimals and the
// type suffix: "100.00" -> "101.00", "5" -> "6", "0.10m" -> "1.10m".
func flipNumber(tok string) string {
	suffix := ""
	if last := tok[len(tok)-1]; last < '0' || last > '9' {
		suffix = string(last)
		tok = tok[:len(tok)-1]
	}
	intPart, frac := tok, ""
	if dot := strings.IndexByte(tok, '.'); dot >= 0 {
		intPart, frac = tok[:dot], tok[dot:]
	}
	n, err := strconv.ParseUint(intPart, 10, 63)
	if err != nil {
		return "1" + tok + suffix
	}
	return strconv.FormatUint(n+1, 10) + frac + suffix
}

// CheckLive flips each new test's expected value, runs the flipped tests of
// each file in one batch and restores the file. A runner error stops the
// check (the file is restored first).
func CheckLive(ctx context.Context, in Inputs, run TestRunner) ([]LiveResult, error) {
	tests, err := locate(in)
	if err != nil {
		return nil, err
	}
	enums, err := findEnums(in)
	if err != nil {
		return nil, err
	}
	type planned struct {
		idx  int
		name string
		f    flip
	}
	byFile := map[string][]planned{}
	srcs := map[string]string{}
	var files []string
	seen := map[string]bool{}
	var out []LiveResult
	for _, l := range tests {
		if seen[l.name] {
			continue // a parameterised TS test: one run covers its cases
		}
		seen[l.name] = true
		f, ok := planFlip(in.Lang, l.src, l.test, enums)
		if !ok {
			out = append(out, LiveResult{Test: l.name, File: l.file, Liveness: Unflippable})
			continue
		}
		from, to := f.describe(l.src)
		if _, ok := byFile[l.file]; !ok {
			files = append(files, l.file)
			srcs[l.file] = l.src
		}
		byFile[l.file] = append(byFile[l.file], planned{idx: len(out), name: l.name, f: f})
		out = append(out, LiveResult{Test: l.name, File: l.file, From: from, To: to})
	}
	for _, file := range files {
		ps := byFile[file]
		flips := make([]flip, len(ps))
		names := make([]string, len(ps))
		for i, p := range ps {
			flips[i], names[i] = p.f, p.name
		}
		failed, err := runFlipped(ctx, in.Lang, file, srcs[file], flips, names, run)
		if err != nil {
			return nil, fmt.Errorf("running %s with their expected values flipped: %w", strings.Join(names, ", "), err)
		}
		for _, p := range ps {
			if failed[p.name] {
				out[p.idx].Liveness = Live
			} else {
				out[p.idx].Liveness = NotLive
			}
		}
	}
	return out, nil
}

// applyFlips returns src with every flip applied (the flips lie in distinct
// test bodies, so they never overlap).
func applyFlips(src string, flips []flip) string {
	sorted := append([]flip{}, flips...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].start > sorted[j].start })
	for _, f := range sorted {
		src = src[:f.start] + f.to + src[f.end:]
	}
	return src
}

// writeFile is the file writer runFlipped uses; tests swap it to make a
// restore fail.
var writeFile = os.WriteFile

// runFlipped writes the flipped source, runs its tests in one batch and
// always restores the original file. The restore is registered before the flipped write, so a
// partial write is undone too. A restore failure is never dropped: it is
// joined with the run's own error, and on a panic in the runner the file is
// restored first and the panic re-raised with the restore error included.
func runFlipped(ctx context.Context, lang, file, src string, flips []flip, names []string, run TestRunner) (failed map[string]bool, err error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	perm := info.Mode().Perm()
	restore := func() error {
		if rerr := writeFile(file, []byte(src), perm); rerr != nil {
			return fmt.Errorf("restoring %s: %w", file, rerr)
		}
		return nil
	}
	defer func() {
		if p := recover(); p != nil {
			if rerr := restore(); rerr != nil {
				panic(fmt.Sprintf("%v (and %v)", p, rerr))
			}
			panic(p)
		}
		if rerr := restore(); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	if err := writeFile(file, []byte(applyFlips(src, flips)), perm); err != nil {
		return nil, err
	}
	return run.RunTests(ctx, lang, names)
}

// CtxKeyNotLiveTests holds the comma-separated tests that still passed with
// their expected value flipped (empty after a pass), for a retry dispatch.
const CtxKeyNotLiveTests = "not-live-tests"

// LivenessNode is the `check-tests-live` service task: it fails (Outcome.Err
// naming each test) when a new test still passes with its expected value
// flipped.
func LivenessNode(resolve Resolver, run TestRunner, out io.Writer) statemachine.NodeFn {
	return func(ctx *statemachine.Context) statemachine.Outcome {
		in, err := resolve(ctx)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("check-tests-live: %w", err)}
		}
		results, err := CheckLive(context.Background(), in, run)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("check-tests-live: %w", err)}
		}
		var dead, deadLines, skipped []string
		live := 0
		for _, r := range results {
			switch r.Liveness {
			case Live:
				live++
			case NotLive:
				dead = append(dead, r.Test)
				deadLines = append(deadLines, fmt.Sprintf("  - %s (%s): still passes with %s changed to %s", r.Test, r.File, r.From, r.To))
			case Unflippable:
				skipped = append(skipped, r.Test)
			}
		}
		if out != nil {
			fmt.Fprintf(out, "Liveness check: %d of %d new test(s) fail with their expected value flipped.\n", live, len(results))
			if len(skipped) > 0 {
				fmt.Fprintf(out, "Liveness check: no expected value to flip, not checked: %s\n", strings.Join(skipped, ", "))
			}
		}
		ctx.Set(CtxKeyNotLiveTests, strings.Join(dead, ","))
		if len(dead) > 0 {
			return statemachine.Outcome{Err: fmt.Errorf("check-tests-live: %d new test(s) pass whatever they expect; make each assert the value the system produces:\n%s",
				len(dead), strings.Join(deadLines, "\n"))}
		}
		return statemachine.Outcome{}
	}
}
