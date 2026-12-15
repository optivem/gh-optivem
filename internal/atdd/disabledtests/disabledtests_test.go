package disabledtests

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const javaSrc = `package com.example.acceptance;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.TestTemplate;

class PlaceOrderTest {
    @Tag("UC-001.1")
    @TestTemplate
    @Channel(ChannelType.API)
    void shouldApplyGiftWrapFee() {
        givenAnOrder();
    }

    @Tag("UC-001.2")
    @TestTemplate
    @Disabled("#1420")
    void shouldRejectEmptyOrder() {
        givenAnOrder();
    }

    @TestTemplate
    void shouldKeepOldBehaviour() {
    }
}
`

const csSrc = "namespace Shop.Acceptance;\r\n" +
	"\r\n" +
	"public class PlaceOrderTest : BaseTest\r\n" +
	"{\r\n" +
	"    [Theory]\r\n" +
	"    [ChannelData(ChannelType.API)]\r\n" +
	"    [Trait(\"tag\", \"UC-001.1\")]\r\n" +
	"    public async Task ShouldApplyGiftWrapFee(Channel channel)\r\n" +
	"    {\r\n" +
	"    }\r\n" +
	"\r\n" +
	"    [Fact(Skip = \"#1420\")]\r\n" +
	"    public void ShouldRejectEmptyOrder()\r\n" +
	"    {\r\n" +
	"    }\r\n" +
	"\r\n" +
	"    [Fact(DisplayName = \"keeps\")]\r\n" +
	"    public void ShouldKeepOldBehaviour()\r\n" +
	"    {\r\n" +
	"    }\r\n" +
	"}\r\n"

const tsSrc = `import { test, forChannels, ChannelType } from './base/fixtures.js';

forChannels(ChannelType.API)(() => {
    test('shouldApplyGiftWrapFee', criteria('UC-001.1'), async ({ scenario }) => {
        await scenario.given();
    });

    test('shouldRejectEmptyOrder', async ({ scenario }) => {
        test.skip(true, '#1420');
        await scenario.given();
    });

    test(
        'shouldKeepOldBehaviour',
        criteria('UC-001.3'),
        async ({ scenario }) => {
            await scenario.given();
        },
    );
});
`

func TestReason(t *testing.T) {
	for in, want := range map[string]string{"142": "#142", "#142": "#142", " US-142 ": "US-142", "o/r#142": "o/r#142"} {
		if got := Reason(in); got != want {
			t.Errorf("Reason(%q) = %q, want %q", in, got, want)
		}
	}
}

// roundTrip disables two tests for #142 in a file that already holds a test
// disabled for #1420, finds exactly the two by their reason, then enables
// them and gets the original source back, the other story's test untouched.
func roundTrip(t *testing.T, lang Lang, file, src string, wantAnnotation string) {
	t.Helper()
	cur := []byte(src)
	for _, name := range []string{testName(lang, "ApplyGiftWrapFee"), testName(lang, "KeepOldBehaviour")} {
		out, n, err := Disable(lang, file, cur, name, "#142")
		if err != nil || n != 1 {
			t.Fatalf("Disable(%s) = %d, %v", name, n, err)
		}
		cur = out
	}
	if !strings.Contains(string(cur), wantAnnotation) {
		t.Fatalf("disabled source lacks %q:\n%s", wantAnnotation, cur)
	}
	// Disabling again changes nothing.
	again, n, err := Disable(lang, file, cur, testName(lang, "ApplyGiftWrapFee"), "#142")
	if err != nil || n != 1 || string(again) != string(cur) {
		t.Fatalf("re-disable: n=%d err=%v changed=%v", n, err, string(again) != string(cur))
	}
	// A test disabled for another story is an error, not overwritten.
	if _, _, err := Disable(lang, file, cur, testName(lang, "RejectEmptyOrder"), "#142"); err == nil || !strings.Contains(err.Error(), `"#1420"`) {
		t.Fatalf("want already-disabled error, got %v", err)
	}

	found, err := Find(lang, file, cur, "#142")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := Names(found), []string{testName(lang, "ApplyGiftWrapFee"), testName(lang, "KeepOldBehaviour")}; !slices.Equal(got, want) {
		t.Fatalf("Find(#142) names = %v, want %v (%+v)", got, want, found)
	}
	ls, _ := lines(cur)
	for _, f := range found {
		if strings.TrimSpace(ls[f.Line-1]) != f.Annotation || !strings.Contains(f.Annotation, `#142`) {
			t.Fatalf("annotation line %d = %q, found %q", f.Line, ls[f.Line-1], f.Annotation)
		}
	}
	other, _ := Find(lang, file, cur, "#1420")
	if got := Names(other); !slices.Equal(got, []string{testName(lang, "RejectEmptyOrder")}) {
		t.Fatalf("Find(#1420) = %v", got)
	}
	if none, _ := Find(lang, file, cur, "#14"); len(none) != 0 {
		t.Fatalf("a prefix of the reason matched: %+v", none)
	}

	enabled, gone, err := Enable(lang, file, cur, "#142")
	if err != nil || len(gone) != 2 {
		t.Fatalf("Enable = %d, %v", len(gone), err)
	}
	want := src
	if lang == Java {
		// The added import stays; another story's test may need it.
		want = strings.Replace(src, "import org.junit.jupiter.api.TestTemplate;\n", "import org.junit.jupiter.api.TestTemplate;\nimport org.junit.jupiter.api.Disabled;\n", 1)
	}
	if string(enabled) != want {
		t.Fatalf("Enable did not restore the source:\n%s", enabled)
	}
}

