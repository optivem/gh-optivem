package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/fileset"
)

const (
	stubComposeFixture = `services:
  system:
    image: app
    environment:
      - DB_HOST=postgres
      - ERP_API_URL=http://external-system-stubs:8080/erp
      # Short timeout, stub only.
      - TIMEOUT=100ms
    networks: [app]
  frontend:
    environment:
      - BACKEND_API_URL=http://backend:8081
  external-system-stubs:
    profiles: !reset []
networks:
  app:
`
	realComposeFixture = `services:
  system:
    image: app
    environment:
      # Vendored simulator.
      - ERP_API_URL=http://external-system-simulators:9000/erp
      - MODE=real
`
	systemsFixture = `# The stacks.
systems:
  - label: stub
    composeFile: docker-compose.local.stub.yml
    containerName: shop-stub
    components:
      - name: App
        url: http://localhost:8112/health
    externalSystems:
      - name: ERP API (Stub)
        url: http://localhost:9112/erp/health
        containerName: external-system-stubs
  - label: real
    composeFile: docker-compose.local.real.yml
    containerName: shop-real
`
	stackDir = "docker/java/monolith/"
)

var emailSystem = externalSystemAdd{name: "email", realURL: "https://sandbox.example/v1", apiKey: true}

// writeExternalSystemRepo lays out a repo with a latest/legacy pair of
// configs sharing one stack, a component config and the stub folder.
func writeExternalSystemRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"gh-optivem-java.yaml":                                 externalSystemConfig,
		"gh-optivem-java-legacy.yaml":                          externalSystemConfig + "spec:\n  specDir: docs\n",
		"gh-optivem-frontend.yaml":                             componentConfig,
		stackDir + "systems.yaml":                              systemsFixture,
		stackDir + "docker-compose.local.stub.yml":             stubComposeFixture,
		stackDir + "docker-compose.pipeline.stub.yml":          stubComposeFixture,
		stackDir + "docker-compose.local.real.yml":             realComposeFixture,
		stackDir + "docker-compose.pipeline.real.yml":          realComposeFixture,
		"external-systems/stubs/mappings/erp-health.json":      "{}\n",
		"external-systems/simulators/unrelated/keep-me.yaml":   "a: 1\n",
		"docker/unused/docker-compose.local.stub.yml":          stubComposeFixture,
		"external-systems/stubs/mappings/unrelated/other.json": "{}\n",
	} {
		writeTestFile(t, dir, name, content)
	}
	return dir
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func assertTree(t *testing.T, got, want map[string]string) {
	t.Helper()
	for name, content := range want {
		if got[name] != content {
			t.Errorf("%s:\n--- got ---\n%s\n--- want ---\n%s", name, got[name], content)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected file %s", name)
		}
	}
}

func insertAfter(t *testing.T, s, anchor, added string) string {
	t.Helper()
	if strings.Count(s, anchor) != 1 {
		t.Fatalf("anchor %q is not in the text exactly once", anchor)
	}
	return strings.Replace(s, anchor, anchor+added, 1)
}

const emailEntry = `    email:
        real-kind: test-instance
        stub:
            path: external-systems/stubs
            repo: acme/shop
`

// wantWithEmail is the repo of writeExternalSystemRepo with email added:
// exactly the new lines, everything else byte for byte the same.
func wantWithEmail(t *testing.T, before map[string]string) map[string]string {
	t.Helper()
	want := map[string]string{}
	for name, content := range before {
		want[name] = content
	}
	want["gh-optivem-java.yaml"] += emailEntry
	want["gh-optivem-java-legacy.yaml"] = externalSystemConfig + emailEntry + "spec:\n  specDir: docs\n"
	stub := insertAfter(t, stubComposeFixture, "stubs:8080/erp\n",
		"      - EMAIL_API_URL=http://external-system-stubs:8080/email\n      - EMAIL_API_KEY=stub-key\n")
	real := insertAfter(t, realComposeFixture, "simulators:9000/erp\n",
		"      - EMAIL_API_URL=https://sandbox.example/v1\n      - EMAIL_API_KEY=${EMAIL_API_KEY:?set EMAIL_API_KEY to the sandbox key}\n")
	for _, variant := range []string{"local", "pipeline"} {
		want[stackDir+"docker-compose."+variant+".stub.yml"] = stub
		want[stackDir+"docker-compose."+variant+".real.yml"] = real
	}
	want[stackDir+"systems.yaml"] = insertAfter(t, systemsFixture, "        containerName: external-system-stubs\n",
		"      - name: Email API (Stub)\n        url: http://localhost:9112/email/health\n        containerName: external-system-stubs\n")
	want["external-systems/stubs/mappings/email-health.json"] = `{
  "request": {
    "method": "GET",
    "url": "/email/health"
  },
  "response": {
    "status": 200
  }
}
`
	return want
}

