package testcheck

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

const javaSrc = `package acceptance;

class PlaceOrderTest extends BaseAcceptanceTest {
    @TestTemplate
    void strongTest() {
        scenario
                .when().placeOrder().withQuantity(5)
                .then().shouldSucceed()
                .and().order()
                    .hasBasePrice("100.00");
    }

    @TestTemplate
    void noAssertionTest() {
        // .then().order().hasBasePrice("1.00") is only a comment
        scenario.when().placeOrder().withSku("assertEquals(1, 2)");
    }

    @TestTemplate
    void successOnlyTest() {
        scenario
                .when().placeOrder()
                .then().shouldSucceed();
    }

    @Test
    void plainStrongTest() {
        assertEquals(5, compute());
    }

    @Test
    void plainSuccessOnlyTest() {
        assertDoesNotThrow(() -> compute());
    }

    @TestTemplate
    void negativeTest() {
        scenario.when().placeOrder().withQuantity("x")
                .then().shouldFail().errorMessage("bad { quantity");
    }
}
`

const dotnetSrc = `namespace SystemTests;

public class PlaceOrderTest : BaseAcceptanceTest
{
    [Theory]
    public async Task StrongTest(Channel channel)
    {
        await Scenario(channel)
            .When().PlaceOrder().WithQuantity(5)
            .Then().ShouldSucceed()
            .And().Order()
            .HasBasePrice(100.00m);
    }

    [Theory]
    public async Task NoAssertionTest(Channel channel)
    {
        await Scenario(channel).When().PlaceOrder();
    }

    [Theory]
    public async Task SuccessOnlyTest(Channel channel)
    {
        await Scenario(channel)
            .When().PlaceOrder()
            .Then().ShouldSucceed();
    }

    [Fact]
    public void FluentStrongTest()
    {
        Compute().Should().Be(5);
    }

    [Fact]
    public void FluentSuccessOnlyTest()
    {
        var act = () => Compute();
        act.Should().NotThrow();
    }

    [Fact]
    public void XunitStrongTest()
    {
        Assert.Equal(@"a""b", Compute());
    }
}
`

const tsSrc = `import { test, forChannels, ChannelType } from './base/fixtures.js';

forChannels(ChannelType.UI, ChannelType.API)(() => {
    test('strongTest', criteria('UC-001.1'), async ({ scenario }) => {
        await scenario.when().placeOrder().withQuantity(5)
            .then().shouldSucceed().and().order().hasBasePrice('100.00');
    });

    test('noAssertionTest', async ({ scenario }) => {
        await scenario.when().placeOrder();
    });

    test('successOnlyTest', async ({ scenario }) => {
        await scenario.when().placeOrder().then().shouldSucceed();
    });

    test.eachAlsoFirstRow(['3.5', 'lala'])(
        'paramStrongTest_$qty',
        criteria('UC-001.8'),
        async ({ scenario, qty }) => {
            await scenario.when().placeOrder().withQuantity(qty)
                .then().shouldFail().fieldErrorMessage('quantity', 'Quantity must be an integer');
        },
    );

    test('jestStrongTest', async () => {
        expect(compute()).toBe(5);
    });

    test('jestSuccessOnlyTest', async () => {
        expect(() => compute()).not.toThrow();
    });
});
`

