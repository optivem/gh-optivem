package testcheck

// Weak-assertion check (optivem/gh-optivem#287, delta C8 of optivem/gh-optivem#301).
//
// A test that asserts nothing, or only that a call succeeded, passes for any
// behaviour. In characterize that matters most: a characterization test must
// pass against the existing code, so right red cannot catch a weak one. This
// static check reads each new acceptance test's body and fails when it has no
// assertion on an outcome, or only asserts success / no error.
//
// Recognised assertion styles:
//   - the gh-optivem DSL: `.then().shouldSucceed()` is success only; an outcome
//     is a then-step such as `.hasStatus(..)`, `.shouldFail()`,
//     `.errorMessage(..)`, or any then-step that takes an argument;
//   - JUnit / AssertJ / Hamcrest (`assertEquals`, `assertThat(x).isEqualTo`),
//     xUnit / NUnit / FluentAssertions (`Assert.Equal`, `x.Should().Be`), and
//     Jest / Playwright (`expect(x).toBe`).
// Success-only forms: shouldSucceed, assertDoesNotThrow, doesNotThrowAnyException,
// Assert.DoesNotThrow, Should().NotThrow(), expect(..).not.toThrow(), and the
// not-null / defined checks.

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// Strength is how strongly a test asserts.
type Strength int

const (
	// NoAssertion: the test asserts nothing.
	NoAssertion Strength = iota
	// SuccessOnly: the test only asserts that a call succeeded / threw nothing.
	SuccessOnly
	// Outcome: the test asserts an outcome.
	Outcome
)

func (s Strength) String() string {
	switch s {
	case NoAssertion:
		return "no assertion on an outcome"
	case SuccessOnly:
		return "only asserts success / no error"
	}
	return "asserts an outcome"
}

// successOnlyNames are assertions that hold for any behaviour that does not
// error.
var successOnlyNames = map[string]bool{
	"shouldSucceed": true, "ShouldSucceed": true,
	"assertDoesNotThrow": true, "doesNotThrowAnyException": true, "assertThatNoException": true,
	"assertNotNull": true, "isNotNull": true,
	"DoesNotThrow": true, "DoesNotThrowAsync": true, "NotNull": true,
	"NotThrow": true, "NotThrowAsync": true, "NotThrowAfter": true, "NotBeNull": true,
	"toBeDefined": true,
}

// notMatchers are Jest matchers that are success only when negated
// (`expect(x).not.toThrow()`).
var notMatchers = map[string]bool{
	"toThrow": true, "toThrowError": true, "toBeNull": true, "toBeUndefined": true,
}

// entryNames start an assertion chain but assert nothing themselves.
var entryNames = map[string]bool{
	"expect": true, "Should": true, "assertThat": true, "assertThatCode": true, "That": true,
	"then": true, "Then": true, "and": true, "And": true,
}

var outcomeRE = regexp.MustCompile(`^(assert[A-Z]|verify|Verify|expect[A-Z]|to[A-Z]|is$|is[A-Z]|Is[A-Z]|has[A-Z]|Has[A-Z]|should[A-Z]|Should[A-Z]|contains|Contains|Be$|Be[A-Z]|NotBe|Equal|Have|Contain|Match|Throw|errorMessage|ErrorMessage|fieldErrorMessage|FieldErrorMessage)`)

// classify returns how a single call asserts: Outcome, SuccessOnly, or
// NoAssertion when it is not an assertion.
func classify(c call) Strength {
	if successOnlyNames[c.name] || (c.receiver == "not" && notMatchers[c.name]) {
		return SuccessOnly
	}
	if entryNames[c.name] {
		return NoAssertion
	}
	if c.receiver == "Assert" || outcomeRE.MatchString(c.name) {
		return Outcome
	}
	if c.afterThen && c.hasArgs {
		return Outcome // a DSL then-step that checks a value
	}
	return NoAssertion
}

// assertionCalls returns the calls of a test body with their strength.
func assertionCalls(mask string, t TestCase) ([]call, []Strength) {
	cs := calls(mask, t.BodyStart, t.BodyEnd)
	st := make([]Strength, len(cs))
	for i, c := range cs {
		st[i] = classify(c)
	}
	return cs, st
}