func TestExternalSystemAdd_EditsEveryFileAndKeepsTheRest(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	want := wantWithEmail(t, readTree(t, dir))
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	assertTree(t, readTree(t, dir), want)
	if err := runConfigCheckExternalSystemAll(&bytes.Buffer{}, dir, "email"); err != nil {
		t.Errorf("the registration check fails after add: %v", err)
	}

	// A rerun adds nothing twice.
	var out bytes.Buffer
	if err := runExternalSystemAdd(&out, dir, emailSystem); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	assertTree(t, readTree(t, dir), want)
	if !strings.Contains(out.String(), "0 file(s) updated") {
		t.Errorf("rerun output = %q", out.String())
	}
}

func TestExternalSystemAdd_CompletesAPartlyOnboardedRepo(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	want := wantWithEmail(t, readTree(t, dir))
	name := stackDir + "docker-compose.local.stub.yml"
	writeTestFile(t, dir, name, strings.Replace(want[name], "      - EMAIL_API_KEY=stub-key\n", "", 1))
	writeTestFile(t, dir, "gh-optivem-java.yaml", want["gh-optivem-java.yaml"])
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	assertTree(t, readTree(t, dir), want)
}

func TestExternalSystemAdd_NoAPIKeyAndSecondSystem(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, externalSystemAdd{name: "sms", realURL: "https://sms.example"}); err != nil {
		t.Fatal(err)
	}
	got := readTree(t, dir)[stackDir+"docker-compose.local.real.yml"]
	if !strings.Contains(got, "to the sandbox key}\n      - SMS_API_URL=https://sms.example\n      - MODE=real\n") || strings.Contains(got, "SMS_API_KEY") {
		t.Errorf("real compose file:\n%s", got)
	}
}

func TestExternalSystemAdd_KeepsLineEndingsAndMapStyle(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	crlf := strings.ReplaceAll(realComposeFixture, "\n", "\r\n")
	writeTestFile(t, dir, stackDir+"docker-compose.local.real.yml", crlf)
	writeTestFile(t, dir, stackDir+"docker-compose.pipeline.real.yml",
		"services:\n  system:\n    environment:\n      ERP_API_URL: http://simulators:9000/erp  # vendored")
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	got := readTree(t, dir)
	local := got[stackDir+"docker-compose.local.real.yml"]
	if strings.Count(local, "\n") != strings.Count(local, "\r\n") || !strings.Contains(local, "- EMAIL_API_URL=https://sandbox.example/v1\r\n") {
		t.Errorf("CRLF file: %q", local)
	}
	want := "services:\n  system:\n    environment:\n      ERP_API_URL: http://simulators:9000/erp  # vendored\n" +
		"      EMAIL_API_URL: https://sandbox.example/v1\n      EMAIL_API_KEY: ${EMAIL_API_KEY:?set EMAIL_API_KEY to the sandbox key}"
	if p := got[stackDir+"docker-compose.pipeline.real.yml"]; p != want {
		t.Errorf("map-style file: %q", p)
	}
}

