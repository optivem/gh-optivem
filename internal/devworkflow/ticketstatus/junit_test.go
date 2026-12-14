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
