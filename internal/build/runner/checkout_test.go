package runner

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// stubCheckout makes gitCheckout report cwd as the root of a checkout, linked
// (a worktree) or not, and restores it after the test.
func stubCheckout(t *testing.T, linked bool) {
	t.Helper()
	orig := gitCheckout
	t.Cleanup(func() { gitCheckout = orig })
	gitCheckout = func(cwd string) (string, bool, bool, error) { return cwd, linked, true, nil }
}

// stubStackCompose stands in for docker: the compose file's own project name is
// my-shop-stub, and its config resolved under a project name publishes the
// shop stub stack's ports with localhost URLs in the environment.
func stubStackCompose(t *testing.T) *int {
	t.Helper()
	origCfg, origProj, origDir := composeConfigJSON, composeConfigJSONProject, CheckoutStackDir
	t.Cleanup(func() {
		composeConfigJSON, composeConfigJSONProject, CheckoutStackDir = origCfg, origProj, origDir
	})
	calls := 0
	composeConfigJSON = func(string, string) ([]byte, error) {
		calls++
		return []byte(`{"name":"my-shop-stub"}`), nil
	}
	composeConfigJSONProject = func(_, _, project string) ([]byte, error) {
		calls++
		return []byte(`{
  "name": "` + project + `",
  "services": {
    "frontend": {"build": {"context": "/src/frontend"}, "ports": [{"target": 3000, "published": "3112", "protocol": "tcp"}],
      "environment": {"KEYCLOAK_URL": "http://localhost:8192", "BACKEND_API_URL": "http://backend:8081"}},
    "backend": {"image": "my-shop-backend:local", "build": {"context": "/src/backend"}, "container_name": "shop-backend",
      "ports": [{"target": 8081, "published": "8112"}],
      "environment": {"ALLOWED_ORIGINS": "http://localhost:3112,http://frontend:3000", "AUTH_ISSUER_URI": "http://localhost:8192/realms/shop",
        "OTHER": "http://localhost:5432", "OTEL_EXPORTER_OTLP_ENDPOINT": null}},
    "keycloak": {"image": "quay.io/keycloak/keycloak:26.0", "ports": [{"target": 8080, "published": "8192"}],
      "environment": {"KC_HOSTNAME": "http://localhost:8192"}},
    "external-system-stubs": {"image": "wiremock/wiremock:3", "ports": [{"target": 8080, "published": "9112"}]},
    "postgres": {"image": "postgres:17"}
  },
  "volumes": {"postgres-data": {"name": "` + project + `_postgres-data"}}
}`), nil
	}
	dir := t.TempDir()
	CheckoutStackDir = func() (string, error) { return dir, nil }
	return &calls
}

func stubSystems() *SystemConfig {
	return &SystemConfig{Systems: []SystemEntry{{
		Label:         "stub",
		ComposeFile:   "docker-compose.local.stub.yml",
		ContainerName: "my-shop-stub",
		Components: []Component{
			{Name: "Frontend", URL: "http://localhost:3112"},
			{Name: "Backend API", URL: "http://localhost:8112/health"},
			{Name: "Keycloak", URL: "http://localhost:8192/realms/shop", HealthURL: "http://localhost:8192/health/ready"},
			{Name: "Remote", URL: "https://example.com:8112/x"},
		},
		ExternalSystems: []Component{{Name: "ERP API (Stub)", URL: "http://localhost:9112/erp/health"}},
	}}}
}

func TestCheckoutFromRoot_DistinctAndStable(t *testing.T) {
	a := checkoutFromRoot("/work/shop-story-12")
	b := checkoutFromRoot("/work/shop-story-13")
	if a.Suffix == b.Suffix || a.Offset == b.Offset {
		t.Fatalf("two checkouts share a name or offset: %+v %+v", a, b)
	}
	if again := checkoutFromRoot("/work/shop-story-12"); again != a {
		t.Fatalf("not stable: %+v then %+v", a, again)
	}
	for _, c := range []Checkout{a, b} {
		if len(c.Suffix) != 8 || c.Offset < checkoutOffsetMin || c.Offset >= checkoutOffsetMin+checkoutOffsetSpan {
			t.Fatalf("suffix or offset out of range: %+v", c)
		}
	}
}