// A file that can't be edited stops the command: it is named, and no other
// file is touched.
func TestExternalSystemAdd_FileThatCannotBeEditedChangesNothing(t *testing.T) {
	compose := stackDir + "docker-compose.pipeline.stub.yml"
	config := "gh-optivem-java-legacy.yaml"
	for _, tc := range []struct {
		name, file, content, want string
	}{
		{"no external system URL", compose, "services:\n  system:\n    environment:\n      - A=b\n", "registered external system (erp)"},
		{"one-line environment", compose, "services:\n  system:\n    environment: [ERP_API_URL=http://stubs/erp]\n", "one entry per line"},
		{"broken YAML", compose, "services: [\n", "yaml"},
		{"another URL already set", compose, insertAfter(t, stubComposeFixture, "/erp\n", "      - EMAIL_API_URL=http://elsewhere/email\n"), "already set to http://elsewhere/email"},
		{"invalid config", config, strings.Replace(externalSystemConfig, "real-kind: simulator", "real-kind: nope", 1), "nope"},
		{"nothing to copy the stub from", config, strings.SplitAfter(externalSystemConfig, "ct-test: t/contract\n")[0], "no external-systems:"},
		{"registered as a simulator", config, strings.Replace(externalSystemConfig, "    erp:\n", "    email:\n", 1), "real-kind: simulator"},
		{"no probe to copy", stackDir + "systems.yaml", strings.Replace(systemsFixture, "/erp/health", "/status", 1), "no probe"},
		{"unknown label", stackDir + "systems.yaml", strings.Replace(systemsFixture, "label: real", "label: prod", 1), `"prod"`},
		{"other health mapping", "external-systems/stubs/mappings/email-health.json", "{}\n", "doesn't map /email/health"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeExternalSystemRepo(t)
			writeTestFile(t, dir, tc.file, tc.content)
			before := readTree(t, dir)
			err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem)
			if err == nil {
				t.Fatal("want an error")
			}
			for _, want := range []string{filepath.Base(tc.file), tc.want, "nothing was changed"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error does not contain %q: %v", want, err)
				}
			}
			assertTree(t, readTree(t, dir), before)
		})
	}
}

// A service that gets a registered system's URL through YAML reuse is named,
// also when another service of the file could be edited.
func TestExternalSystemAdd_ReusedEnvironmentIsAnError(t *testing.T) {
	for name, worker := range map[string]string{
		"alias":             "  worker:\n    environment: *env\n",
		"merge key":         "  worker:\n    environment:\n      <<: *env\n      MODE: worker\n",
		"service merge key": "  worker:\n    <<: *service\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeExternalSystemRepo(t)
			writeTestFile(t, dir, stackDir+"docker-compose.local.stub.yml",
				"services:\n  system: &service\n    environment: &env\n      ERP_API_URL: http://stubs:8080/erp\n"+worker)
			before := readTree(t, dir)
			err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem)
			if err == nil || !strings.Contains(err.Error(), "service worker gets ERP_API_URL through a YAML alias") {
				t.Errorf("err = %v", err)
			}
			assertTree(t, readTree(t, dir), before)
		})
	}
}

// Two systems files in one folder share its compose files.
func TestExternalSystemAdd_TwoSystemsFilesInOneFolder(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	writeTestFile(t, dir, stackDir+"systems-legacy.yaml", systemsFixture)
	legacy := "gh-optivem-java-legacy.yaml"
	content := readTree(t, dir)[legacy]
	if strings.Count(content, "systems.yaml") != 1 {
		t.Fatalf("%s does not name systems.yaml exactly once", legacy)
	}
	writeTestFile(t, dir, legacy, strings.Replace(content, "systems.yaml", "systems-legacy.yaml", 1))
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	got := readTree(t, dir)
	for _, name := range []string{"systems.yaml", "systems-legacy.yaml"} {
		if strings.Count(got[stackDir+name], "/email/health") != 1 {
			t.Errorf("%s:\n%s", name, got[stackDir+name])
		}
	}
	if n := strings.Count(got[stackDir+"docker-compose.local.stub.yml"], "EMAIL_API_URL"); n != 1 {
		t.Errorf("EMAIL_API_URL is in the shared compose file %d times", n)
	}
}

func TestExternalSystemAdd_FailedWriteRestoresTheWrittenFiles(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	before := readTree(t, dir)
	t.Cleanup(func() { fileset.Rename = os.Rename })
	renames := 0
	fileset.Rename = func(from, to string) error {
		if filepath.Base(to) == "systems.yaml" {
			return errors.New("locked")
		}
		renames++
		return os.Rename(from, to)
	}
	err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem)
	if err == nil || !strings.Contains(err.Error(), "systems.yaml") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	if renames == 0 {
		t.Fatal("the failure came before any file was written, so the restore was not exercised")
	}
	assertTree(t, readTree(t, dir), before)
}