func TestClassify(t *testing.T) {
	cases := []struct {
		lang, src string
		want      map[string]Strength
	}{
		{projectconfig.LangJava, javaSrc, map[string]Strength{
			"strongTest": Outcome, "noAssertionTest": NoAssertion, "successOnlyTest": SuccessOnly,
			"plainStrongTest": Outcome, "plainSuccessOnlyTest": SuccessOnly, "negativeTest": Outcome,
		}},
		{projectconfig.LangDotnet, dotnetSrc, map[string]Strength{
			"StrongTest": Outcome, "NoAssertionTest": NoAssertion, "SuccessOnlyTest": SuccessOnly,
			"FluentStrongTest": Outcome, "FluentSuccessOnlyTest": SuccessOnly, "XunitStrongTest": Outcome,
		}},
		{projectconfig.LangTypescript, tsSrc, map[string]Strength{
			"strongTest": Outcome, "noAssertionTest": NoAssertion, "successOnlyTest": SuccessOnly,
			"paramStrongTest_$qty": Outcome, "jestStrongTest": Outcome, "jestSuccessOnlyTest": SuccessOnly,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			tests := FindTests(tc.lang, tc.src)
			got := map[string]Strength{}
			for _, tt := range tests {
				got[tt.Name] = Classify(tc.src, tt)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("found %d tests %v, want %d", len(got), got, len(tc.want))
			}
			for name, want := range tc.want {
				if s, ok := got[name]; !ok || s != want {
					t.Errorf("%s: got %v (found=%v), want %v", name, s, ok, want)
				}
			}
		})
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCheckWeakAssertions(t *testing.T) {
	dir := writeTree(t, map[string]string{"acceptance/PlaceOrderTest.java": javaSrc})
	got, err := CheckWeakAssertions(Inputs{
		Lang:  projectconfig.LangJava,
		Roots: []string{dir},
		Names: []string{"strongTest", "noAssertionTest", "successOnlyTest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Test != "noAssertionTest" || got[0].Strength != NoAssertion ||
		got[1].Test != "successOnlyTest" || got[1].Strength != SuccessOnly {
		t.Fatalf("got %v", got)
	}
}

func TestCheckWeakAssertionsTypescriptParamName(t *testing.T) {
	dir := writeTree(t, map[string]string{"place-order.spec.ts": tsSrc})
	got, err := CheckWeakAssertions(Inputs{
		Lang: projectconfig.LangTypescript, Roots: []string{dir}, Names: []string{"paramStrongTest"},
	})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestCheckWeakAssertionsErrors(t *testing.T) {
	dir := writeTree(t, map[string]string{"A.java": javaSrc})
	if _, err := CheckWeakAssertions(Inputs{Lang: projectconfig.LangJava, Roots: []string{dir}, Names: []string{"missingTest"}}); err == nil || !strings.Contains(err.Error(), "missingTest") {
		t.Fatalf("missing test: err = %v", err)
	}
	if _, err := CheckWeakAssertions(Inputs{Lang: "cobol", Roots: []string{dir}, Names: []string{"x"}}); err == nil {
		t.Fatal("unsupported language: want an error")
	}
	if _, err := CheckWeakAssertions(Inputs{Lang: projectconfig.LangJava, Roots: []string{dir}}); err == nil {
		t.Fatal("no names: want an error")
	}
}

func TestWeakAssertionsNode(t *testing.T) {
	dir := writeTree(t, map[string]string{"PlaceOrderTest.cs": dotnetSrc})
	resolve := func(names ...string) Resolver {
		return func(*statemachine.Context) (Inputs, error) {
			return Inputs{Lang: projectconfig.LangDotnet, Roots: []string{dir}, Names: names}, nil
		}
	}

	var out bytes.Buffer
	ctx := statemachine.NewContext()
	if o := WeakAssertionsNode(resolve("StrongTest"), &out)(ctx); o.Err != nil {
		t.Fatalf("strong test: %v", o.Err)
	}
	if !strings.Contains(out.String(), "assert an outcome") {
		t.Errorf("pass output = %q", out.String())
	}

	o := WeakAssertionsNode(resolve("StrongTest", "NoAssertionTest", "SuccessOnlyTest"), nil)(ctx)
	if o.Err == nil {
		t.Fatal("weak tests: want an error")
	}
	for _, want := range []string{"NoAssertionTest", "no assertion on an outcome", "SuccessOnlyTest", "only asserts success"} {
		if !strings.Contains(o.Err.Error(), want) {
			t.Errorf("error %q lacks %q", o.Err, want)
		}
	}
	if strings.Contains(o.Err.Error(), "StrongTest (") {
		t.Errorf("error names the strong test: %q", o.Err)
	}
	if got := ctx.GetString(CtxKeyWeakAssertionTests); got != "NoAssertionTest,SuccessOnlyTest" {
		t.Errorf("%s = %q", CtxKeyWeakAssertionTests, got)
	}
}
