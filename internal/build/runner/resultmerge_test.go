package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeJUnit_UpdatesRootTotals(t *testing.T) {
	old := []byte(`<testsuites tests="2" failures="1"><testsuite name="A" tests="2" failures="1"><testcase classname="c" name="x"/><testcase classname="c" name="y"><failure/></testcase></testsuite></testsuites>`)
	cur := []byte(`<testsuites tests="1" failures="0"><testsuite name="A" tests="1" failures="0"><testcase classname="c" name="z"/></testsuite></testsuites>`)
	out, ok, err := mergeJUnit(old, cur)
	if err != nil || !ok {
		t.Fatalf("merge: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(string(out), `<testsuites tests="3" failures="1">`) {
		t.Fatalf("root totals not updated: %s", out)
	}
	if !strings.Contains(string(out), `<testsuite name="A" tests="3" failures="1">`) {
		t.Fatalf("suite totals not updated: %s", out)
	}
}

func TestMergeJUnit_UpdatesRootTotalsForWholeSuite(t *testing.T) {
	old := []byte(`<testsuites><testsuite name="B" tests="1" failures="0"><testcase classname="c" name="x"/></testsuite></testsuites>`)
	cur := []byte(`<testsuites tests="1"><testsuite name="A" tests="1"><testcase classname="c" name="z"/></testsuite></testsuites>`)
	out, ok, err := mergeJUnit(old, cur)
	if err != nil || !ok {
		t.Fatalf("merge: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(string(out), `<testsuites tests="2">`) {
		t.Fatalf("root totals not updated: %s", out)
	}
}

func TestSnapshotResults_QuietForReadableAndMissing(t *testing.T) {
	dir := t.TempDir()
	// A path whose parent is a file: stat fails with something other than "not exist".
	file := filepath.Join(dir, "f.xml")
	if err := os.WriteFile(file, []byte("<x/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	snap := snapshotResultsTo(&buf, []string{file, filepath.Join(dir, "gone.xml")})
	if len(snap) != 1 || buf.Len() != 0 {
		t.Fatalf("readable + missing: snap=%d note=%q", len(snap), buf.String())
	}
}

// A suite added whole by the merge must not keep the earlier run's time or
// timestamp: its time is the sum of the cases added and its timestamp the new
// run's.
func TestMergeJUnit_WholeSuiteGetsFreshTimes(t *testing.T) {
	old := []byte(`<testsuites><testsuite name="B" tests="2" failures="0" time="99.5" timestamp="2020-01-01T00:00:00"><testcase classname="c" name="x" time="1.5"/><testcase classname="c" name="y" time="2"/></testsuite></testsuites>`)
	cur := []byte(`<testsuites><testsuite name="A" tests="1" time="3" timestamp="2024-05-05T10:00:00"><testcase classname="c" name="z" time="3"/></testsuite></testsuites>`)
	out, ok, err := mergeJUnit(old, cur)
	if err != nil || !ok {
		t.Fatalf("merge: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(string(out), `name="B" tests="2" failures="0" time="3.5" timestamp="2024-05-05T10:00:00"`) {
		t.Fatalf("merged suite kept stale times: %s", out)
	}
	if strings.Contains(string(out), "2020-01-01") || strings.Contains(string(out), "99.5") {
		t.Fatalf("old time/timestamp survived: %s", out)
	}
}

// Kotlin top-level declarations of Foo.kt compile into a FooKt facade class:
// its result file is still produced while Foo.kt exists, stale once it is gone.
func TestMergeStaleKotlinFacadeClass(t *testing.T) {
	if !mergeStaleFixture(t, "com.shop.OrdersKt", map[string]string{"src/Orders.kt": "fun placeOrder() {}"}) {
		t.Error("FooKt facade of an existing Foo.kt must be restored")
	}
	if mergeStaleFixture(t, "com.shop.GoneKt", map[string]string{"src/Orders.kt": "fun placeOrder() {}"}) {
		t.Error("FooKt facade of a deleted Foo.kt must stay stale")
	}
}
