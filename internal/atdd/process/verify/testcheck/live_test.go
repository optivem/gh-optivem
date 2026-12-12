package testcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// fakeRunner stands in for `gh optivem system-test run`: each test's verdict
// is computed from the file content at run time, so it sees the flip. ran
// records each batch, its names comma-joined.
type fakeRunner struct {
	file    string
	verdict map[string]func(src string) bool
	err     error
	ran     []string
}

func (f *fakeRunner) RunTests(_ context.Context, _ string, names []string) (map[string]bool, error) {
	f.ran = append(f.ran, strings.Join(names, ","))
	if f.err != nil {
		return nil, f.err
	}
	b, err := os.ReadFile(f.file)
	if err != nil {
		return nil, err
	}
	failed := map[string]bool{}
	for _, n := range names {
		if !f.verdict[n](string(b)) {
			failed[n] = true
		}
	}
	return failed, nil
}

const liveJava = `class PlaceOrderTest {
    @TestTemplate
    void liveTest() {
        scenario.when().placeOrder().withQuantity(5)
                .then().shouldSucceed().and().order().hasBasePrice("100.00");
    }

    @TestTemplate
    void passesWhateverTest() {
        scenario.when().placeOrder()
                .then().shouldSucceed().and().order().hasStatus("PLACED");
    }

    @TestTemplate
    void enumTest() {
        scenario.when().placeOrder()
                .then().shouldSucceed().and().order().hasStatus(OrderStatus.PLACED);
    }
}
`

// optivem/gh-optivem#336: parameterised and enum expectations are flipped
// and checked; the flipped tests of a file run in one batch.
func TestCheckLiveParameterisedAndEnum(t *testing.T) {
	const src = `class PlaceOrderTest {
    @ParameterizedTest
    @CsvSource({"5, 100.00", "2, 40.00"})
    void paramTest(int quantity, String expectedTotal) {
        scenario.when().placeOrder().withQuantity(quantity)
                .then().order().hasTotal(expectedTotal);
    }

    @Test
    void enumTest() {
        scenario.when().placeOrder()
                .then().order().hasStatus(OrderStatus.PLACED);
    }

    @Test
    void constantTest() {
        scenario.when().placeOrder()
                .then().order().hasStatus(Statuses.PLACED);
    }
}
`
	dir := writeTree(t, map[string]string{"PlaceOrderTest.java": src})
	dsl := writeTree(t, map[string]string{"OrderStatus.java": "public enum OrderStatus { PLACED, CANCELLED }\n"})
	file := filepath.Join(dir, "PlaceOrderTest.java")
	run := &fakeRunner{file: file, verdict: map[string]func(string) bool{
		"paramTest": func(src string) bool { return !strings.Contains(src, `expectedTotal += "-flipped";`) },
		"enumTest":  func(src string) bool { return strings.Contains(src, "hasStatus(OrderStatus.PLACED)") },
	}}
	got, err := CheckLive(context.Background(), Inputs{
		Lang: projectconfig.LangJava, Roots: []string{dir}, SourceRoots: []string{dsl, filepath.Join(dsl, "missing")},
		Names: []string{"paramTest", "enumTest", "constantTest"},
	}, run)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Liveness{"paramTest": Live, "enumTest": Live, "constantTest": Unflippable}
	for _, r := range got {
		if r.Liveness != want[r.Test] {
			t.Errorf("%s: got %v (%s -> %s), want %v", r.Test, r.Liveness, r.From, r.To, want[r.Test])
		}
	}
	if len(run.ran) != 1 || run.ran[0] != "paramTest,enumTest" {
		t.Errorf("ran %v, want one batch of the two flippable tests", run.ran)
	}
	if b, _ := os.ReadFile(file); string(b) != src {
		t.Error("the test file was not restored")
	}
}

