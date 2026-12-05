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

// PortHolder is a running container that publishes a host port.
type PortHolder struct {
	Container string
	Project   string // compose project, empty for a container not made by compose
}

// Seam over the `docker ps` query of checkHostPorts (the compose config comes
// from the composeConfigJSON seam), so it is unit-testable without a daemon.
var (
	// containersPublishing lists the running containers that publish the given
	// host port: `docker ps --filter publish=<port>`, reading each container's
	// compose project from its com.docker.compose.project label.
	containersPublishing = func(cwd string, port int) ([]PortHolder, error) {
		out, err := dockerCaptureChecked(cwd, "ps", "--filter", "publish="+strconv.Itoa(port),
			"--format", `{{.Names}}\t{{.Label "`+composeProjectLabel+`"}}`)
		if err != nil {
			return nil, err
		}
		return parsePortHolders(out), nil
	}
)

func parsePortHolders(out string) []PortHolder {
	var holders []PortHolder
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, project, _ := strings.Cut(line, "\t")
		holders = append(holders, PortHolder{Container: strings.TrimSpace(name), Project: strings.TrimSpace(project)})
	}
	return holders
}

// composeConfig is the slice of `docker compose config --format json` the port
// check reads: the project name and each service's published host ports.
type composeConfig struct {
	Name     string `json:"name"`
	Services map[string]struct {
		Ports []struct {
			Published json.RawMessage `json:"published"`
		} `json:"ports"`
	} `json:"services"`
}

// publishedPorts parses the compose config and returns its project name and the
// sorted, de-duplicated host ports its services publish. A port range
// ("8000-8010") contributes every port in it; unparsable values are skipped.
func publishedPorts(configJSON []byte) (string, []int, error) {
	var cfg composeConfig
	if err := json.Unmarshal(configJSON, &cfg); err != nil {
		return "", nil, fmt.Errorf("parse compose config: %w", err)
	}
	seen := map[int]bool{}
	for _, svc := range cfg.Services {
		for _, p := range svc.Ports {
			raw := strings.Trim(strings.TrimSpace(string(p.Published)), `"`)
			if raw == "" || raw == "null" {
				continue
			}
			lo, hi, isRange := strings.Cut(raw, "-")
			from, err := strconv.Atoi(lo)
			if err != nil {
				continue
			}
			to := from
			if isRange {
				if to, err = strconv.Atoi(hi); err != nil || to < from || to-from > 1000 {
					continue
				}
			}
			for port := from; port <= to; port++ {
				seen[port] = true
			}
		}
	}
	ports := make([]int, 0, len(seen))
	for port := range seen {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	return cfg.Name, ports, nil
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
	project, ports, err := publishedPorts(cfg)
	if err != nil {
		return nil
	}
	var conflicts []string
	for _, port := range ports {
		holders, err := containersPublishing(cwd, port)
		if err != nil {
			return nil
		}
		for _, h := range holders {
			if project != "" && h.Project == project {
				continue
			}
			owner := "not a compose container"
			if h.Project != "" {
				owner = "compose project " + h.Project
			}
			conflicts = append(conflicts, fmt.Sprintf("host port %d is held by container %s (%s)", port, h.Container, owner))
		}
	}
	if len(conflicts) == 0 {
		return nil
	}
	return fmt.Errorf("system %s: cannot start compose project %s: %s; stop the other stack (e.g. `docker compose -p <project> down`) or change the published port",
		s.Label, project, strings.Join(conflicts, "; "))
}
