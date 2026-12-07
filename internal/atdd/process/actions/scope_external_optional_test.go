package actions

import (
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestResolveLayerPaths_ExternalSystemKeysSkippedWithoutExternalSystems(t *testing.T) {
	cfg := &projectconfig.Config{
		System:     projectconfig.System{Architecture: projectconfig.ArchMonolith, Path: "system"},
		SystemTest: projectconfig.TierSpec{Path: "system-test", Paths: map[string]string{}},
	}
	for _, k := range []string{"external-system-driver-port", "external-system-driver-adapter", "ct-test"} {
		paths, err := ResolveLayerPaths([]string{k}, cfg)
		if err != nil || len(paths) != 0 {
			t.Errorf("%s without external-systems: got %v, %v; want no paths, no error", k, paths, err)
		}
	}
	cfg.ExternalSystems = projectconfig.ExternalSystems{"erp": {}}
	if _, err := ResolveLayerPaths([]string{"ct-test"}, cfg); err == nil {
		t.Error("ct-test with external-systems declared but unconfigured must still fail loud")
	}
}
