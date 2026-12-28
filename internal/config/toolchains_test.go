package config

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

var allToolchainLangs = []string{projectconfig.LangJava, projectconfig.LangDotnet, projectconfig.LangTypescript}

// manifestWithToolchains is a valid manifest that ends in block, which may be
// empty: a template that names no toolchain versions.
func manifestWithToolchains(block string) string {
	return "architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\n" + block
}

func stubManifest(t *testing.T, yaml string) {
	t.Helper()
	t.Cleanup(SetTemplateManifestSource(
		func(string) ([]byte, error) { return []byte(yaml), nil },
		func(string) (string, error) { return "r", nil }))
}

// setup installs, and verify wants, exactly the versions the manifest names:
// a version constant anywhere in between fails for at least one manifest.
func TestToolchainVersions_FollowTheManifest(t *testing.T) {
	for _, v := range []struct{ java, dotnet, node int }{{25, 11, 26}, {91, 92, 93}} {
		stubManifest(t, manifestWithToolchains(fmt.Sprintf("toolchains: {java: %d, dotnet: %d, node: %d}\n", v.java, v.dotnet, v.node)))
		m, err := loadToolchainManifest(allToolchainLangs)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]struct {
			major  int
			winget string
		}{
			fmt.Sprintf("Java JDK %d", v.java):   {v.java, fmt.Sprintf("EclipseAdoptium.Temurin.%d.JDK", v.java)},
			fmt.Sprintf(".NET SDK %d", v.dotnet): {v.dotnet, fmt.Sprintf("Microsoft.DotNet.SDK.%d", v.dotnet)},
			fmt.Sprintf("Node.js %d", v.node):    {v.node, fmt.Sprintf("OpenJS.NodeJS.%d", v.node)},
		}
		for _, tool := range installTable(allToolchainLangs, m) {
			w, ok := want[tool.label]
			if !ok {
				continue
			}
			delete(want, tool.label)
			if tool.winget != w.winget || tool.version.want != w.major {
				t.Errorf("%s: installs %s and wants version %d, the manifest names %d", tool.label, tool.winget, tool.version.want, w.major)
			}
		}
		if len(want) > 0 {
			t.Errorf("setup installs no tool for %v", want)
		}
		for i, c := range toolchainChecks(allToolchainLangs) {
			major := []int{v.java, v.dotnet, v.node}[i]
			if !strings.Contains(c.okWord, fmt.Sprintf("version %d (optivem/greeter@r:template.yaml)", major)) {
				t.Errorf("verify's %s check reports %q, want version %d", c.name, c.okWord, major)
			}
		}
	}
}

// A template that names no versions still parses (init uses it), but setup and
// verify refuse it, naming the file and the key.
func TestToolchains_MissingFromTheManifest(t *testing.T) {
	stubManifest(t, manifestWithToolchains(""))
	m, _, err := LoadTemplateManifest("")
	if err != nil {
		t.Fatalf("init must still read a manifest without toolchains: %v", err)
	}
	for _, c := range compilerChecksFor(allToolchainLangs, m) {
		t.Setenv("PATH", "")
		if err := c.fn(); err == nil || strings.Contains(err.Error(), "winget") {
			t.Errorf("%s: err = %v, want a not-found error with no package id", c.name, err)
		}
	}

	const want = "optivem/greeter@r:template.yaml has no toolchains: key"
	if err := SetupEnvironment(allToolchainLangs); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("setup: err = %v, want %q", err, want)
	}
	checks := toolchainChecks(allToolchainLangs)
	if err := checks[0].fn(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("verify: err = %v, want %q", err, want)
	}
	if len(checks) != 1+len(allToolchainLangs) {
		t.Errorf("verify runs %d checks, want the failed read plus one presence check per language", len(checks))
	}
}

func TestToolchains_UnreadableManifestIsAnError(t *testing.T) {
	t.Cleanup(SetTemplateManifestSource(
		func(string) ([]byte, error) { return nil, errors.New("HTTP 503") },
		func(string) (string, error) { return "r", nil }))
	if err := SetupEnvironment([]string{projectconfig.LangJava}); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Errorf("setup: err = %v", err)
	}
	if err := toolchainChecks([]string{projectconfig.LangJava})[0].fn(); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Errorf("verify: err = %v", err)
	}
}