func TestCheckoutFor(t *testing.T) {
	orig := gitCheckout
	t.Cleanup(func() { gitCheckout = orig })

	gitCheckout = func(string) (string, bool, bool, error) { return "/work/shop", false, true, nil }
	if c, err := CheckoutFor("."); err != nil || !c.IsZero() {
		t.Fatalf("main checkout: %+v, %v", c, err)
	}
	gitCheckout = func(string) (string, bool, bool, error) { return "", false, false, nil }
	if c, err := CheckoutFor("."); err != nil || !c.IsZero() {
		t.Fatalf("no checkout: %+v, %v", c, err)
	}
	gitCheckout = func(string) (string, bool, bool, error) { return "/work/shop-story", true, true, nil }
	if c, err := CheckoutFor("."); err != nil || c.IsZero() || c.Root != "/work/shop-story" {
		t.Fatalf("linked checkout: %+v, %v", c, err)
	}
	gitCheckout = func(string) (string, bool, bool, error) { return "", false, false, errors.New("boom") }
	if _, err := CheckoutFor("."); err == nil {
		t.Fatal("a failing git call must be an error, not the main checkout")
	}
}

// TestGitCheckout_MainAndWorktree runs real git: the main checkout is not
// linked, a `git worktree add` checkout is, and a plain directory is no
// checkout.
func TestGitCheckout_MainAndWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := t.TempDir()
	main := filepath.Join(base, "main")
	wt := filepath.Join(base, "story")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(main, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(main, "init", "-q")
	run(main, "commit", "-q", "--allow-empty", "-m", "init")
	run(main, "worktree", "add", "-q", wt)
	if err := os.MkdirAll(filepath.Join(wt, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, linked, ok, err := gitCheckout(filepath.Join(main, "docker")); err != nil || !ok || linked {
		t.Fatalf("main checkout: linked=%v ok=%v err=%v", linked, ok, err)
	}
	root, linked, ok, err := gitCheckout(filepath.Join(wt, "docker"))
	if err != nil || !ok || !linked {
		t.Fatalf("worktree: linked=%v ok=%v err=%v", linked, ok, err)
	}
	if filepath.Base(root) != "story" {
		t.Fatalf("worktree root = %s", root)
	}
	if _, _, ok, err := gitCheckout(t.TempDir()); err != nil || ok {
		t.Fatalf("plain dir: ok=%v err=%v", ok, err)
	}
}

// TestApplyCheckout_MainCheckoutUnchanged: one checkout keeps today's names
// and ports, and no docker call is made.
func TestApplyCheckout_MainCheckoutUnchanged(t *testing.T) {
	stubCheckout(t, false)
	calls := stubStackCompose(t)
	sys := stubSystems()
	want := stubSystems()
	if err := ApplyCheckout(sys, "/work/shop/docker"); err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(sys)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) || sys.Systems[0].PortOffset != 0 || sys.Systems[0].SourceComposeFile != "" {
		t.Fatalf("main checkout changed:\n got %s\nwant %s", gotJSON, wantJSON)
	}
	if *calls != 0 {
		t.Fatalf("main checkout made %d docker calls", *calls)
	}
}

// generatedStack is what a linked checkout's generated compose file holds.
type generatedStack struct {
	Name     string `json:"name"`
	Services map[string]struct {
		Image         string            `json:"image"`
		ContainerName string            `json:"container_name"`
		Environment   map[string]any    `json:"environment"`
		Ports         []json.RawMessage `json:"ports"`
	} `json:"services"`
}

func applyLinked(t *testing.T, root string) (SystemEntry, generatedStack) {
	t.Helper()
	orig := gitCheckout
	defer func() { gitCheckout = orig }()
	gitCheckout = func(string) (string, bool, bool, error) { return root, true, true, nil }
	sys := stubSystems()
	if err := ApplyCheckout(sys, filepath.Join(root, "docker")); err != nil {
		t.Fatal(err)
	}
	s := sys.Systems[0]
	data, err := os.ReadFile(s.ComposeFile)
	if err != nil {
		t.Fatalf("generated compose file: %v", err)
	}
	var gen generatedStack
	if err := json.Unmarshal(data, &gen); err != nil {
		t.Fatalf("generated compose file is not valid: %v\n%s", err, data)
	}
	return s, gen
}

// TestApplyCheckout_TwoCheckoutsGetDistinctNamesAndPorts: two linked
// checkouts of one project get their own compose project name, host ports,
// probe URLs, container and image names.
func TestApplyCheckout_TwoCheckoutsGetDistinctNamesAndPorts(t *testing.T) {
	stubStackCompose(t)
	a, genA := applyLinked(t, "/work/shop-story-12")
	b, genB := applyLinked(t, "/work/shop-story-13")
	coA, coB := checkoutFromRoot("/work/shop-story-12"), checkoutFromRoot("/work/shop-story-13")

	if genA.Name != "my-shop-stub-"+coA.Suffix || genB.Name != "my-shop-stub-"+coB.Suffix || genA.Name == genB.Name {
		t.Fatalf("project names: %q, %q", genA.Name, genB.Name)
	}
	if a.ContainerName != genA.Name || b.ContainerName != genB.Name {
		t.Fatalf("container name prefix: %q, %q", a.ContainerName, b.ContainerName)
	}
	if a.ComposeFile == b.ComposeFile || a.SourceComposeFile != filepath.Join("/work/shop-story-12/docker", "docker-compose.local.stub.yml") {
		t.Fatalf("compose files: %q %q (source %q)", a.ComposeFile, b.ComposeFile, a.SourceComposeFile)
	}
	if a.PortOffset != coA.Offset || b.PortOffset != coB.Offset {
		t.Fatalf("offsets: %d %d", a.PortOffset, b.PortOffset)
	}

	for _, tc := range []struct {
		s   SystemEntry
		gen generatedStack
		off int
	}{{a, genA, coA.Offset}, {b, genB, coB.Offset}} {
		port := func(p int) string { return strconv.Itoa(p + tc.off) }
		_, published, err := publishedPorts(mustJSON(t, tc.gen))
		if err != nil {
			t.Fatal(err)
		}
		want := []int{3112 + tc.off, 8112 + tc.off, 8192 + tc.off, 9112 + tc.off}
		if len(published) != 4 || published[0] != want[0] || published[1] != want[1] || published[2] != want[2] || published[3] != want[3] {
			t.Fatalf("published ports = %v, want %v", published, want)
		}
		if got := tc.s.Components[0].URL; got != "http://localhost:"+port(3112) {
			t.Errorf("frontend URL = %s", got)
		}
		if got := tc.s.Components[1].URL; got != "http://localhost:"+port(8112)+"/health" {
			t.Errorf("backend URL = %s", got)
		}
		if got := tc.s.Components[2].HealthURL; got != "http://localhost:"+port(8192)+"/health/ready" {
			t.Errorf("keycloak health URL = %s", got)
		}
		if got := tc.s.Components[3].URL; got != "https://example.com:8112/x" {
			t.Errorf("a non-loopback URL changed: %s", got)
		}
		if got := tc.s.ExternalSystems[0].URL; got != "http://localhost:"+port(9112)+"/erp/health" {
			t.Errorf("ERP URL = %s", got)
		}
		be := tc.gen.Services["backend"]
		if be.Environment["ALLOWED_ORIGINS"] != "http://localhost:"+port(3112)+",http://frontend:3000" ||
			be.Environment["AUTH_ISSUER_URI"] != "http://localhost:"+port(8192)+"/realms/shop" ||
			be.Environment["OTHER"] != "http://localhost:5432" {
			t.Errorf("backend environment = %v", be.Environment)
		}
		if tc.gen.Services["keycloak"].Environment["KC_HOSTNAME"] != "http://localhost:"+port(8192) {
			t.Errorf("keycloak environment = %v", tc.gen.Services["keycloak"].Environment)
		}
		suffix := strings.TrimPrefix(tc.gen.Name, "my-shop-stub-")
		if be.Image != "my-shop-backend-"+suffix+":local" || be.ContainerName != "shop-backend-"+suffix {
			t.Errorf("backend image %q, container %q", be.Image, be.ContainerName)
		}
		if tc.gen.Services["keycloak"].Image != "quay.io/keycloak/keycloak:26.0" {
			t.Errorf("a pulled image was renamed: %q", tc.gen.Services["keycloak"].Image)
		}
	}
}

func TestApplyCheckout_ComposeConfigErrorFails(t *testing.T) {
	stubCheckout(t, true)
	stubStackCompose(t)
	composeConfigJSONProject = func(string, string, string) ([]byte, error) { return nil, errors.New("daemon down") }
	err := ApplyCheckout(stubSystems(), "/work/shop-story/docker")
	if err == nil || !strings.Contains(err.Error(), "daemon down") || !strings.Contains(err.Error(), "system stub") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckoutComposeConfig_PortAboveRangeFails(t *testing.T) {
	cfg := []byte(`{"services":{"web":{"ports":[{"target":80,"published":"60000"}]}}}`)
	if _, _, err := checkoutComposeConfig(cfg, "p", Checkout{Suffix: "x", Offset: 10000}); err == nil {
		t.Fatal("a port above 65535 must fail")
	}
	cfg = []byte(`{"services":{"web":{"ports":[{"target":80,"published":"9000-9002"}]}}}`)
	out, published, err := checkoutComposeConfig(cfg, "p", Checkout{Suffix: "x", Offset: 10000})
	if err != nil || !published[9001] || !strings.Contains(string(out), `"19000-19002"`) {
		t.Fatalf("range: %v %v\n%s", published, err, out)
	}
}

func TestExportCheckoutURLs(t *testing.T) {
	t.Setenv("BACKEND_API_URL_STUB", "")
	t.Setenv("ERP_API_STUB_URL_STUB", "")
	t.Setenv("FRONTEND_URL_STUB", "http://override:1")
	t.Setenv("BACKEND_API_URL_REAL", "")
	sys := &SystemConfig{Systems: []SystemEntry{
		{Label: "stub", PortOffset: 20000, Components: []Component{
			{Name: "Frontend", URL: "http://localhost:23112"},
			{Name: "Backend API", URL: "http://localhost:28112/health"},
		}, ExternalSystems: []Component{{Name: "ERP API (Stub)", URL: "http://localhost:29112/erp/health"}}},
		{Label: "real", Components: []Component{{Name: "Backend API", URL: "http://localhost:8111/health"}}},
	}}
	exportCheckoutURLs(sys)
	for key, want := range map[string]string{
		"BACKEND_API_URL_STUB":  "http://localhost:28112",
		"ERP_API_STUB_URL_STUB": "http://localhost:29112",
		"FRONTEND_URL_STUB":     "http://override:1",
		"BACKEND_API_URL_REAL":  "",
	} {
		if got := os.Getenv(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestSuffixImage(t *testing.T) {
	for in, want := range map[string]string{
		"shop-backend:local":           "shop-backend-ab:local",
		"shop-backend":                 "shop-backend-ab",
		"localhost:5000/shop:1":        "localhost:5000/shop-ab:1",
		"localhost:5000/shop":          "localhost:5000/shop-ab",
		"shop@sha256:0123":             "shop-ab@sha256:0123",
		"registry/shop:local@sha256:1": "registry/shop-ab:local@sha256:1",
	} {
		if got := suffixImage(in, "ab"); got != want {
			t.Errorf("suffixImage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStrayContainers(t *testing.T) {
	out := "a1\tmy-shop-stub\nb2\tmy-shop-stub-ab12cd34\nc3\t\n\n"
	got := strayContainers(out, "my-shop-stub")
	if strings.Join(got, ",") != "a1,c3" {
		t.Fatalf("got %v: another checkout's stack must be left alone", got)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
