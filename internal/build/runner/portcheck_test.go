package runner

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const portCheckConfig = `{"name":"shop-agent-a","services":{
 "backend":{"ports":[{"target":8080,"published":"8192","protocol":"tcp"}]},
 "frontend":{"ports":[{"target":80,"published":3001}]},
 "postgres":{}}}`

func stubPortSeams(t *testing.T, cfg string, holders map[int][]PortHolder) *[]int {
	t.Helper()
	origCfg, origPs := composeConfigJSON, containersPublishing
	t.Cleanup(func() { composeConfigJSON, containersPublishing = origCfg, origPs })
	composeConfigJSON = func(string, string) ([]byte, error) { return []byte(cfg), nil }
	var queried []int
	containersPublishing = func(_ string, port int) ([]PortHolder, error) {
		queried = append(queried, port)
		return holders[port], nil
	}
	return &queried
}

func TestPublishedPorts(t *testing.T) {
	name, ports, err := publishedPorts([]byte(`{"name":"p","services":{"a":{"ports":[{"published":"9000-9002"},{"published":"8192"},{"published":8192},{"target":1}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if name != "p" || !reflect.DeepEqual(ports, []int{8192, 9000, 9001, 9002}) {
		t.Fatalf("got %q %v", name, ports)
	}
}

func TestParsePortHolders(t *testing.T) {
	got := parsePortHolders("shop-b-backend-1\tshop-b\nlonely\t\n\n")
	want := []PortHolder{{Container: "shop-b-backend-1", Project: "shop-b"}, {Container: "lonely"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

// TestUp_PortHeldByOtherProject_FailsFastNamingHolder: a published host port
// held by another compose project's container fails `system start` before
// compose up, naming the container and its project.
func TestUp_PortHeldByOtherProject_FailsFastNamingHolder(t *testing.T) {
	stubPortSeams(t, portCheckConfig, map[int][]PortHolder{
		8192: {{Container: "shop-agent-b-backend-1", Project: "shop-agent-b"}},
	})
	stubComposeSeams(t,
		func(string, ...string) error { return nil },
		func(string, time.Duration, ...string) error {
			t.Fatal("compose up ran despite the port conflict")
			return nil
		},
		func(SystemEntry, HealthOptions) error { return nil },
	)
	sys := &SystemConfig{Systems: []SystemEntry{{Label: "local", ComposeFile: "docker-compose.yml"}}}
	err := Up(sys, ".", SystemOptions{Restart: true})
	if err == nil {
		t.Fatal("want a port-conflict error")
	}
	for _, want := range []string{"host port 8192 is held by container shop-agent-b-backend-1 (compose project shop-agent-b)", "compose project shop-agent-a"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

// TestCheckHostPorts_FreeOrOwnPortsPass: free ports and ports held by the
// stack's own project raise no error.
func TestCheckHostPorts_FreeOrOwnPortsPass(t *testing.T) {
	queried := stubPortSeams(t, portCheckConfig, map[int][]PortHolder{
		3001: {{Container: "shop-agent-a-frontend-1", Project: "shop-agent-a"}},
	})
	if err := checkHostPorts(SystemEntry{Label: "local", ComposeFile: "c.yml"}, "."); err != nil {
		t.Fatalf("free / own ports must pass, got: %v", err)
	}
	if !reflect.DeepEqual(*queried, []int{3001, 8192}) {
		t.Fatalf("queried %v, want every published port", *queried)
	}
}

func TestCheckHostPorts_NonComposeHolder(t *testing.T) {
	stubPortSeams(t, portCheckConfig, map[int][]PortHolder{8192: {{Container: "manual-nginx"}}})
	err := checkHostPorts(SystemEntry{Label: "local", ComposeFile: "c.yml"}, ".")
	if err == nil || !strings.Contains(err.Error(), "host port 8192 is held by container manual-nginx (not a compose container)") {
		t.Fatalf("got: %v", err)
	}
}

// TestCheckHostPorts_DockerUnavailableSkips: when docker cannot be queried
// the check stays out of the way; compose reports any conflict itself.
func TestCheckHostPorts_DockerUnavailableSkips(t *testing.T) {
	stubPortSeams(t, portCheckConfig, nil)
	containersPublishing = func(string, int) ([]PortHolder, error) { return nil, errors.New("daemon down") }
	if err := checkHostPorts(SystemEntry{ComposeFile: "c.yml"}, "."); err != nil {
		t.Fatalf("got: %v", err)
	}
	composeConfigJSON = func(string, string) ([]byte, error) { return nil, errors.New("daemon down") }
	if err := checkHostPorts(SystemEntry{ComposeFile: "c.yml"}, "."); err != nil {
		t.Fatalf("got: %v", err)
	}
}