// optivem/gh-optivem#336: the parameter and enum flips per language.
func TestPlanFlipParamsAndEnums(t *testing.T) {
	enums := map[string]bool{"OrderStatus": true}
	cases := []struct {
		lang, src, name, want string
	}{
		{projectconfig.LangJava, "class T {\n @ParameterizedTest\n @ValueSource(ints = {1, 2})\n void qtyTest(final int q, int expected) { scenario.then().order().hasQuantity(expected); }\n}", "qtyTest", "expected += 1;"},
		{projectconfig.LangJava, "class T {\n @ParameterizedTest\n void okTest(boolean expected) { scenario.then().order().isValid(expected); }\n}", "okTest", "expected = !expected;"},
		{projectconfig.LangJava, "class T {\n @ParameterizedTest\n void amountTest(BigDecimal expected) { scenario.then().order().hasTotal(expected); }\n}", "amountTest", "expected = expected.add(java.math.BigDecimal.ONE);"},
		{projectconfig.LangJava, "class T {\n @ParameterizedTest\n @EnumSource(OrderStatus.class)\n void statusTest(OrderStatus status) { scenario.then().order().hasStatus(status); }\n}", "statusTest", "status = OrderStatus.values()[(status.ordinal() + 1) % OrderStatus.values().length];"},
		{projectconfig.LangJava, "class T {\n @Test\n void enumTest() { scenario.then().order().hasStatus(OrderStatus.PLACED); }\n}", "enumTest", "OrderStatus.values()[(OrderStatus.PLACED.ordinal() + 1) % OrderStatus.values().length]"},
		{projectconfig.LangDotnet, "class T {\n [Theory]\n [InlineData(\"5\", \"100.00\")]\n public async Task TotalTest(string qty, string expected) { await scenario.Then().Order().HasTotal(expected); }\n}", "TotalTest", "expected += \"-flipped\";"},
		{projectconfig.LangDotnet, "class T {\n [Theory]\n [InlineData(OrderStatus.Placed)]\n public void StatusTest(OrderStatus status) { scenario.Then().Order().HasStatus(status); }\n}", "StatusTest", "status = (OrderStatus)((int)status + 1);"},
		{projectconfig.LangDotnet, "class T {\n [Fact]\n public void EnumTest() { scenario.Then().Order().HasStatus(OrderStatus.Placed); }\n}", "EnumTest", "((OrderStatus)((int)OrderStatus.Placed + 1))"},
		{projectconfig.LangTypescript, "test.each([[5, '100.00']])('totalTest', async (qty, expected) => { await scenario.then().order().hasTotal(expected); });", "totalTest", "expected = (typeof expected === 'string' ? expected + '-flipped' : typeof expected === 'number' ? expected + 1 : typeof expected === 'boolean' ? !expected : 'flipped') as any;"},
		{projectconfig.LangTypescript, "test.each([{ qty: 5, total: '100.00' }])('objTest', async ({ qty, total: expected }) => { await scenario.then().order().hasTotal(expected); });", "objTest", "expected = (typeof expected === 'string'"},
		{projectconfig.LangTypescript, "test('enumTest', async () => { expect(order.status).toBe(OrderStatus.Placed); });", "enumTest", "((OrderStatus.Placed as any) + 1)"},
	}
	for _, tc := range cases {
		t.Run(tc.lang+"/"+tc.name, func(t *testing.T) {
			var test *TestCase
			for _, c := range FindTests(tc.lang, tc.src) {
				if c.Name == tc.name {
					c := c
					test = &c
				}
			}
			if test == nil {
				t.Fatalf("test %s not found", tc.name)
			}
			f, ok := planFlip(tc.lang, tc.src, *test, enums)
			if !ok {
				t.Fatal("no flip planned")
			}
			if !strings.Contains(f.to, tc.want) {
				t.Errorf("flip to %q, want it to contain %q", f.to, tc.want)
			}
		})
	}
	// A final Java parameter, or an unknown type, cannot be flipped.
	for _, src := range []string{
		"class T {\n @ParameterizedTest\n void finalTest(final String expected) { scenario.then().order().hasTotal(expected); }\n}",
		"class T {\n @ParameterizedTest\n void moneyTest(Money expected) { scenario.then().order().hasTotal(expected); }\n}",
	} {
		for _, c := range FindTests(projectconfig.LangJava, src) {
			if f, ok := planFlip(projectconfig.LangJava, src, c, enums); ok {
				t.Errorf("%s: planned flip %+v", c.Name, f)
			}
		}
	}
}

