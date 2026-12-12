package runner

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// One stack per checkout (optivem/gh-optivem#333): two checkouts of one
// project (e.g. a story worktree each) must be able to run their stacks at the
// same time. The main checkout keeps the compose project names and host ports
// of its compose files; a linked git worktree gets its own:
//
//   - compose project name `<name>-<suffix>`, so its containers, volumes,
//     networks, stack lock and owner record are its own;
//   - host-port offset added to every published port, to the localhost URLs in
//     the services' environment (issuer, CORS origins, ...) and to the
//     systems.yaml probe URLs;
//   - container_name and the image name of every built service get the suffix,
//     so one checkout's build never replaces the image another one runs.
//
// The compose files themselves are not changed: the runner writes a generated
// compose file per system (the resolved `docker compose config` with the
// changes above; it may hold values interpolated from the environment, so it
// is readable by its owner only) under CheckoutStackDir and points SystemEntry.ComposeFile at
// it. Both suffix and offset derive from the checkout's root path, so they are
// the same on every run of that checkout.

// Checkout is the stack identity of one checkout. The zero value is the main
// checkout (or no git checkout at all): today's names and ports.
type Checkout struct {
	Root   string // checkout root (git toplevel); empty for the zero value
	Suffix string // appended to compose project, container and image names
	Offset int    // added to every published host port
}

// IsZero reports whether the checkout keeps the compose files' own names and
// ports.
func (c Checkout) IsZero() bool { return c.Offset == 0 }

// Port offsets fall in [checkoutOffsetMin, checkoutOffsetMin+checkoutOffsetSpan),
// so an offset port of a base port below 10000 (every shop stack) never lands
// on a main checkout's port, and stays below 65000. A collision between two
// worktrees is possible but rare, and the host-port check names it before
// `docker compose up`.
const (
	checkoutOffsetMin  = 10000
	checkoutOffsetSpan = 45000
)

// checkoutFromRoot derives the stack identity of a linked checkout from its root.
func checkoutFromRoot(root string) Checkout {
	sum := sha256.Sum256([]byte(filepath.ToSlash(filepath.Clean(root))))
	return Checkout{
		Root:   root,
		Suffix: hex.EncodeToString(sum[:4]),
		Offset: checkoutOffsetMin + int(binary.BigEndian.Uint32(sum[4:8])%checkoutOffsetSpan),
	}
}