// Classify returns how strongly the test asserts: Outcome when any call
// asserts an outcome, else SuccessOnly when one asserts success, else
// NoAssertion.
func Classify(src string, t TestCase) Strength {
	_, st := assertionCalls(maskSource(src), t)
	best := NoAssertion
	for _, s := range st {
		if s > best {
			best = s
		}
	}
	return best
}

// Inputs names the tests to check and where they live.
type Inputs struct {
	// Lang is the system-test language (projectconfig.LangJava, LangDotnet,
	// LangTypescript).
	Lang string
	// Roots are the acceptance-test directories (absolute paths).
	Roots []string
	// Names are the new tests (the acceptance-test writer's test-names).
	Names []string
	// SourceRoots are more directories the liveness check scans for enum
	// declarations (the DSL); one that does not exist is skipped.
	SourceRoots []string
}

// located is one wanted test found on disk.
type located struct {
	name string
	file string
	src  string
	test TestCase
}

// locate finds every wanted test under the roots. A wanted name that is not
// found is an error: the writer reported a test that is not there.
func locate(in Inputs) ([]located, error) {
	ext, ok := Extensions[in.Lang]
	if !ok {
		return nil, fmt.Errorf("unsupported system-test language %q (want java, dotnet or typescript)", in.Lang)
	}
	if len(in.Names) == 0 {
		return nil, fmt.Errorf("no test names to check (test-names is empty)")
	}
	want := map[string]bool{}
	for _, n := range in.Names {
		want[n] = true
	}
	var out []located
	found := map[string]bool{}
	for _, root := range in.Roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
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
			src := string(b)
			for _, t := range FindTests(in.Lang, src) {
				name, ok := t.matches(want)
				if !ok {
					continue
				}
				found[name] = true
				out = append(out, located{name: name, file: path, src: src, test: t})
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scanning %s: %w", root, err)
		}
	}
	var missing []string
	for _, n := range in.Names {
		if !found[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("test(s) not found under %s: %s", strings.Join(in.Roots, ", "), strings.Join(missing, ", "))
	}
	return out, nil
}

// Finding is a weak test.
type Finding struct {
	Test     string
	File     string
	Strength Strength
}

func (f Finding) String() string {
	return fmt.Sprintf("%s (%s): %s", f.Test, f.File, f.Strength)
}

// CheckWeakAssertions returns every new test that has no assertion on an
// outcome or only asserts success, sorted by test name. A parameterised
// TypeScript test with several cases reports once.
func CheckWeakAssertions(in Inputs) ([]Finding, error) {
	tests, err := locate(in)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Finding
	for _, l := range tests {
		s := Classify(l.src, l.test)
		if s == Outcome || seen[l.name] {
			continue
		}
		seen[l.name] = true
		out = append(out, Finding{Test: l.name, File: l.file, Strength: s})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Test < out[j].Test })
	return out, nil
}

// Resolver builds a check's Inputs from the live context (the language and
// roots from the project config, the names from `test-names`).
type Resolver func(ctx *statemachine.Context) (Inputs, error)

// CtxKeyWeakAssertionTests holds the comma-separated weak tests after a
// failed check (empty after a pass), for a retry dispatch to name them.
const CtxKeyWeakAssertionTests = "weak-assertion-tests"

// WeakAssertionsNode is the `check-weak-assertions` service task: it fails
// (Outcome.Err naming each test) when a new acceptance test is weak.
func WeakAssertionsNode(resolve Resolver, out io.Writer) statemachine.NodeFn {
	return func(ctx *statemachine.Context) statemachine.Outcome {
		in, err := resolve(ctx)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("check-weak-assertions: %w", err)}
		}
		findings, err := CheckWeakAssertions(in)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("check-weak-assertions: %w", err)}
		}
		if len(findings) == 0 {
			ctx.Set(CtxKeyWeakAssertionTests, "")
			if out != nil {
				fmt.Fprintf(out, "Assertion check: all %d new test(s) assert an outcome.\n", len(in.Names))
			}
			return statemachine.Outcome{}
		}
		names := make([]string, len(findings))
		lines := make([]string, len(findings))
		for i, f := range findings {
			names[i] = f.Test
			lines[i] = "  - " + f.String()
		}
		ctx.Set(CtxKeyWeakAssertionTests, strings.Join(names, ","))
		return statemachine.Outcome{Err: fmt.Errorf("check-weak-assertions: %d new acceptance test(s) pass for any behaviour; assert the outcome the use case produces:\n%s",
			len(findings), strings.Join(lines, "\n"))}
	}
}