func TestExternalSystemAdd_RejectsBadInput(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	before := readTree(t, dir)
	for _, add := range []externalSystemAdd{
		{name: "Email", realURL: "https://x.example"},
		{name: "e-mail", realURL: "https://x.example"},
		{name: "", realURL: "https://x.example"},
		{name: "email", realURL: ""},
		{name: "email", realURL: "sandbox.example"},
		{name: "email", realURL: "https://x.example/${TOKEN}"},
		{name: "email", realURL: "https://user:pass@x.example"},
	} {
		if err := runExternalSystemAdd(&bytes.Buffer{}, dir, add); err == nil {
			t.Errorf("%+v: want an error", add)
		}
	}
	assertTree(t, readTree(t, dir), before)
	if err := runExternalSystemAdd(&bytes.Buffer{}, t.TempDir(), emailSystem); err == nil {
		t.Error("no config: want an error")
	}
}

func TestExternalSystemAdd_MultiRepoWritesTheStubInItsOwnClone(t *testing.T) {
	workspace := t.TempDir()
	dir := filepath.Join(workspace, "shop")
	config := strings.Replace(externalSystemConfig, "repo-strategy: mono-repo", "repo-strategy: multi-repo", 1)
	config = strings.Replace(config, "    repo: acme/shop\n    lang: java\n    sonar-project: acme_shop-tests-java", "    repo: acme/shop-tests\n    lang: java\n    sonar-project: acme_shop-tests-java", 1)
	config = strings.ReplaceAll(config, "            repo: acme/shop\n", "            repo: acme/shop-stubs\n")
	writeTestFile(t, dir, "gh-optivem.yaml", config)
	writeTestFile(t, dir, stackDir+"systems.yaml", systemsFixture)
	writeTestFile(t, dir, stackDir+"docker-compose.local.stub.yml", stubComposeFixture)
	writeTestFile(t, dir, stackDir+"docker-compose.local.real.yml", realComposeFixture)
	writeTestFile(t, workspace, "shop-stubs/external-systems/stubs/mappings/erp-health.json", "{}\n")
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	if _, ok := readTree(t, workspace)["shop-stubs/external-systems/stubs/mappings/email-health.json"]; !ok {
		t.Error("the health mapping is not in the stub repo's clone")
	}
}

func TestExternalSystemAdd_LeavesTheKickoffProgressFileAlone(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	writeTestFile(t, dir, "gh-optivem-progress.yaml", "approvals:\n    prototype:\n        by: x\n")
	want := wantWithEmail(t, readTree(t, dir))
	if err := runExternalSystemAdd(&bytes.Buffer{}, dir, emailSystem); err != nil {
		t.Fatal(err)
	}
	assertTree(t, readTree(t, dir), want)
}

// A second run for the project's only external system has no other system to
// copy from: its own lines are the reference.
func TestExternalSystemAdd_RerunForTheOnlyRegisteredSystem(t *testing.T) {
	dir := writeExternalSystemRepo(t)
	writeTestFile(t, dir, "external-systems/stubs/mappings/erp-health.json", `{"request": {"url": "/erp/health"}}`)
	for _, name := range []string{"gh-optivem-java.yaml", "gh-optivem-java-legacy.yaml"} {
		cfg := readTree(t, dir)[name]
		cfg = strings.Replace(cfg, "real-kind: simulator", "real-kind: test-instance", 1)
		cfg = strings.Replace(cfg, "        simulator:\n            path: external-systems/simulators\n            repo: acme/shop\n", "", 1)
		writeTestFile(t, dir, name, cfg)
	}
	before := readTree(t, dir)
	var out bytes.Buffer
	erp := externalSystemAdd{name: "erp", realURL: "http://external-system-simulators:9000/erp"}
	if err := runExternalSystemAdd(&out, dir, erp); err != nil {
		t.Fatal(err)
	}
	assertTree(t, readTree(t, dir), before)
	if !strings.Contains(out.String(), "0 file(s) updated") {
		t.Errorf("output = %q", out.String())
	}
}
