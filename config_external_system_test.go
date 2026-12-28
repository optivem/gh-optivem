package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// externalSystemConfig is a valid monolith config whose external-systems:
// registry holds erp.
const externalSystemConfig = `schema-version: 1
kind: system
project:
    provider: github
    url: https://github.com/acme/shop
repo-strategy: mono-repo
sonar:
    organization: acme
system:
    architecture: monolith
    config: docker/java/monolith/systems.yaml
    path: system/monolith/java
    repo: acme/shop
    lang: java
    sonar-project: acme_shop-monolith-java
system-test:
    path: system-test/java
    config: system-test/java/tests.yaml
    repo: acme/shop
    lang: java
    sonar-project: acme_shop-tests-java
    paths:
        system-driver-port: t/driver/port
        system-driver-adapter: t/driver/adapter
        system-driver-adapter-shared: t/driver/adapter/shared
        common: t/common
        common-domain: t/common/domain
        external-system-driver-port: t/driver/port/external
        external-system-driver-adapter: t/driver/adapter/external
        at-test: t/acceptance
        dsl-port: t/dsl/port
        dsl-core: t/dsl/core
        ct-test: t/contract
external-systems:
    # The simulator is vendored.
    erp:
        real-kind: simulator
        stub:
            path: external-systems/stubs
            repo: acme/shop
        simulator:
            path: external-systems/simulators
            repo: acme/shop
`

const componentConfig = `schema-version: 1
kind: component
project:
    provider: github
    url: https://github.com/acme/shop
component:
    name: frontend
    path: system/frontend
    repo: acme/shop
    lang: typescript
`

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigCheckExternalSystem_Registered(t *testing.T) {
	path := writeTestFile(t, t.TempDir(), "gh-optivem.yaml", externalSystemConfig)
	var out bytes.Buffer
	if err := runConfigCheckExternalSystem(&out, path, "ERP"); err != nil {
		t.Fatalf("registered system: %v", err)
	}
	if !strings.Contains(out.String(), "is registered") {
		t.Errorf("output = %q", out.String())
	}
}

func TestConfigCheckExternalSystem_Unregistered(t *testing.T) {
	path := writeTestFile(t, t.TempDir(), "gh-optivem.yaml", externalSystemConfig)
	err := runConfigCheckExternalSystem(&bytes.Buffer{}, path, "email")
	if err == nil {
		t.Fatal("unregistered system passed")
	}
	for _, want := range []string{path, "email", "external-systems:", "onboard-external-system.md"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %q: %v", want, err)
		}
	}
}

func TestConfigCheckExternalSystem_NamesEveryMissingPiece(t *testing.T) {
	body, _, _ := strings.Cut(externalSystemConfig, "external-systems:\n")
	body = strings.Replace(body, "        external-system-driver-port: t/driver/port/external\n", "", 1)
	path := writeTestFile(t, t.TempDir(), "gh-optivem.yaml", body)
	err := runConfigCheckExternalSystem(&bytes.Buffer{}, path, "email")
	if err == nil {
		t.Fatal("config without registry or driver port passed")
	}
	for _, want := range []string{"external-system-driver-port", "email not registered"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %q: %v", want, err)
		}
	}
}

func TestConfigCheckExternalSystem_ComponentConfigRefused(t *testing.T) {
	path := writeTestFile(t, t.TempDir(), "gh-optivem.yaml", componentConfig)
	if err := runConfigCheckExternalSystem(&bytes.Buffer{}, path, "erp"); err == nil || !strings.Contains(err.Error(), "kind: component") {
		t.Errorf("component config: err = %v", err)
	}
}

func TestConfigCheckExternalSystemAll(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "gh-optivem-frontend.yaml", componentConfig)
	if err := runConfigCheckExternalSystemAll(&bytes.Buffer{}, dir, "erp"); err == nil {
		t.Error("only component configs: want an error, nothing was checked")
	}
	writeTestFile(t, dir, "gh-optivem-a.yaml", externalSystemConfig)
	if err := runConfigCheckExternalSystemAll(&bytes.Buffer{}, dir, "erp"); err != nil {
		t.Errorf("registered in the only system config: %v", err)
	}
	writeTestFile(t, dir, "gh-optivem-b.yaml", strings.Replace(externalSystemConfig, "    erp:\n", "    tax:\n", 1))
	err := runConfigCheckExternalSystemAll(&bytes.Buffer{}, dir, "erp")
	if err == nil || !strings.Contains(err.Error(), "gh-optivem-b.yaml") {
		t.Errorf("missing in b: err = %v", err)
	}
}

func TestConfigCheckExternalSystemAll_LeavesOutTheKickoffProgressFile(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "gh-optivem-a.yaml", externalSystemConfig)
	writeTestFile(t, dir, "gh-optivem-b.yaml", externalSystemConfig)
	writeTestFile(t, dir, "gh-optivem-progress.yaml", "approvals:\n    prototype:\n        by: x\n")
	var out bytes.Buffer
	if err := runConfigCheckExternalSystemAll(&out, dir, "erp"); err != nil {
		t.Errorf("every config registers erp: %v", err)
	}
	if strings.Contains(out.String(), "progress") {
		t.Errorf("the progress file is listed:\n%s", out.String())
	}
}
