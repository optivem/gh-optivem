package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	fixed := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	old := migrateNow
	migrateNow = func() time.Time { return fixed }
	defer func() { migrateNow = old }()

	for _, tc := range []struct {
		name, rel, fixture string
		listed             []string
	}{
		{"java", "system-test/java/GiftWrapOrderPositiveTest.java", "GiftWrapOrderPositiveTest.java", []string{"shouldMarkOrderAsGiftWrapped #7 2026-12-12", "shouldAddGiftWrappingFeeToOrderTotal #7 2026-12-12"}},
		{"dotnet", "system-test/dotnet/GiftWrapOrderPositiveTest.cs", "GiftWrapOrderPositiveTest.cs", []string{"ShouldMarkOrderAsGiftWrapped #7 2026-12-12"}},
		{"typescript", "system-test/typescript/gift-wrap-order-positive-test.spec.ts", "gift-wrap-order-positive-test.spec.ts", []string{"shouldMarkOrderAsGiftWrapped #7 2026-12-12"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeMigrateFixture(t, root, tc.rel, tc.fixture)
			opts := migrateWipTestsOptions{Dir: root, Tests: []string{filepath.Join(root, "system-test")}, Issue: "7"}
			var out bytes.Buffer
			if err := runMigrateWipTests(opts, &out); err != nil {
				t.Fatal(err)
			}
			src, _ := os.ReadFile(filepath.Join(root, tc.rel))
			if strings.Contains(string(src), "GH_OPTIVEM_RUN_WIP_TESTS") {
				t.Errorf("gate still present:\n%s", src)
			}
			list, err := os.ReadFile(filepath.Join(root, "system-test", "pending-tests.txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range tc.listed {
				if !strings.Contains(string(list), l+"\n") {
					t.Errorf("pending list lacks %q:\n%s", l, list)
				}
			}
			// a second run changes nothing
			out.Reset()
			if err := runMigrateWipTests(opts, &out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "No WIP-gated tests found") {
				t.Errorf("second run output = %q", out.String())
			}
			src2, _ := os.ReadFile(filepath.Join(root, tc.rel))
			list2, _ := os.ReadFile(filepath.Join(root, "system-test", "pending-tests.txt"))
			if string(src2) != string(src) || string(list2) != string(list) {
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
	if _, err := os.Stat(filepath.Join(root, "system-test", "pending-tests.txt")); err == nil {
		t.Error("pending list created for a project with no gated tests")
	}
}

func TestMigrateWipTestsKeepsExistingEntry(t *testing.T) {
	root := t.TempDir()
	writeMigrateFixture(t, root, "system-test/java/GiftWrapOrderPositiveTest.java", "GiftWrapOrderPositiveTest.java")
	pending := filepath.Join(root, "system-test", "pending-tests.txt")
	if err := os.WriteFile(pending, []byte("shouldMarkOrderAsGiftWrapped #3 2026-12-01\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := migrateWipTestsOptions{Dir: root, Tests: []string{filepath.Join(root, "system-test")}, Issue: "#7"}
	if err := runMigrateWipTests(opts, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	list, _ := os.ReadFile(pending)
	if !strings.Contains(string(list), "shouldMarkOrderAsGiftWrapped #3 2026-12-01\n") || strings.Contains(string(list), "shouldMarkOrderAsGiftWrapped #7") {
		t.Errorf("existing entry not kept:\n%s", list)
	}
}

func TestMigrateWipTestsRejectsBadIssue(t *testing.T) {
	if err := runMigrateWipTests(migrateWipTestsOptions{Dir: t.TempDir(), Issue: "abc"}, &bytes.Buffer{}); err == nil {
		t.Fatal("want an error for a bad --issue")
	}
}
