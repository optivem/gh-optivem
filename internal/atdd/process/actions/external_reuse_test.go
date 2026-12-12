package actions

import (
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// optivem/gh-optivem#308: characterize builds one stub and one contract test
// per external system, shared by every use case that uses it. "Already
// built" is read from the committed base branch, needs the driver port, the
// stub and the contract test, and matches the system's name exactly.

const (
	whDriver = "driver/typescript/src/external-port/warehouse/WarehouseDriver.ts"
	whStub   = "stubs/warehouse/mappings/products.json"
	whCT     = "system-test/typescript/tests/latest/contract/WarehouseContractTest.ts"
)

// characterizeResolveCtx is a characterize clone entry for system, named by
// the use case's ESCC.
func characterizeResolveCtx(system string, characterize bool) *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Params = map[string]string{"external-system-name": system, "real-kind": "simulator"}
	ctx.Set("characterize", characterize)
	ctx.Set(CtxKeyTicketHasESCC, true)
	ctx.Set("escc-systems", []string{system})
	return ctx
}

// reuseRepo commits files to a fresh repo, then writes uncommitted (left in
// the working tree only, as a halted run leaves them).
func reuseRepo(t *testing.T, committed, uncommitted []string) string {
	t.Helper()
	files := map[string]string{"README.md": "x\n"}
	for _, f := range committed {
		files[f] = "x\n"
	}
	root := gitRepo(t, files)
	for _, f := range uncommitted {
		writeRepoFile(t, root, f, "x\n")
	}
	return root
}

func resolveTouched(t *testing.T, root, system string, characterize bool) bool {
	t.Helper()
	a := newActions(Deps{Config: writeExternalSystemsTestConfig(t, root), RepoPath: root})
	ctx := characterizeResolveCtx(system, characterize)
	if out := a.resolveExternalSystem(ctx); out.Err != nil {
		t.Fatalf("resolve-external-system: %v", out.Err)
	}
	touched, _ := ctx.State["external-system-touched"].(bool)
	return touched
}

// A new external system (nothing committed) runs its cycle; so does one with
// only part of it committed (no stub, or no contract test), or with only
// placeholder files.
func TestResolveExternalSystem_Characterize_NewOrIncompleteSystemIsBuilt(t *testing.T) {
	cases := map[string][]string{
		"nothing":           nil,
		"no stub":           {whDriver, whCT},
		"no contract test":  {whDriver, whStub},
		"no driver":         {whStub, whCT},
		"placeholders only": {"driver/typescript/src/external-port/warehouse/.gitkeep", "stubs/warehouse/README.md", whCT},
	}
	for name, committed := range cases {
		t.Run(name, func(t *testing.T) {
			if !resolveTouched(t, reuseRepo(t, committed, nil), "warehouse", true) {
				t.Error("an incomplete external system must run its contract cycle")
			}
		})
	}
}

// A half-built system a halted run left uncommitted in the working tree is
// not counted as built.
func TestResolveExternalSystem_Characterize_UncommittedHalfBuildNotCounted(t *testing.T) {
	root := reuseRepo(t, nil, []string{whDriver, whStub, whCT})
	if !resolveTouched(t, root, "warehouse", true) {
		t.Error("uncommitted files must not count: the base branch is the truth")
	}
}

// A system an earlier use case built and merged is reused, also when the
// committed names differ only in case or separators.
func TestResolveExternalSystem_Characterize_SharedSystemIsReused(t *testing.T) {
	for name, committed := range map[string][]string{
		"exact":                   {whDriver, whStub, whCT},
		"contract test directory": {whDriver, whStub, "system-test/typescript/tests/latest/contract/warehouse/ReturnsProductTest.ts"},
		"case variant":            {"driver/typescript/src/external-port/Warehouse/WarehouseDriver.ts", whStub, whCT},
		"hyphen variant":          {"driver/typescript/src/external-port/ware-house/Driver.ts", whStub, "system-test/typescript/tests/latest/contract/Ware_HouseContractTest.ts"},
	} {
		t.Run(name, func(t *testing.T) {
			if resolveTouched(t, reuseRepo(t, committed, nil), "warehouse", true) {
				t.Error("an external system already built on the base branch must be reused, not rebuilt")
			}
		})
	}
}

// A lookalike name is not the system: "payments" is not built by
// PaymentsxContractTest or a paymentsx driver dir.
func TestResolveExternalSystem_Characterize_PrefixLookalikeNotCounted(t *testing.T) {
	root := reuseRepo(t, []string{
		"driver/typescript/src/external-port/paymentsx/PaymentsxDriver.ts",
		"stubs/payments/mappings/charge.json",
		"system-test/typescript/tests/latest/contract/PaymentsxContractTest.ts",
	}, nil)
	if !resolveTouched(t, root, "payments", true) {
		t.Error("a prefix lookalike must not count as the system")
	}
}

func TestPathNamesSystem(t *testing.T) {
	for _, c := range []struct {
		rel, want string
		ok        bool
	}{
		{"TaxContractTest.ts", "tax", true},
		{"TaxiContractTest.ts", "tax", false},
		{"taxi-rates.json", "tax", false},
		{"tax-rates.json", "tax", true},
		{"payment-gateway-orders.json", "paymentgateway", true},
		{"PaymentGatewayContractTest.java", "paymentgateway", true},
		{"Erp/Driver.java", "erp", true},
		{"erpnext/Driver.java", "erp", false},
	} {
		if got := pathNamesSystem(c.rel, c.want); got != c.ok {
			t.Errorf("pathNamesSystem(%q, %q) = %v, want %v", c.rel, c.want, got, c.ok)
		}
	}
}

// Per-ticket flows are unchanged: a ticket's ESCC runs the cycle even when the
// system is built (it extends it).
func TestResolveExternalSystem_TicketFlowNeverReuses(t *testing.T) {
	if !resolveTouched(t, reuseRepo(t, []string{whDriver, whStub, whCT}, nil), "warehouse", false) {
		t.Error("outside characterize the cycle runs for every ESCC system")
	}
}
