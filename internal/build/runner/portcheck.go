package runner

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// composeProjectLabel is the label Docker Compose puts on every container it
// creates, naming the compose project the container belongs to.
const composeProjectLabel = "com.docker.compose.project"

// PortHolder is a running container and the host ports it publishes.
type PortHolder struct {
	Container string
	Project   string // compose project, empty for a container not made by compose
	HostPorts []int  // published TCP host ports (an entry without a protocol counts as TCP)
	UDPPorts  []int  // published UDP host ports
}

// Seam over the `docker ps` query of checkHostPorts (the compose config comes
// from the composeConfigJSON seam), so it is unit-testable without a daemon.
var (
	// runningContainers lists every running container once with its published
	// host ports (the host side of each `ip:HOST->CPORT/proto` entry of
	// docker ps's Ports column) and its com.docker.compose.project label.
	// `docker ps --filter publish=` is not used: it matches the container-side
	// port, not the host port.
	runningContainers = func(cwd string) ([]PortHolder, error) {
		out, err := dockerCaptureChecked(cwd, "ps", "--format",
			`{{.ID}}\t{{.Names}}\t{{.Ports}}\t{{.Label "`+composeProjectLabel+`"}}`)
		if err != nil {
			return nil, err
		}
		return parsePortHolders(out), nil
	}
)

// parsePortHolders parses `docker ps --format '{{.ID}}\t{{.Names}}\t{{.Ports}}\t{{.Label ...}}'`.
func parsePortHolders(out string) []PortHolder {
	var holders []PortHolder
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
		for len(fields) < 4 {
			fields = append(fields, "")
		}
		tcp, udp := parseHostPorts(fields[2])
		holders = append(holders, PortHolder{
			Container: strings.TrimSpace(fields[1]),
			Project:   strings.TrimSpace(fields[3]),
			HostPorts: tcp,
			UDPPorts:  udp,
		})
	}
	return holders
}

// parseHostPorts returns the host ports of a docker ps Ports column, e.g.
// "0.0.0.0:8192->8080/tcp, [::]:8192->8080/tcp, :::9000-9001->9000-9001/tcp,
// 5432/tcp" gives TCP 8192, 9000, 9001 (an entry without "->" is not
// published). Entries ending in /udp are returned separately as udp; an entry
// without a protocol counts as TCP.
func parseHostPorts(col string) (tcp, udp []int) {
	seenTCP := map[int]bool{}
	seenUDP := map[int]bool{}
	for _, entry := range strings.Split(col, ",") {
		host, target, published := strings.Cut(strings.TrimSpace(entry), "->")
		if !published {
			continue
		}
		seen, ports := seenTCP, &tcp
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(target)), "/udp") {
			seen, ports = seenUDP, &udp
		}
		if i := strings.LastIndexByte(host, ':'); i >= 0 {
			host = host[i+1:]
		}
		for _, p := range expandPortRange(host) {
			if !seen[p] {
				seen[p] = true
				*ports = append(*ports, p)
			}
		}
	}
	return tcp, udp
}

// expandPortRange parses "8192" or "9000-9002"; invalid or huge ranges give nil.
func expandPortRange(raw string) []int {
	lo, hi, isRange := strings.Cut(strings.TrimSpace(raw), "-")
	from, err := strconv.Atoi(lo)
	if err != nil {
		return nil
	}
	to := from
	if isRange {
		if to, err = strconv.Atoi(hi); err != nil || to < from || to-from > 1000 {
			return nil
		}
	}
	out := make([]int, 0, to-from+1)
	for p := from; p <= to; p++ {
		out = append(out, p)
	}
	return out
}

// composeConfig is the slice of `docker compose config --format json` the port
// check reads: the project name and each service's published host ports.
type composeConfig struct {
	Name     string `json:"name"`
	Services map[string]struct {
		Ports []struct {
			Published json.RawMessage `json:"published"`
			Protocol  string          `json:"protocol"`
		} `json:"ports"`
	} `json:"services"`
}

// publishedPorts parses the compose config and returns its project name and the
// sorted, de-duplicated host ports its services publish. A port range
// ("8000-8010") contributes every port in it; unparsable values are skipped.
func publishedPorts(configJSON []byte) (string, []int, error) {
	name, tcp, udp, err := publishedPortsByProto(configJSON)
	if err != nil {
		return "", nil, err
	}
	seen := map[int]bool{}
	var all []int
	for _, p := range append(append([]int{}, tcp...), udp...) {
		if !seen[p] {
			seen[p] = true
			all = append(all, p)
		}
	}
	sort.Ints(all)
	return name, all, nil
}