func testName(lang Lang, s string) string {
	if lang == CSharp {
		return "Should" + s
	}
	return "should" + s
}

func TestJava(t *testing.T) {
	roundTrip(t, Java, "PlaceOrderTest.java", javaSrc, "    @Channel(ChannelType.API)\n    @Disabled(\"#142\")\n    void shouldApplyGiftWrapFee() {")
}

func TestCSharp(t *testing.T) {
	roundTrip(t, CSharp, "PlaceOrderTest.cs", csSrc, "[Theory(Skip = \"#142\")]\r\n    [ChannelData")
	out, _, _ := Disable(CSharp, "f.cs", []byte(csSrc), "ShouldKeepOldBehaviour", "US-142")
	if !strings.Contains(string(out), `[Fact(DisplayName = "keeps", Skip = "US-142")]`) {
		t.Fatalf("Skip not appended to the attribute's arguments:\n%s", out)
	}
}

func TestTypeScript(t *testing.T) {
	roundTrip(t, TypeScript, "place-order.spec.ts", tsSrc, "async ({ scenario }) => {\n        test.skip(true, '#142');\n        await scenario.given();")
	out, _, _ := Disable(TypeScript, "f.ts", []byte(tsSrc), "shouldKeepOldBehaviour", "#142")
	if !strings.Contains(string(out), "async ({ scenario }) => {\n            test.skip(true, '#142');\n            await") {
		t.Fatalf("multi-line declaration not disabled in its body:\n%s", out)
	}
}

func TestTypeScriptMultiLineParams(t *testing.T) {
	src := "test('shouldX', async ({\n    page,\n    scenario,\n}) => {\n    await scenario.given();\n});\n"
	out, n, err := Disable(TypeScript, "f.ts", []byte(src), "shouldX", "#142")
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	want := "}) => {\n    test.skip(true, '#142');\n    await scenario.given();"
	if !strings.Contains(string(out), want) || strings.Contains(string(out), "({\n    test.skip") {
		t.Fatalf("test.skip not at the body's first line:\n%s", out)
	}
	back, _, _ := Enable(TypeScript, "f.ts", out, "#142")
	if string(back) != src {
		t.Fatalf("Enable did not restore:\n%s", back)
	}
	fn := "test('shouldY', async function ({ page }) {\n    await page.goto('/');\n});\n"
	if out, _, _ := Disable(TypeScript, "g.ts", []byte(fn), "shouldY", "#142"); !strings.Contains(string(out), "{ page }) {\n    test.skip(true, '#142');") {
		t.Fatalf("function callback not disabled in its body:\n%s", out)
	}
}

func TestDisableInDirsSameNameInTwoFilesFails(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a", "PlaceOrderTest.java")
	b := filepath.Join(dir, "b", "CancelOrderTest.java")
	for _, p := range []string{a, b} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(javaSrc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := DisableInDirs([]string{dir}, []string{"shouldApplyGiftWrapFee"}, "#142")
	if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), b) {
		t.Fatalf("want an ambiguity error naming both files, got %v", err)
	}
	for _, p := range []string{a, b} {
		if got, _ := os.ReadFile(p); string(got) != javaSrc {
			t.Fatalf("%s was written despite the ambiguity:\n%s", p, got)
		}
	}
}

