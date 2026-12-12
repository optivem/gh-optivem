package generate

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStripWipGates(t *testing.T) {
	cases := []struct {
		file  string
		names []string
		kept  string // a line that must survive the strip
		gone  []string
	}{
		{"GiftWrapOrderPositiveTest.java", []string{"shouldMarkOrderAsGiftWrapped", "shouldAddGiftWrappingFeeToOrderTotal"}, "@TestTemplate", []string{"GH_OPTIVEM_RUN_WIP_TESTS", "EnabledIfEnvironmentVariable"}},
		{"GiftWrapOrderPositiveTest.cs", []string{"ShouldMarkOrderAsGiftWrapped"}, "[SkippableTheory]", []string{"GH_OPTIVEM_RUN_WIP_TESTS", "Skip.IfNot"}},
		{"gift-wrap-order-positive-test.spec.ts", []string{"shouldMarkOrderAsGiftWrapped"}, "test('shouldPlaceOrder'", []string{"GH_OPTIVEM_RUN_WIP_TESTS", "test.skip"}},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("testdata", "wipgate", c.file))
			if err != nil {
				t.Fatal(err)
			}
			out, names, err := StripWipGates(c.file, src)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(names, c.names) {
				t.Errorf("names = %v, want %v", names, c.names)
			}
			for _, g := range c.gone {
				if strings.Contains(string(out), g) {
					t.Errorf("%q still in output:\n%s", g, out)
				}
			}
			if !strings.Contains(string(out), c.kept) {
				t.Errorf("%q lost from output:\n%s", c.kept, out)
			}
			if _, _, ok := ParseFile(c.file, out); !ok {
				t.Fatal("not a test source")
			}
			if _, errs, _ := ParseFile(c.file, out); len(errs) > 0 {
				t.Errorf("stripped source no longer parses: %v", errs)
			}
			again, names, err := StripWipGates(c.file, out)
			if err != nil || len(names) != 0 || string(again) != string(out) {
				t.Errorf("second strip changed something: names=%v err=%v", names, err)
			}
		})
	}
}

func TestStripWipGatesNoGate(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "wipgate", "PlaceOrderPositiveTest.java"))
	if err != nil {
		t.Fatal(err)
	}
	out, names, err := StripWipGates("PlaceOrderPositiveTest.java", src)
	if err != nil || len(names) != 0 || string(out) != string(src) {
		t.Fatalf("no-gate source changed: names=%v err=%v", names, err)
	}
}

func TestStripWipGatesSharedAttributeListIsRejected(t *testing.T) {
	src := "public class T\n{\n    [Fact, SkipUnless(\"GH_OPTIVEM_RUN_WIP_TESTS\")]\n    public async Task ShouldX()\n    {\n        await Scenario().When().X().Then().ShouldSucceed();\n    }\n}\n"
	if _, _, err := StripWipGates("T.cs", []byte(src)); err == nil {
		t.Fatal("want an error for a gate sharing an attribute list")
	}
}
