package actions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// optivem/gh-optivem#308: characterize builds one stub and one contract test
// per external system, shared by every use case that uses it.

// characterizeResolveCtx is a characterize clone entry for warehouse, named by
// the use case's ESCC.
func characterizeResolveCtx(characterize bool) *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Params = map[string]string{"external-system-name": "warehouse", "real-kind": "simulator"}
	ctx.Set("characterize", characterize)
	ctx.Set(CtxKeyTicketHasESCC, true)
	ctx.Set("escc-systems", []string{"warehouse"})
	return ctx
}

func writeTestFile(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resolveTouched(t *testing.T, root string, characterize bool) bool {
	t.Helper()
	a := newActions(Deps{Config: writeExternalSystemsTestConfig(t, root), RepoPath: root})
	ctx := characterizeResolveCtx(characterize)
	if out := a.resolveExternalSystem(ctx); out.Err != nil {
		t.Fatalf("resolve-external-system: %v", out.Err)
	}
	touched, _ := ctx.State["external-system-touched"].(bool)
	return touched
}

// A new external system (no driver, no contract test yet) gets its cycle:
// contract test, driver and stub.
func TestResolveExternalSystem_Characterize_NewSystemIsBuilt(t *testing.T) {
	root := t.TempDir()
	if !resolveTouched(t, root, true) {
		t.Error("a new external system must run its contract cycle (stub and contract test)")
	}
	// A driver alone (no contract test) is not a built system.
	writeTestFile(t, root, "driver/typescript/src/external-port/warehouse/WarehouseDriver.ts")
	if !resolveTouched(t, root, true) {
		t.Error("a system with a driver but no contract test must still be built")
	}
}

// A system an earlier use case built (driver and contract test committed) is
// reused: its cycle is skipped.
func TestResolveExternalSystem_Characterize_SharedSystemIsReused(t *testing.T) {
	for name, ct := range map[string]string{
		"contract test file named after it": "system-test/typescript/tests/latest/contract/WarehouseContractTest.ts",
		"contract test directory":           "system-test/typescript/tests/latest/contract/warehouse/ReturnsProductTest.ts",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "driver/typescript/src/external-port/warehouse/WarehouseDriver.ts")
			writeTestFile(t, root, ct)
			if resolveTouched(t, root, true) {
				t.Error("an external system already stubbed by an earlier use case must be reused, not rebuilt")
			}
		})
	}
	// Another system's contract test does not count.
	root := t.TempDir()
	writeTestFile(t, root, "driver/typescript/src/external-port/warehouse/WarehouseDriver.ts")
	writeTestFile(t, root, "system-test/typescript/tests/latest/contract/PaymentsContractTest.ts")
	if !resolveTouched(t, root, true) {
		t.Error("only a contract test naming the system counts as built")
	}
}

// Per-ticket flows are unchanged: a ticket's ESCC runs the cycle even when the
// system's driver and contract test exist (it extends them).
func TestResolveExternalSystem_TicketFlowNeverReuses(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "driver/typescript/src/external-port/warehouse/WarehouseDriver.ts")
	writeTestFile(t, root, "system-test/typescript/tests/latest/contract/WarehouseContractTest.ts")
	if !resolveTouched(t, root, false) {
		t.Error("outside characterize the cycle runs for every ESCC system")
	}
}