func TestDisableUnknownNameIsZero(t *testing.T) {
	_, n, err := Disable(Java, "f.java", []byte(javaSrc), "shouldNotExist", "#142")
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := Find(Java, "f.java", []byte(javaSrc), ""); err == nil {
		t.Fatal("want error on an empty reason")
	}
	if _, err := Find(Java, "f.java", []byte(javaSrc), `#1"`); err == nil {
		t.Fatal("want error on a reason with a quote")
	}
}

func TestInDirs(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, s string) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	j := write("java/PlaceOrderTest.java", javaSrc)
	c := write("dotnet/PlaceOrderTest.cs", csSrc)
	ts := write("ts/place-order.spec.ts", tsSrc)
	write("ts/node_modules/x/skip.ts", "test('shouldApplyGiftWrapFee', async () => {\n});\n")

	if _, err := DisableInDirs([]string{dir}, []string{"shouldApplyGiftWrapFee", "shouldMissing"}, "#142"); err == nil || !strings.Contains(err.Error(), "shouldMissing") {
		t.Fatalf("want missing-name error, got %v", err)
	}
	if b, _ := os.ReadFile(j); string(b) != javaSrc {
		t.Fatal("a failed DisableInDirs wrote a file")
	}

	// One project holds one language: the same name in the Java and the
	// TypeScript tree would be ambiguous, so each tree is disabled on its own.
	var changed []string
	for _, sub := range []struct{ dir, name string }{{"dotnet", "ShouldApplyGiftWrapFee"}, {"java", "shouldApplyGiftWrapFee"}, {"ts", "shouldApplyGiftWrapFee"}} {
		ch, err := DisableInDirs([]string{filepath.Join(dir, sub.dir)}, []string{sub.name}, "#142")
		if err != nil {
			t.Fatal(err)
		}
		changed = append(changed, ch...)
	}
	if want := []string{c, j, ts}; !slices.Equal(changed, want) {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
	found, err := FindInDirs([]string{dir}, "#142")
	if err != nil {
		t.Fatal(err)
	}
	if got := Names(found); !slices.Equal(got, []string{"ShouldApplyGiftWrapFee", "shouldApplyGiftWrapFee"}) || len(found) != 3 {
		t.Fatalf("FindInDirs = %+v", found)
	}

	enabled, err := EnableInDirs([]string{dir}, "#142")
	if err != nil || len(enabled) != 3 {
		t.Fatalf("EnableInDirs = %d, %v", len(enabled), err)
	}
	for p, want := range map[string]string{c: csSrc, ts: tsSrc} {
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Fatalf("%s not restored:\n%s", p, b)
		}
	}
	if rest, _ := FindInDirs([]string{dir}, "#1420"); len(rest) != 3 {
		t.Fatalf("another story's disabled tests changed: %+v", rest)
	}
	if _, err := FindInDirs([]string{filepath.Join(dir, "missing")}, "#142"); err == nil {
		t.Fatal("want error on a missing test dir")
	}
}

// Each found Java / C# test carries its fully qualified class
// (optivem/gh-optivem#401), so two classes with the same method name stay
// apart; TypeScript has none (its file names it).
func TestFindRecordsTheClass(t *testing.T) {
	java := "package com.shop.acceptance;\n\nclass CartTest {\n    @Disabled(\"#7\")\n    @Test\n    void place() {}\n}\n\n@Disabled(\"#7\")\nclass OrderTest {\n    @Test\n    void place() {}\n}\n"
	got, err := FindJava("CartTest.java", []byte(java), "#7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Class != "com.shop.acceptance.CartTest" || got[0].Name != "place" ||
		got[1].Class != "com.shop.acceptance.OrderTest" || got[1].Name != "OrderTest" {
		t.Errorf("java = %+v", got)
	}
	cs := "namespace Shop.Tests;\n\npublic class CartTests\n{\n    [Fact(Skip = \"#7\")]\n    public void Place() {}\n}\n"
	got, err = FindCSharp("CartTests.cs", []byte(cs), "#7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Class != "Shop.Tests.CartTests" || got[0].Name != "Place" {
		t.Errorf("csharp = %+v", got)
	}
	ts := "test('adds an item', async () => {\n  test.skip(true, '#7');\n});\n"
	got, err = FindTypeScript("cart.spec.ts", []byte(ts), "#7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Class != "" || got[0].Name != "adds an item" {
		t.Errorf("typescript = %+v", got)
	}
}
