package testcheck

// Liveness check (optivem/gh-optivem#310, delta C8 of optivem/gh-optivem#301).
//
// A characterization test must pass against the existing code, so right red
// cannot show it checks anything. After a use case's tests pass, this check
// takes each new test, changes the expected value it asserts (the first
// literal argument of its first outcome assertion: a string, a number or a
// boolean), runs that test alone and restores the file. The run must fail;
// a test that still passes checks nothing and fails the gate.
//
// Running a test is behind TestRunner, so the check itself needs no
// toolchain: the flow wires a runner that calls `gh optivem system-test run`
// with the WIP gate lifted; unit tests fake it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestRunner runs one acceptance test by name. passed is the test's verdict;
// err means the run could not happen at all (no verdict).
type TestRunner interface {
	RunTest(ctx context.Context, lang, name string) (passed bool, err error)
}

// Liveness is the result for one test.
type Liveness int

const (
	// Live: the flipped test failed.
	Live Liveness = iota
	// NotLive: the flipped test still passed.
	NotLive
	// Unflippable: no literal expected value to flip (an enum, a parameter,
	// or an assertion without arguments); the test is not run.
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

// flip is one planned change of an expected value.
type flip struct {
	start, end int
	to         string
}

var (
	numberRE = regexp.MustCompile(`^-?\d+(\.\d+)?[mMdDfFlL]?$`)
	tokenRE  = regexp.MustCompile(`[A-Za-z_$][\w$]*|\d+(?:\.\d+)?[mMdDfFlL]?`)
)

// planFlip finds the expected value to flip in a test: the first literal
// argument of the first outcome assertion that has one.
func planFlip(lang, src string, t TestCase) (flip, bool) {
	mask := maskSource(src)
	cs, st := assertionCalls(mask, t)
	for i, c := range cs {
		if st[i] != Outcome || c.close < 0 || !c.hasArgs {
			continue
		}
		if f, ok := firstLiteral(lang, src, mask, c.open+1, c.close); ok {
			return f, true
		}
	}
	return flip{}, false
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

// CheckLive flips each new test's expected value, runs it and restores the
// file. Each test is flipped from the original source, one at a time. A
// runner error stops the check (the file is restored first).
func CheckLive(ctx context.Context, in Inputs, run TestRunner) ([]LiveResult, error) {
	tests, err := locate(in)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []LiveResult
	for _, l := range tests {
		if seen[l.name] {
			continue // a parameterised TS test: one run covers its cases
		}
		seen[l.name] = true
		f, ok := planFlip(in.Lang, l.src, l.test)
		if !ok {
			out = append(out, LiveResult{Test: l.name, File: l.file, Liveness: Unflippable})
			continue
		}
		res := LiveResult{Test: l.name, File: l.file, From: l.src[f.start:f.end], To: f.to}
		passed, err := runFlipped(ctx, in.Lang, l, f, run)
		if err != nil {
			return nil, fmt.Errorf("running %s with its expected value flipped: %w", l.name, err)
		}
		if passed {
			res.Liveness = NotLive
		} else {
			res.Liveness = Live
		}
		out = append(out, res)
	}
	return out, nil
}

// writeFile is the file writer runFlipped uses; tests swap it to make a
// restore fail.
var writeFile = os.WriteFile

// runFlipped writes the flipped source, runs the test and always restores
// the original file. The restore is registered before the flipped write, so a
// partial write is undone too. A restore failure is never dropped: it is
// joined with the run's own error, and on a panic in the runner the file is
// restored first and the panic re-raised with the restore error included.
func runFlipped(ctx context.Context, lang string, l located, f flip, run TestRunner) (passed bool, err error) {
	info, err := os.Stat(l.file)
	if err != nil {
		return false, err
	}
	perm := info.Mode().Perm()
	restore := func() error {
		if rerr := writeFile(l.file, []byte(l.src), perm); rerr != nil {
			return fmt.Errorf("restoring %s: %w", l.file, rerr)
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
	flipped := l.src[:f.start] + f.to + l.src[f.end:]
	if err := writeFile(l.file, []byte(flipped), perm); err != nil {
		return false, err
	}
	return run.RunTest(ctx, lang, l.name)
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
				fmt.Fprintf(out, "Liveness check: no literal expected value to flip, not checked: %s\n", strings.Join(skipped, ", "))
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