func TestToolchains_NoLangsReadsNothing(t *testing.T) {
	t.Cleanup(SetTemplateManifestSource(
		func(string) ([]byte, error) { t.Error("template.yaml must not be read"); return nil, nil },
		func(string) (string, error) { t.Error("the ref must not be resolved"); return "", nil }))
	if got := toolchainChecks(nil); len(got) != 0 {
		t.Errorf("checks = %v, want none", namesOf(got))
	}
}

func TestVersionCheck(t *testing.T) {
	const sdks = "8.0.428 [C:\\sdk]\r\n11.0.101 [C:\\sdk]\r\n"
	const jdk = "Picked up JAVA_TOOL_OPTIONS: -Xmx1g\nopenjdk version \"%s\" 2025-09-16 LTS\n"
	cases := []struct {
		name, lang, out, wantErr string
	}{
		{"java", projectconfig.LangJava, fmt.Sprintf(jdk, "25.0.5"), ""},
		{"java first release has no minor", projectconfig.LangJava, fmt.Sprintf(jdk, "25"), ""},
		{"java older", projectconfig.LangJava, fmt.Sprintf(jdk, "21.0.2"), "java: found version 21, need 25 (optivem/greeter@test-ref:template.yaml, toolchains.java)"},
		{"dotnet side by side", projectconfig.LangDotnet, sdks, ""},
		{"dotnet others only", projectconfig.LangDotnet, "8.0.428 [x]\n10.0.1 [x]\n", "found version 8, 10, need 11"},
		{"dotnet runtime without an SDK", projectconfig.LangDotnet, "", "reported no version, need 11"},
		{"node", projectconfig.LangTypescript, "v26.14.0\r\n", ""},
		{"node older", projectconfig.LangTypescript, "v22.1.0\n", "node: found version 22, need 26"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := toolchainsFor([]string{c.lang})[0].version(testTemplateManifest(t))
			err := v.run(func(string, ...string) (string, error) { return c.out, nil })
			if c.wantErr == "" && err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
		})
	}
}

// verify fails on an installed toolchain in another version; init does not.
func TestVerify_WrongVersionFailsVerifyNotInit(t *testing.T) {
	dir := mkPathDir(t)
	writeStub(t, dir, "npm", "exit 0")
	writeStub(t, dir, "node", "echo v22.1.0")
	langs := []string{projectconfig.LangTypescript}
	if err := toolchainChecks(langs)[0].fn(); err == nil || !strings.Contains(err.Error(), "found version 22, need 26") {
		t.Errorf("verify: err = %v", err)
	}
	if err := compilerChecksFor(langs, testTemplateManifest(t))[0].fn(); err != nil {
		t.Errorf("init: err = %v, want installed to be enough", err)
	}
}

func TestInstallHint_NamesTheManifestVersion(t *testing.T) {
	hint := toolchainsFor([]string{projectconfig.LangJava})[0].installHint(testTemplateManifest(t))
	want := []string{"version 25", javaInstallURL}
	if runtime.GOOS == "windows" {
		want = append(want, "EclipseAdoptium.Temurin.25.JDK")
	}
	for _, w := range want {
		if !strings.Contains(hint, w) {
			t.Errorf("hint lacks %q:\n%s", w, hint)
		}
	}
}

// winget may have no package for the wanted Node.js version, so the hint names
// no winget command.
func TestInstallHint_NodeOnWindowsNamesSetup(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the hint names winget packages on Windows only")
	}
	hint := toolchainsFor([]string{projectconfig.LangTypescript})[0].installHint(testTemplateManifest(t))
	if strings.Contains(hint, "winget install") || !strings.Contains(hint, "gh optivem environment setup --lang typescript") || !strings.Contains(hint, "version 26") {
		t.Errorf("hint = %s", hint)
	}
}