// gitCheckout reports the checkout root of cwd and whether it is a linked
// worktree (its git dir differs from the common git dir). ok is false when cwd
// is not inside a git checkout, or git is not installed. A var so tests need no
// git repository.
var gitCheckout = func(cwd string) (root string, linked, ok bool, err error) {
	cmd := exec.Command("git", "-C", cwd, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	if runErr != nil {
		if errors.Is(runErr, exec.ErrNotFound) || strings.Contains(stderr.String(), "not a git repository") {
			return "", false, false, nil
		}
		return "", false, false, fmt.Errorf("git rev-parse in %s: %w\nstderr:\n%s", cwd, runErr, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
	if len(lines) != 3 {
		return "", false, false, fmt.Errorf("git rev-parse in %s: expected toplevel, git dir and common git dir, got %q", cwd, string(out))
	}
	return lines[0], filepath.Clean(lines[1]) != filepath.Clean(lines[2]), true, nil
}

// CheckoutFor returns the stack identity of the checkout holding cwd: the zero
// Checkout for a main checkout or no checkout, a suffix and port offset for a
// linked worktree. A failing git call is an error, never "main checkout".
func CheckoutFor(cwd string) (Checkout, error) {
	root, linked, ok, err := gitCheckout(cwd)
	if err != nil {
		return Checkout{}, err
	}
	if !ok || !linked {
		return Checkout{}, nil
	}
	return checkoutFromRoot(root), nil
}

// CheckoutStackDir returns where the generated per-checkout compose files are
// written. The CLI points it at its state dir; unset, the user cache dir.
var CheckoutStackDir func() (string, error)

func checkoutStackDir() (string, error) {
	if CheckoutStackDir != nil {
		return CheckoutStackDir()
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate a directory for the generated compose files: %w", err)
	}
	return filepath.Join(dir, "gh-optivem", "stacks"), nil
}

// composeConfigJSONProject is composeConfigJSON resolved under another compose
// project name, so volume and network names come out scoped to that project.
var composeConfigJSONProject = func(composeFile, cwd, project string) ([]byte, error) {
	out, err := dockerCaptureChecked(cwd, "compose", "-p", project, "-f", composeFile, "config", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("read compose config for %s: %w", composeFile, err)
	}
	return []byte(out), nil
}

// ApplyCheckout points every system of sys at its own stack when cwd (the
// directory the compose files are resolved against) is in a linked worktree:
// see Checkout. In the main checkout, or outside git, it changes nothing and
// calls no docker. sys is changed in place.
func ApplyCheckout(sys *SystemConfig, cwd string) error {
	co, err := CheckoutFor(cwd)
	if err != nil {
		return fmt.Errorf("work out this checkout's stack: %w", err)
	}
	if co.IsZero() {
		return nil
	}
	dir, err := checkoutStackDir()
	if err != nil {
		return err
	}
	for i := range sys.Systems {
		if err := applyCheckoutToEntry(&sys.Systems[i], cwd, co, dir); err != nil {
			return err
		}
	}
	return nil
}

func applyCheckoutToEntry(s *SystemEntry, cwd string, co Checkout, dir string) error {
	base := ComposeProjectName(*s, cwd)
	if base == "" {
		return fmt.Errorf("system %s: could not work out the compose project name of %s", s.Label, s.ComposeFile)
	}
	project := base + "-" + co.Suffix
	cfg, err := composeConfigJSONProject(s.ComposeFile, cwd, project)
	if err != nil {
		return fmt.Errorf("system %s: %w", s.Label, err)
	}
	out, published, err := checkoutComposeConfig(cfg, project, co)
	if err != nil {
		return fmt.Errorf("system %s: %w", s.Label, err)
	}
	stackDir := filepath.Join(dir, project)
	if err := os.MkdirAll(stackDir, 0o700); err != nil {
		return fmt.Errorf("system %s: create %s: %w", s.Label, stackDir, err)
	}
	path := filepath.Join(stackDir, unsafeFileChars.ReplaceAllString(s.Label, "_")+".compose.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		return fmt.Errorf("system %s: write %s: %w", s.Label, path, err)
	}
	source := s.ComposeFile
	if !filepath.IsAbs(source) {
		source = filepath.Join(cwd, source)
	}
	s.SourceComposeFile = source
	s.ComposeFile = path
	s.ContainerName = project
	s.PortOffset = co.Offset
	for j := range s.Components {
		offsetComponent(&s.Components[j], published, co.Offset)
	}
	for j := range s.ExternalSystems {
		offsetComponent(&s.ExternalSystems[j], published, co.Offset)
	}
	fmt.Fprintf(os.Stdout, "Checkout %s: system %s runs as compose project %s, host ports +%d\n", co.Root, s.Label, project, co.Offset)
	return nil
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// checkoutComposeConfig rewrites a resolved compose config (`docker compose
// config --format json`, already under the checkout's project name) for a
// linked checkout: the project name, every published host port plus the
// offset, localhost:<published port> in environment values, container_name and
// built image names with the suffix. It returns the new config and the set of
// the original published ports (for the probe URLs).
func checkoutComposeConfig(cfgJSON []byte, project string, co Checkout) ([]byte, map[int]bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(cfgJSON, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse compose config: %w", err)
	}
	doc["name"] = project
	services, _ := doc["services"].(map[string]any)
	published := map[int]bool{}
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		svc, ok := services[name].(map[string]any)
		if !ok {
			continue
		}
		if err := offsetServicePorts(name, svc, co.Offset, published); err != nil {
			return nil, nil, err
		}
		if cn, ok := svc["container_name"].(string); ok && cn != "" {
			svc["container_name"] = cn + "-" + co.Suffix
		}
		if img, ok := svc["image"].(string); ok && img != "" && svc["build"] != nil {
			svc["image"] = suffixImage(img, co.Suffix)
		}
	}
	for _, name := range names {
		if svc, ok := services[name].(map[string]any); ok {
			offsetServiceEnv(svc, published, co.Offset)
		}
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("write compose config: %w", err)
	}
	return out, published, nil
}

// offsetServicePorts adds offset to every published host port of one service
// (long-form ports entries, as `docker compose config` writes them; a range
// "8000-8010" moves as a whole) and records the original ports in published.
func offsetServicePorts(service string, svc map[string]any, offset int, published map[int]bool) error {
	ports, _ := svc["ports"].([]any)
	for _, p := range ports {
		entry, ok := p.(map[string]any)
		if !ok {
			continue
		}
		raw := strings.Trim(strings.TrimSpace(fmt.Sprint(entry["published"])), `"`)
		if entry["published"] == nil || raw == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(raw, "-")
		from, err := strconv.Atoi(lo)
		if err != nil {
			return fmt.Errorf("service %s: published port %q is not a number", service, raw)
		}
		to := from
		if isRange {
			if to, err = strconv.Atoi(hi); err != nil || to < from {
				return fmt.Errorf("service %s: published port range %q is not valid", service, raw)
			}
		}
		if to+offset > 65535 {
			return fmt.Errorf("service %s: published port %d plus this checkout's offset %d is above 65535", service, to, offset)
		}
		for port := from; port <= to; port++ {
			published[port] = true
		}
		if isRange {
			entry["published"] = fmt.Sprintf("%d-%d", from+offset, to+offset)
		} else {
			entry["published"] = strconv.Itoa(from + offset)
		}
	}
	return nil
}

// localPortRef matches a loopback host and port in a URL-ish value.
var localPortRef = regexp.MustCompile(`\b(localhost|127\.0\.0\.1):(\d+)\b`)

// offsetServiceEnv adds offset to localhost:<port> in the service's
// environment values when the port is one the stack publishes, so URLs the
// browser or the tests see (token issuer, CORS origins, Keycloak hostname)
// match the offset ports. Ports the stack does not publish are left alone.
func offsetServiceEnv(svc map[string]any, published map[int]bool, offset int) {
	env, ok := svc["environment"].(map[string]any)
	if !ok {
		return
	}
	for k, v := range env {
		s, ok := v.(string)
		if !ok {
			continue
		}
		env[k] = localPortRef.ReplaceAllStringFunc(s, func(m string) string {
			sub := localPortRef.FindStringSubmatch(m)
			port, err := strconv.Atoi(sub[2])
			if err != nil || !published[port] {
				return m
			}
			return sub[1] + ":" + strconv.Itoa(port+offset)
		})
	}
}

// suffixImage adds suffix to an image's name, keeping its tag or digest:
// "shop-backend:local" → "shop-backend-ab12cd34:local".
func suffixImage(image, suffix string) string {
	name, rest := image, ""
	if i := strings.Index(image, "@"); i >= 0 {
		name, rest = image[:i], image[i:]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, rest = name[:i], name[i:]+rest
	}
	return name + "-" + suffix + rest
}

// offsetComponent adds offset to the port of a component's URL and health URL
// when it is a loopback URL on a port the stack publishes.
func offsetComponent(c *Component, published map[int]bool, offset int) {
	c.URL = offsetURL(c.URL, published, offset)
	c.HealthURL = offsetURL(c.HealthURL, published, offset)
}

func offsetURL(raw string, published map[int]bool, offset int) string {
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return raw
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || !published[port] {
		return raw
	}
	u.Host = net.JoinHostPort(host, strconv.Itoa(port+offset))
	return u.String()
}

// exportCheckoutURLs sets <NAME>_URL_<LABEL> (upper-case, non-alphanumerics to
// `_`, like KEYCLOAK_URL_<LABEL>) to the origin of every component and external
// system URL of a system that runs with a port offset, so the system-test
// suites of a linked checkout reach their own stack. Nothing is exported for a
// system without an offset (the main checkout, CI), and a value already in the
// environment wins.
func exportCheckoutURLs(sys *SystemConfig) {
	for _, s := range sys.Systems {
		if s.PortOffset == 0 {
			continue
		}
		label := envKeyPart(s.Label)
		for _, c := range append(append([]Component{}, s.Components...), s.ExternalSystems...) {
			u, err := url.Parse(c.URL)
			if err != nil || u.Scheme == "" || u.Host == "" {
				continue
			}
			key := envKeyPart(c.Name) + "_URL_" + label
			if os.Getenv(key) == "" {
				os.Setenv(key, u.Scheme+"://"+u.Host)
			}
		}
	}
}

// envKeyPart is a name as an environment variable part: upper-case,
// non-alphanumerics to `_`, no leading or trailing `_`.
func envKeyPart(name string) string {
	return strings.Trim(strings.ToUpper(nonAlnum.ReplaceAllString(name, "_")), "_")
}
