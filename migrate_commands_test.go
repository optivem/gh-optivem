package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
)

func writeMigrateFixture(t *testing.T, root, rel, fixture string) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("internal", "spec", "generate", "testdata", "wipgate", fixture))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, src, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateWipTests(t *testing.T) {
	for _, tc := range []struct {
		name, rel, fixture string
		disabled           []string
	}{
		{"java", "system-test/java/GiftWrapOrderPositiveTest.java", "GiftWrapOrderPositiveTest.java", []string{"shouldMarkOrderAsGiftWrapped", "shouldAddGiftWrappingFeeToOrderTotal"}},
		{"dotnet", "system-test/dotnet/GiftWrapOrderPositiveTest.cs", "GiftWrapOrderPositiveTest.cs", []string{"ShouldMarkOrderAsGiftWrapped"}},
		{"typescript", "system-test/typescript/gift-wrap-order-positive-test.spec.ts", "gift-wrap-order-positive-test.spec.ts", []string{"shouldMarkOrderAsGiftWrapped"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeMigrateFixture(t, root, tc.rel, tc.fixture)
			opts := migrateWipTestsOptions{Dir: root, Tests: []string{filepath.Join(root, "system-test")}, Issue: "7"}
			var out bytes.Buffer
			if err := runMigrateWipTests(opts, &out); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, tc.rel)
			src, _ := os.ReadFile(path)
			if strings.Contains(string(src), "GH_OPTIVEM_RUN_WIP_TESTS") {
				t.Errorf("gate still present:\n%s", src)
			}
			lang, _ := disabledtests.LangOf(path)
			found, err := disabledtests.Find(lang, path, src, "#7")
			if err != nil {
				t.Fatal(err)
			}
			if got := disabledtests.Names(found); !slices.Equal(got, tc.disabled) {
				t.Errorf("disabled for #7 = %v, want %v:\n%s", got, tc.disabled, src)
			}
			if _, err := os.Stat(filepath.Join(root, "system-test", "pending-tests.txt")); err == nil {
				t.Error("a pending list was written")
			}
			// a second run changes nothing
			out.Reset()
			if err := runMigrateWipTests(opts, &out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "No WIP-gated tests found") {
				t.Errorf("second run output = %q", out.String())
			}
			if src2, _ := os.ReadFile(path); string(src2) != string(src) {
				t.Error("second run changed files")
			}
		})
	}
}

func TestMigrateWipTestsNoGate(t *testing.T) {
	root := t.TempDir()
	writeMigrateFixture(t, root, "system-test/java/PlaceOrderPositiveTest.java", "PlaceOrderPositiveTest.java")
	var out bytes.Buffer
	opts := migrateWipTestsOptions{Dir: root, Tests: []string{filepath.Join(root, "system-test")}, Issue: "#7"}
	if err := runMigrateWipTests(opts, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No WIP-gated tests found") {
		t.Errorf("output = %q", out.String())
	}
}

func TestMigrateWipTestsRejectsBadIssue(t *testing.T) {
	if err := runMigrateWipTests(migrateWipTestsOptions{Dir: t.TempDir(), Issue: "abc"}, &bytes.Buffer{}); err == nil {
		t.Fatal("want an error for a bad --issue")
	}
}
