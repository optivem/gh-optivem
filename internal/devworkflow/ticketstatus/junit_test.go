package ticketstatus

import (
	"path/filepath"
	"strings"
	"testing"
)

func failedNames(fs []FailedTest) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Name)
	}
	return out
}

func TestReadJUnitResultsPerLanguage(t *testing.T) {
	cases := map[string]struct {
		reports, tests int
		failed         []string
		skipped        int
	}{
		"java":       {1, 4, []string{"shouldPlaceOrder", "shouldRejectInvalidQuantity(String)[2]"}, 1},
		"dotnet":     {1, 4, []string{`Shop.AcceptanceTests.OrderTests.ShouldApplyDiscount(sku: "ABC", quantity: 2)`, "Shop.AcceptanceTests.OrderTests.ShouldRefundOrder"}, 0},
		"playwright": {1, 3, []string{"Orders › should place an order (guest)"}, 0},
		"passing":    {1, 1, nil, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := ReadJUnitResults(filepath.Join("testdata", "junit", name))
			if err != nil {
				t.Fatal(err)
			}
			got := failedNames(res.Failed)
			if res.Reports != c.reports || res.Tests != c.tests || strings.Join(got, "|") != strings.Join(c.failed, "|") || len(res.Skipped) != c.skipped {
				t.Errorf("got %+v (failed %q)", res, got)
			}
		})
	}
}

func TestReadJUnitResultsErrorsNameTheDirectory(t *testing.T) {
	for _, dir := range []string{"malformed", "notjunit", "missing"} {
		p := filepath.Join("testdata", "junit", dir)
		_, err := ReadJUnitResults(p)
		if err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("%s: got %v", dir, err)
		}
	}
	empty := t.TempDir()
	if _, err := ReadJUnitResults(empty); err == nil || !strings.Contains(err.Error(), "no JUnit XML report") {
		t.Errorf("empty dir: got %v", err)
	}
}

func TestTestMatches(t *testing.T) {
	cases := []struct {
		name, recorded string
		want           bool
	}{
		{"shouldPlaceOrder", "shouldPlaceOrder", true},
		{"shouldCancelOrder()", "shouldCancelOrder", true},
		{"shouldRejectInvalidQuantity(String)[2]", "shouldRejectInvalidQuantity", true},
		{"[1] ABC", "shouldRejectInvalidQuantity", false},
		{`Shop.AcceptanceTests.OrderTests.ShouldApplyDiscount(sku: "ABC", quantity: 2)`, "ShouldApplyDiscount", true},
		{"Shop.AcceptanceTests.OrderTests.ShouldRefundOrder", "ShouldRefundOrder", true},
		{"Shop.AcceptanceTests.OrderTests.ShouldRefundOrder", "Refund", false},
		{"Orders › should place an order (guest)", "should place an order (guest)", true},
		{"should place an order (guest)", "should place an order (guest)", true},
		{"Orders should place an order (guest)", "should place an order (guest)", true},
		{"Orders › should place an order (guest)", "should place an order", false},
		{"shouldPlaceOrderTwice", "shouldPlaceOrder", false},
		{"shouldPlaceOrder", "", false},
	}
	for _, c := range cases {
		if got := TestMatches(c.name, c.recorded); got != c.want {
			t.Errorf("TestMatches(%q, %q) = %v, want %v", c.name, c.recorded, got, c.want)
		}
	}
}

// Two classes share a method name (optivem/gh-optivem#401): a recorded test
// with its class matches only that class; a bare one that matches both is an
// error naming them, never a guess.
func TestMatchRecorded_TwoClassesSameMethod(t *testing.T) {
	res, err := ReadJUnitResults(filepath.Join("testdata", "junit", "twoclasses"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := MatchRecorded(res.Failed, "com.shop.acceptance.OrderTest#place")
	if err != nil || len(got) != 1 || got[0].Classname != "com.shop.acceptance.OrderTest" {
		t.Errorf("qualified OrderTest#place = %+v, %v; want only OrderTest", got, err)
	}
	got, err = MatchRecorded(res.Failed, "com.shop.acceptance.CartTest#place")
	if err != nil || len(got) != 1 || got[0].Classname != "com.shop.acceptance.CartTest" {
		t.Errorf("qualified CartTest#place = %+v, %v; want only CartTest", got, err)
	}
	// A class-level disable records the class as its own name: every failing
	// test of that class is the story's.
	got, err = MatchRecorded(res.Failed, "com.shop.acceptance.OrderTest#OrderTest")
	if err != nil || len(got) != 1 || got[0].Classname != "com.shop.acceptance.OrderTest" {
		t.Errorf("class-level OrderTest = %+v, %v", got, err)
	}
	_, err = MatchRecorded(res.Failed, "place")
	if err == nil || !strings.Contains(err.Error(), "com.shop.acceptance.CartTest") || !strings.Contains(err.Error(), "com.shop.acceptance.OrderTest") {
		t.Errorf("bare place over two classes: err = %v, want one naming both classes", err)
	}
	// A bare name that matches one class only still matches (an old comment).
	got, err = MatchRecorded(res.Failed[:1], "place")
	if err != nil || len(got) != 1 {
		t.Errorf("bare place over one class = %+v, %v", got, err)
	}
}

func TestClassMatches(t *testing.T) {
	cases := []struct {
		classname, recorded string
		want                bool
	}{
		{"com.shop.CartTest", "com.shop.CartTest", true},
		{"com.shop.CartTest", "com.shop.OrderTest", false},
		{"com.shop.Outer$CartTest", "CartTest", true},
		{"com.other.CartTest", "com.shop.CartTest", false},
		{"Shop.Tests.CartTests", "Shop.Tests.CartTests", true},
		{"cart.spec.ts", "tests/cart.spec.ts", true},
		{`tests\cart.spec.ts`, "tests/cart.spec.ts", true},
		{"order.spec.ts", "tests/cart.spec.ts", false},
		{"", "x", false},
	}
	for _, c := range cases {
		if got := ClassMatches(c.classname, c.recorded); got != c.want {
			t.Errorf("ClassMatches(%q, %q) = %v, want %v", c.classname, c.recorded, got, c.want)
		}
	}
}