// nodeMachine is a Windows machine with Node.js 22, whose winget has the
// packages given as id -> newest version.
func nodeMachine(packages map[string]string, version *string, installed *[]string) *installer {
	return &installer{
		goos:     "windows",
		lookPath: func(file string) (string, error) { return file, nil },
		run: func(name string, args ...string) (string, error) {
			switch {
			case name == "node":
				return *version, nil
			case name == "winget" && args[0] == "show":
				if v, ok := packages[args[2]]; ok {
					return "Found Node.js [" + args[2] + "]\r\nVersion\r\n-------\r\n" + v + "\r\n1.2.3\r\n", nil
				}
				return "No package found", errors.New("exit status 0x8a150014")
			case name == "winget" && args[0] == "list":
				return "", errors.New("exit status 0x8a150014")
			case name == "winget" && args[0] == "install":
				*installed = append(*installed, args[2])
				*version = "v" + packages[args[2]]
			}
			return "", nil
		},
		refreshPath: func() error { return nil },
		say:         func(string, ...any) {},
	}
}

func TestEnsure_NodePackageIsTheOneThatHasTheVersion(t *testing.T) {
	cases := map[string]struct {
		packages map[string]string
		want     string // "" = an error, nothing installed
	}{
		"own package":              {map[string]string{"OpenJS.NodeJS.26": "26.20.0", "OpenJS.NodeJS.LTS": "28.1.0"}, "OpenJS.NodeJS.26"},
		"still in the LTS package": {map[string]string{"OpenJS.NodeJS.LTS": "26.15.1"}, "OpenJS.NodeJS.LTS"},
		"in neither":               {map[string]string{"OpenJS.NodeJS.LTS": "24.1.0"}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			tools := installTable([]string{projectconfig.LangTypescript}, testTemplateManifest(t))
			version, installed := "v22.1.0", []string(nil)
			got, err := nodeMachine(c.packages, &version, &installed).ensure(tools[len(tools)-1])
			if c.want == "" {
				if err == nil || !strings.Contains(err.Error(), "no winget package found for version 26") || len(installed) != 0 {
					t.Fatalf("got (%v, %v) installed=%v, want an error and no install", got, err, installed)
				}
				return
			}
			if err != nil || got != outcomeInstalled || len(installed) != 1 || installed[0] != c.want {
				t.Fatalf("got (%v, %v) installed=%v, want %s", got, err, installed, c.want)
			}
		})
	}
}

func TestEnsure_OldVersionStillFirstOnPathFailsLoudly(t *testing.T) {
	tools := installTable([]string{projectconfig.LangJava}, testTemplateManifest(t))
	m := &fakeMachine{goos: "windows", visible: true, installOK: true}
	r := m.installer()
	run := r.run
	r.run = func(name string, args ...string) (string, error) {
		if name == "java" {
			return `openjdk version "21.0.2"`, nil
		}
		return run(name, args...)
	}
	_, err := r.ensure(tools[len(tools)-1])
	if err == nil || !strings.Contains(err.Error(), "found version 21, need 25") || !strings.Contains(err.Error(), "first on PATH") {
		t.Fatalf("err = %v", err)
	}
	if !m.attemptedInstall() {
		t.Error("a JDK in another version must not count as installed")
	}
}

func TestInstallHint_DotnetOnMacNamesTheVersion(t *testing.T) {
	m := testTemplateManifest(t)
	hint := toolchainsFor([]string{projectconfig.LangDotnet})[0].installHintOn("darwin", m)
	for _, w := range []string{
		"version 11",
		"brew install --cask dotnet-sdk@11\n",
		"If Homebrew has no dotnet-sdk@11, version 11 is still its newest one: brew install --cask dotnet-sdk\n",
		"Download: " + dotnetInstallURL,
	} {
		if !strings.Contains(hint, w) {
			t.Errorf("hint lacks %q:\n%s", w, hint)
		}
	}
	if java := toolchainsFor([]string{projectconfig.LangJava})[0].installHintOn("darwin", m); strings.Contains(java, "If Homebrew") {
		t.Errorf("every Java version has its own cask:\n%s", java)
	}
}
