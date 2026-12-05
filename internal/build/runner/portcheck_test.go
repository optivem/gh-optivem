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

func stubPortSeams(t *testing.T, cfg string, holders []PortHolder) *int {
	t.Helper()
	origCfg, origPs := composeConfigJSON, runningContainers
	t.Cleanup(func() { composeConfigJSON, runningContainers = origCfg, origPs })
	composeConfigJSON = func(string, string) ([]byte, error) { return []byte(cfg), nil }
	calls := 0
	runningContainers = func(string) ([]PortHolder, error) {
		calls++
		return holders, nil
	}
	return &calls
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
	out := "abc\tshop-b-backend-1\t0.0.0.0:8192->8080/tcp, [::]:8192->8080/tcp\tshop-b\n" +
		"def\tlonely\t5432/tcp\t\n" +
		"ghi\tranged\t:::9000-9002->9000-9002/tcp, 127.0.0.1:15432->5432/tcp\tp\n\n"
	got := parsePortHolders(out)
	want := []PortHolder{
		{Container: "shop-b-backend-1", Project: "shop-b", HostPorts: []int{8192}},
		{Container: "lonely"},
		{Container: "ranged", Project: "p", HostPorts: []int{9000, 9001, 9002, 15432}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestParseHostPortsIPv6(t *testing.T) {
	if got := parseHostPorts("[::1]:8443->443/tcp, :::3001->80/tcp"); !reflect.DeepEqual(got, []int{8443, 3001}) {
		t.Fatalf("got %v", got)
	}
}

// TestCheckHostPorts_MatchesHostNotContainerPort: a container whose
// container-side port equals our host port does not conflict, and a container
// publishing our host port from a different container port does.
func TestCheckHostPorts_MatchesHostNotContainerPort(t *testing.T) {
	stubPortSeams(t, portCheckConfig, parsePortHolders(
		"1\tother-db\t0.0.0.0:15432->8192/tcp\tother\n"+ // container port 8192, host 15432: no conflict
			"2\tother-web\t0.0.0.0:3001->80/tcp\tother\n")) // host 3001 from container 80: conflict
	err := checkHostPorts(SystemEntry{Label: "local", ComposeFile: "c.yml"}, ".")
	if err == nil || !strings.Contains(err.Error(), "host port 3001 is held by container other-web (compose project other)") {
		t.Fatalf("got: %v", err)
	}
	if strings.Contains(err.Error(), "other-db") || strings.Contains(err.Error(), "8192") {
		t.Fatalf("container-side port must not count: %v", err)
	}
}

// TestCheckHostPorts_RangeHolder: a holder publishing a host range covering
// one of our ports conflicts; one docker call per check.
func TestCheckHostPorts_RangeHolder(t *testing.T) {
	calls := stubPortSeams(t, `{"name":"a","services":{"s":{"ports":[{"published":"9000-9010"}]}}}`,
		parsePortHolders("1\tr\t0.0.0.0:9005-9006->9005-9006/tcp\tb\n"))
	err := checkHostPorts(SystemEntry{Label: "local", ComposeFile: "c.yml"}, ".")
	if err == nil || !strings.Contains(err.Error(), "host port 9005 is held by container r") || !strings.Contains(err.Error(), "host port 9006") {
		t.Fatalf("got: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("docker ps calls = %d, want 1", *calls)
	}
}

// TestUp_PortHeldByOtherProject_FailsFastNamingHolder: a published host port
// held by another compose project's container fails `system start` before
// compose up, naming the container and its project.
func TestUp_PortHeldByOtherProject_FailsFastNamingHolder(t *testing.T) {
	stubPortSeams(t, portCheckConfig, []PortHolder{
		{Container: "shop-agent-b-backend-1", Project: "shop-agent-b", HostPorts: []int{8192}},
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
	calls := stubPortSeams(t, portCheckConfig, []PortHolder{
		{Container: "shop-agent-a-frontend-1", Project: "shop-agent-a", HostPorts: []int{3001}},
		{Container: "unrelated", Project: "x", HostPorts: []int{5000}},
	})
	if err := checkHostPorts(SystemEntry{Label: "local", ComposeFile: "c.yml"}, "."); err != nil {
		t.Fatalf("free / own ports must pass, got: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("docker ps calls = %d, want 1", *calls)
	}
}

func TestCheckHostPorts_NonComposeHolder(t *testing.T) {
	stubPortSeams(t, portCheckConfig, []PortHolder{{Container: "manual-nginx", HostPorts: []int{8192}}})
	err := checkHostPorts(SystemEntry{Label: "local", ComposeFile: "c.yml"}, ".")
	if err == nil || !strings.Contains(err.Error(), "host port 8192 is held by container manual-nginx (not a compose container)") {
		t.Fatalf("got: %v", err)
	}
}

// TestCheckHostPorts_DockerUnavailableSkips: when docker cannot be queried
// the check stays out of the way; compose reports any conflict itself.
func TestCheckHostPorts_DockerUnavailableSkips(t *testing.T) {
	stubPortSeams(t, portCheckConfig, nil)
	runningContainers = func(string) ([]PortHolder, error) { return nil, errors.New("daemon down") }
	if err := checkHostPorts(SystemEntry{ComposeFile: "c.yml"}, "."); err != nil {
		t.Fatalf("got: %v", err)
	}
	composeConfigJSON = func(string, string) ([]byte, error) { return nil, errors.New("daemon down") }
	if err := checkHostPorts(SystemEntry{ComposeFile: "c.yml"}, "."); err != nil {
		t.Fatalf("got: %v", err)
	}
}