// publishedPortsByProto is publishedPorts split by protocol: a port without a
// protocol in the compose config is TCP.
func publishedPortsByProto(configJSON []byte) (name string, tcp, udp []int, err error) {
	var cfg composeConfig
	if err := json.Unmarshal(configJSON, &cfg); err != nil {
		return "", nil, nil, fmt.Errorf("parse compose config: %w", err)
	}
	seenTCP := map[int]bool{}
	seenUDP := map[int]bool{}
	for _, svc := range cfg.Services {
		for _, p := range svc.Ports {
			raw := strings.Trim(strings.TrimSpace(string(p.Published)), `"`)
			if raw == "" || raw == "null" {
				continue
			}
			seen := seenTCP
			if strings.EqualFold(p.Protocol, "udp") {
				seen = seenUDP
			}
			for _, port := range expandPortRange(raw) {
				seen[port] = true
			}
		}
	}
	collect := func(m map[int]bool) []int {
		out := make([]int, 0, len(m))
		for port := range m {
			out = append(out, port)
		}
		sort.Ints(out)
		return out
	}
	return cfg.Name, collect(seenTCP), collect(seenUDP), nil
}

// checkHostPorts fails fast, before `docker compose up`, when a host port the
// stack publishes is already held by a container of another compose project
// (e.g. a second agent's stack on the same docker host), naming the container
// and its project. A port held by the stack's own project is fine (compose
// recreates it), and a free port is not reported. When the compose config or
// docker cannot be queried the check is skipped: compose's own error still
// reports a conflict.
func checkHostPorts(s SystemEntry, cwd string) error {
	cfg, err := composeConfigJSON(s.ComposeFile, cwd)
	if err != nil {
		return nil
	}
	project, tcpPorts, udpPorts, err := publishedPortsByProto(cfg)
	if err != nil {
		return nil
	}
	if len(tcpPorts)+len(udpPorts) == 0 {
		return nil
	}
	holders, err := runningContainers(cwd)
	if err != nil {
		return nil
	}
	wantedTCP, wantedUDP := portSet(tcpPorts), portSet(udpPorts)
	var conflicts []string
	for _, h := range holders {
		if project != "" && h.Project == project {
			continue
		}
		conflicts = append(conflicts, holderConflicts(h, wantedTCP, wantedUDP)...)
	}
	if len(conflicts) == 0 {
		return nil
	}
	return fmt.Errorf("system %s: cannot start compose project %s: %s; stop the other stack (e.g. `docker compose -p <project> down`) or change the published port",
		s.Label, project, strings.Join(conflicts, "; "))
}

// portSet turns a port list into a set.
func portSet(ports []int) map[int]bool {
	set := make(map[int]bool, len(ports))
	for _, p := range ports {
		set[p] = true
	}
	return set
}

// holderConflicts lists the wanted host ports the container holds. A TCP and a
// UDP socket may share a port number, so each protocol is compared only with
// the same protocol.
func holderConflicts(h PortHolder, wantedTCP, wantedUDP map[int]bool) []string {
	owner := "not a compose container"
	if h.Project != "" {
		owner = "compose project " + h.Project
	}
	var conflicts []string
	for _, port := range h.HostPorts {
		if wantedTCP[port] {
			conflicts = append(conflicts, fmt.Sprintf("host port %d is held by container %s (%s)", port, h.Container, owner))
		}
	}
	for _, port := range h.UDPPorts {
		if wantedUDP[port] {
			conflicts = append(conflicts, fmt.Sprintf("host port %d (udp) is held by container %s (%s)", port, h.Container, owner))
		}
	}
	return conflicts
}

// ProjectRunning reports whether any container of the compose project is
// running. A failed docker query is an error, never "not running": callers use
// this to decide whether a stack's owner record is stale.
func ProjectRunning(project, cwd string) (bool, error) {
	holders, err := runningContainers(cwd)
	if err != nil {
		return false, fmt.Errorf("query running containers: %w", err)
	}
	for _, h := range holders {
		if h.Project == project {
			return true, nil
		}
	}
	return false, nil
}