func TestCheckLive(t *testing.T) {
	dir := writeTree(t, map[string]string{"PlaceOrderTest.java": liveJava})
	file := filepath.Join(dir, "PlaceOrderTest.java")
	run := &fakeRunner{file: file, verdict: map[string]func(string) bool{
		// The system computes 100.00: the test passes only while it expects that.
		"liveTest": func(src string) bool { return strings.Contains(src, `hasBasePrice("100.00")`) },
		// A broken assertion that passes whatever it expects.
		"passesWhateverTest": func(string) bool { return true },
	}}
	got, err := CheckLive(context.Background(), Inputs{
		Lang: projectconfig.LangJava, Roots: []string{dir},
		Names: []string{"liveTest", "passesWhateverTest", "enumTest"},
	}, run)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Liveness{"liveTest": Live, "passesWhateverTest": NotLive, "enumTest": Unflippable}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for _, r := range got {
		if r.Liveness != want[r.Test] {
			t.Errorf("%s: got %v, want %v", r.Test, r.Liveness, want[r.Test])
		}
	}
	if got[0].From != `"100.00"` || got[0].To != `"100.00-flipped"` {
		t.Errorf("liveTest flip = %s -> %s", got[0].From, got[0].To)
	}
	if len(run.ran) != 1 || run.ran[0] != "liveTest,passesWhateverTest" {
		t.Errorf("ran %v, want one batch (the unflippable test not in it)", run.ran)
	}
	if b, _ := os.ReadFile(file); string(b) != liveJava {
		t.Error("the test file was not restored")
	}
}

func TestCheckLiveRunnerErrorRestoresFile(t *testing.T) {
	dir := writeTree(t, map[string]string{"PlaceOrderTest.java": liveJava})
	file := filepath.Join(dir, "PlaceOrderTest.java")
	run := &fakeRunner{file: file, err: errors.New("runner did not start")}
	_, err := CheckLive(context.Background(), Inputs{Lang: projectconfig.LangJava, Roots: []string{dir}, Names: []string{"liveTest"}}, run)
	if err == nil || !strings.Contains(err.Error(), "liveTest") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != liveJava {
		t.Error("the test file was not restored")
	}
}

func TestPlanFlipPerLanguage(t *testing.T) {
	cases := []struct {
		lang, src, name, from, to string
	}{
		{projectconfig.LangJava, javaSrc, "strongTest", `"100.00"`, `"100.00-flipped"`},
		{projectconfig.LangJava, javaSrc, "plainStrongTest", `5`, `6`},
		{projectconfig.LangJava, javaSrc, "negativeTest", `"bad { quantity"`, `"bad { quantity-flipped"`},
		{projectconfig.LangDotnet, dotnetSrc, "StrongTest", `100.00m`, `101.00m`},
		{projectconfig.LangDotnet, dotnetSrc, "FluentStrongTest", `5`, `6`},
		{projectconfig.LangDotnet, dotnetSrc, "XunitStrongTest", `@"a""b"`, `@"a""b-flipped"`},
		{projectconfig.LangTypescript, tsSrc, "strongTest", `'100.00'`, `'100.00-flipped'`},
		{projectconfig.LangTypescript, tsSrc, "paramStrongTest_$qty", `'quantity'`, `'quantity-flipped'`},
		{projectconfig.LangTypescript, tsSrc, "jestStrongTest", `5`, `6`},
		{projectconfig.LangTypescript, `test('boolTest', () => { expect(isValid()).toBe(true); });`, "boolTest", `true`, `false`},
	}
	for _, tc := range cases {
		t.Run(tc.lang+"/"+tc.name, func(t *testing.T) {
			var test *TestCase
			for _, c := range FindTests(tc.lang, tc.src) {
				if c.Name == tc.name {
					c := c
					test = &c
				}
			}
			if test == nil {
				t.Fatalf("test %s not found", tc.name)
			}
			f, ok := planFlip(tc.lang, tc.src, *test, nil)
			if !ok {
				t.Fatal("no flip planned")
			}
			if from := tc.src[f.start:f.end]; from != tc.from || f.to != tc.to {
				t.Errorf("flip %s -> %s, want %s -> %s", from, f.to, tc.from, tc.to)
			}
		})
	}
}

