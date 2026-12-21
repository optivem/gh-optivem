package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocsBuild_WritesSite(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder().withQuantity(5).then().shouldSucceed();`)
	out := filepath.Join(filepath.Dir(cfg), "site")
	var stdout bytes.Buffer
	if err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Out: out, Name: "Shop"}, &stdout); err != nil {
		t.Fatalf("runDocsBuild: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, "uc-001.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"UC-001 Place Order", `<li id="UC-001.1">`, `href="../tests/PlaceOrderTest.java"`, "When place order with quantity 5"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("uc-001.html lacks %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "index.html")); err != nil {
		t.Errorf("index.html: %v", err)
	}
	if !strings.Contains(stdout.String(), "Wrote 2 page(s)") {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestDocsBuild_UnparseableTestWritesNothing(t *testing.T) {
	cfg, tests := specGenerateFixture(t, `scenario.when().placeOrder();`)
	out := filepath.Join(filepath.Dir(cfg), "site")
	err := runDocsBuild(docsBuildOptions{Config: cfg, Tests: []string{tests}, Out: out}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "read acceptance tests") {
		t.Fatalf("err = %v, want a test parse error", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("site dir was written despite the error")
	}
}
