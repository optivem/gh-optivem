package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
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

	got, requested, err := dispatchSurfaceReadPaths(cfg, root, map[string]string{readSystemSurfaceParam: "true"})
	if err != nil || !requested || !slices.Equal(got, []string{"system/monolith/java/src/controller"}) {
		t.Errorf("with %s: got %q requested %v err %v, want the controller directory", readSystemSurfaceParam, got, requested, err)
	}
	if got, requested, _ := dispatchSurfaceReadPaths(cfg, root, map[string]string{}); got != nil || requested {
		t.Errorf("without %s: got %q requested %v, want nil (the whole implementation stays hidden)", readSystemSurfaceParam, got, requested)
	}
	if got, _, _ := dispatchSurfaceReadPaths(nil, root, map[string]string{readSystemSurfaceParam: "true"}); got != nil {
		t.Errorf("nil config: got %q", got)
	}
	// A configured entry opening the whole system fails the dispatch build.
	bad := *cfg
	bad.System.SurfacePaths = []string{"**"}
	if _, _, err := dispatchSurfaceReadPaths(&bad, root, map[string]string{readSystemSurfaceParam: "true"}); err == nil || !strings.Contains(err.Error(), `"**"`) {
		t.Errorf("surface-paths [**]: err = %v, want a config error naming the entry", err)
	}
}

// The resolved surface is printed once per dispatch; none found says to set
// system.surface-paths.
func TestPrintSurfaceReadPaths(t *testing.T) {
	var buf bytes.Buffer
	out := outlog.Default(&buf)
	printSurfaceReadPaths(out, "legacy-acceptance-test-writer", []string{"sys/controller", "sys/templates"})
	if got := buf.String(); !strings.Contains(got, "sys/controller, sys/templates") || strings.Count(got, "\n") != 1 {
		t.Errorf("printout = %q, want one line listing the surface", got)
	}
	buf.Reset()
	printSurfaceReadPaths(out, "legacy-acceptance-test-writer", nil)
	if !strings.Contains(buf.String(), "set system.surface-paths") {
		t.Errorf("none found printout = %q, want the system.surface-paths hint", buf.String())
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
