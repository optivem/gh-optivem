package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// optivem/gh-optivem#285 item 3: only a dispatch whose node params set
// read-system-surface gets the system's outside surface as SurfaceReadPaths.
func TestDispatchSurfaceReadPaths(t *testing.T) {
	root := t.TempDir()
	ctrl := filepath.Join(root, "system", "monolith", "java", "src", "controller", "OrderController.java")
	if err := os.MkdirAll(filepath.Dir(ctrl), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctrl, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &projectconfig.Config{System: projectconfig.System{Architecture: projectconfig.ArchMonolith, Path: "system/monolith/java"}}

	got := dispatchSurfaceReadPaths(cfg, root, map[string]string{readSystemSurfaceParam: "true"})
	if !slices.Equal(got, []string{"system/monolith/java/src/controller"}) {
		t.Errorf("with %s: got %q, want the controller directory", readSystemSurfaceParam, got)
	}
	if got := dispatchSurfaceReadPaths(cfg, root, map[string]string{}); got != nil {
		t.Errorf("without %s: got %q, want nil (the whole implementation stays hidden)", readSystemSurfaceParam, got)
	}
	if got := dispatchSurfaceReadPaths(nil, root, map[string]string{readSystemSurfaceParam: "true"}); got != nil {
		t.Errorf("nil config: got %q", got)
	}
}

// The characterize acceptance test agent is the dispatch that reads the
// surface; no other agent dispatch sets the param.
func TestReadSystemSurfaceParam_OnlyOnTheAcceptanceTestAgent(t *testing.T) {
	eng, err := process.Load()
	if err != nil {
		t.Fatal(err)
	}
	var sites []string
	for name, p := range eng.Processes {
		for id, n := range p.Nodes {
			if n.Raw.Params[readSystemSurfaceParam] != "" {
				sites = append(sites, name+"/"+id+"="+n.Raw.Params[readSystemSurfaceParam])
			}
		}
	}
	if want := []string{"write-legacy-acceptance-tests/EXECUTE_AGENT=true"}; !slices.Equal(sites, want) {
		t.Errorf("%s set on %q, want %q", readSystemSurfaceParam, sites, want)
	}
}