func TestPlanFlipNothingToFlip(t *testing.T) {
	for _, name := range []string{"successOnlyTest", "noAssertionTest"} {
		for _, c := range FindTests(projectconfig.LangJava, javaSrc) {
			if c.Name == name {
				if f, ok := planFlip(projectconfig.LangJava, javaSrc, c, nil); ok {
					t.Errorf("%s: planned flip %+v", name, f)
				}
			}
		}
	}
}

func TestFlipNumber(t *testing.T) {
	for in, want := range map[string]string{"5": "6", "100.00": "101.00", "0.10m": "1.10m", "7L": "8L", "99999999999999999999": "199999999999999999999"} {
		if got := flipNumber(in); got != want {
			t.Errorf("flipNumber(%s) = %s, want %s", in, got, want)
		}
	}
	if flipString("") != "flipped" {
		t.Error("empty string must flip to a non-empty one")
	}
}

func TestLivenessNode(t *testing.T) {
	dir := writeTree(t, map[string]string{"place-order.spec.ts": tsSrc})
	file := filepath.Join(dir, "place-order.spec.ts")
	resolve := func(names ...string) Resolver {
		return func(*statemachine.Context) (Inputs, error) {
			return Inputs{Lang: projectconfig.LangTypescript, Roots: []string{dir}, Names: names}, nil
		}
	}
	run := &fakeRunner{file: file, verdict: map[string]func(string) bool{
		"strongTest":     func(src string) bool { return strings.Contains(src, "hasBasePrice('100.00')") },
		"jestStrongTest": func(string) bool { return true },
	}}

	var out bytes.Buffer
	ctx := statemachine.NewContext()
	if o := LivenessNode(resolve("strongTest", "successOnlyTest"), run, &out)(ctx); o.Err != nil {
		t.Fatalf("live test: %v", o.Err)
	}
	if !strings.Contains(out.String(), "1 of 2") || !strings.Contains(out.String(), "not checked: successOnlyTest") {
		t.Errorf("output = %q", out.String())
	}

	o := LivenessNode(resolve("strongTest", "jestStrongTest"), run, nil)(ctx)
	if o.Err == nil || !strings.Contains(o.Err.Error(), "jestStrongTest") || strings.Contains(o.Err.Error(), "  - strongTest") {
		t.Fatalf("err = %v", o.Err)
	}
	if got := ctx.GetString(CtxKeyNotLiveTests); got != "jestStrongTest" {
		t.Errorf("%s = %q", CtxKeyNotLiveTests, got)
	}
}

func TestRunFlippedRestoreFailureIsReported(t *testing.T) {
	dir := writeTree(t, map[string]string{"PlaceOrderTest.java": liveJava})
	file := filepath.Join(dir, "PlaceOrderTest.java")
	orig := writeFile
	t.Cleanup(func() { writeFile = orig })
	writes := 0
	writeFile = func(name string, data []byte, perm os.FileMode) error {
		writes++
		if writes > 1 { // the flipped write succeeds, the restore fails
			return errors.New("disk full")
		}
		return orig(name, data, perm)
	}
	run := &fakeRunner{file: file, err: errors.New("runner did not start")}
	_, err := CheckLive(context.Background(), Inputs{Lang: projectconfig.LangJava, Roots: []string{dir}, Names: []string{"liveTest"}}, run)
	if err == nil || !strings.Contains(err.Error(), "runner did not start") || !strings.Contains(err.Error(), "restoring") || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v, want both the run and the restore error", err)
	}
}

type panicRunner struct{}

func (panicRunner) RunTests(context.Context, string, []string) (map[string]bool, error) {
	panic("runner blew up")
}

func TestRunFlippedPanicRestoresFile(t *testing.T) {
	dir := writeTree(t, map[string]string{"PlaceOrderTest.java": liveJava})
	file := filepath.Join(dir, "PlaceOrderTest.java")
	func() {
		defer func() {
			if p := recover(); p == nil || !strings.Contains(fmt.Sprint(p), "runner blew up") {
				t.Errorf("panic = %v, want the runner's panic re-raised", p)
			}
		}()
		_, _ = CheckLive(context.Background(), Inputs{Lang: projectconfig.LangJava, Roots: []string{dir}, Names: []string{"liveTest"}}, panicRunner{})
	}()
	if b, _ := os.ReadFile(file); string(b) != liveJava {
		t.Error("the test file was not restored after the panic")
	}
}
