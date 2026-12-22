package config

import (
	"errors"
	"strings"
	"testing"
)

// greeterManifest mirrors optivem/greeter's template.yaml. (The configtest
// package holds the same fixture for other packages; this package cannot
// import it without a cycle.)
const greeterManifest = `architectures:
  monolith:
    languages: [dotnet, java, typescript]
  multitier:
    backend: [dotnet, java, typescript]
    frontend: [react]
test-languages: [dotnet, java, typescript]
toolchains: {java: 25, dotnet: 11, node: 26}
`

const testRef = "test-ref"

// init keeps every test in this package off the network: the template
// manifest resolves to testRef and reads greeterManifest. Tests that need
// another manifest call SetTemplateManifestSource themselves.
func init() {
	FetchTemplateManifestFn = func(string) ([]byte, error) { return []byte(greeterManifest), nil }
	ResolveTemplateRefFn = func(string) (string, error) { return testRef, nil }
}

func testTemplateManifest(t *testing.T) *TemplateManifest {
	t.Helper()
	m, err := ParseTemplateManifest([]byte(greeterManifest), "optivem/greeter@"+testRef+":template.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParseTemplateManifest_Greeter(t *testing.T) {
	m := testTemplateManifest(t)
	if got := strings.Join(m.Archs(), ","); got != "monolith,multitier" {
		t.Errorf("Archs = %s", got)
	}
	if !m.IsSingleTier("monolith") || m.IsSingleTier("multitier") {
		t.Error("monolith should be single-tier, multitier two-tier")
	}
	if got := strings.Join(m.FrontendLangs("multitier"), ","); got != "typescript" {
		t.Errorf("FrontendLangs = %s", got)
	}
	if got := strings.Join(m.AllLangs(), ","); got != "dotnet,java,typescript" {
		t.Errorf("AllLangs = %s", got)
	}
}

// The supported set is whatever the manifest lists: a manifest that drops a
// language or an architecture narrows init with no code change.
func TestTemplateManifest_ValidatesAgainstTheManifest(t *testing.T) {
	m, err := ParseTemplateManifest([]byte(`architectures:
  monolith:
    languages: [java]
test-languages: [typescript]
`), "src")
	if err != nil {
		t.Fatal(err)
	}
	if msg := m.ValidateArch("multitier"); !strings.Contains(msg, "must be 'monolith' (from src)") {
		t.Errorf("ValidateArch(multitier) = %q", msg)
	}
	if msg := m.ValidateArch("monolith"); msg != "" {
		t.Errorf("ValidateArch(monolith) = %q", msg)
	}
	if msg := m.ValidateSystemLang("monolith", "dotnet"); msg != "must be 'java' (from src)" {
		t.Errorf("ValidateSystemLang(dotnet) = %q", msg)
	}
	if msg := m.ValidateTestLang("java"); msg != "must be 'typescript' (from src)" {
		t.Errorf("ValidateTestLang(java) = %q", msg)
	}
}

func TestParseTemplateManifest_Malformed(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"empty":                 {"", "src is malformed: the file is empty"},
		"not yaml":              {"architectures: [", "src is malformed"},
		"unknown key":           {"architecture:\n  monolith:\n    languages: [java]\ntest-languages: [java]\n", "src is malformed"},
		"no architectures":      {"test-languages: [java]\n", "architectures: lists no architecture"},
		"no languages":          {"architectures:\n  monolith: {}\ntest-languages: [java]\n", "architectures.monolith lists no languages"},
		"half two-tier":         {"architectures:\n  multitier:\n    backend: [java]\ntest-languages: [java]\n", "needs both backend: and frontend:"},
		"both shapes":           {"architectures:\n  x:\n    languages: [java]\n    backend: [java]\n    frontend: [react]\ntest-languages: [java]\n", "has both languages: and backend:/frontend:"},
		"no test langs":         {"architectures:\n  monolith:\n    languages: [java]\n", "test-languages: lists no language"},
		"unknown lang":          {"architectures:\n  monolith:\n    languages: [rust]\ntest-languages: [java]\n", `names "rust", a language this gh-optivem version has no toolchain check for`},
		"toolchain missing":     {"architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\ntoolchains: {java: 25, node: 26}\n", "src is malformed: toolchains.dotnet must be set"},
		"toolchain no number":   {"architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\ntoolchains: {java: latest, dotnet: 11, node: 26}\n", "src is malformed"},
		"toolchain unknown key": {"architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\ntoolchains: {java: 25, dotnet: 11, node: 26, go: 1}\n", "src is malformed"},
		"unknown frontend":      {"architectures:\n  multitier:\n    backend: [java]\n    frontend: [vue]\ntest-languages: [java]\n", `names "vue", a frontend framework`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseTemplateManifest([]byte(tc.yaml), "src")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadTemplateManifest_FailsLoud(t *testing.T) {
	t.Run("missing file names the ref", func(t *testing.T) {
		restore := SetTemplateManifestSource(
			func(string) ([]byte, error) { return nil, errors.New("HTTP 404: Not Found") },
			func(string) (string, error) { return "meta-v1.2.3", nil })
		defer restore()
		_, _, err := LoadTemplateManifest("")
		if err == nil || !strings.Contains(err.Error(), "cannot read optivem/greeter@meta-v1.2.3:template.yaml") || !strings.Contains(err.Error(), "404") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("malformed file names the ref", func(t *testing.T) {
		restore := SetTemplateManifestSource(
			func(string) ([]byte, error) { return []byte("architectures: ["), nil },
			func(string) (string, error) { return "abc123", nil })
		defer restore()
		_, _, err := LoadTemplateManifest("abc123")
		if err == nil || !strings.Contains(err.Error(), "optivem/greeter@abc123:template.yaml is malformed") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unresolvable ref", func(t *testing.T) {
		restore := SetTemplateManifestSource(
			func(string) ([]byte, error) { t.Fatal("fetch must not run"); return nil, nil },
			func(string) (string, error) { return "", errors.New("no meta-v* release found") })
		defer restore()
		_, _, err := LoadTemplateManifest("")
		if err == nil || !strings.Contains(err.Error(), "cannot resolve the optivem/greeter ref") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("one fetch per ref", func(t *testing.T) {
		calls := 0
		restore := SetTemplateManifestSource(
			func(string) ([]byte, error) { calls++; return []byte(greeterManifest), nil },
			func(string) (string, error) { return "r", nil })
		defer restore()
		for i := 0; i < 2; i++ {
			if _, ref, err := LoadTemplateManifest(""); err != nil || ref != "r" {
				t.Fatalf("ref=%q err=%v", ref, err)
			}
		}
		if calls != 1 {
			t.Errorf("fetch calls = %d, want 1", calls)
		}
	})
}

func TestResolveLangsErr_FromManifest(t *testing.T) {
	m := testTemplateManifest(t)
	if _, err := resolveLangsErr(m, &RawFlags{Arch: "monolith", Lang: "java", TestLang: "typescript"}); err != nil {
		t.Errorf("valid monolith: %v", err)
	}
	if _, err := resolveLangsErr(m, &RawFlags{Arch: "multitier", BackendLang: "dotnet", FrontendLang: "typescript", TestLang: "java"}); err != nil {
		t.Errorf("valid multitier: %v", err)
	}
	_, err := resolveLangsErr(m, &RawFlags{Arch: "multitier", BackendLang: "java", FrontendLang: "java", TestLang: "java"})
	if err == nil || !strings.Contains(err.Error(), "--frontend-lang must be 'typescript'") {
		t.Errorf("frontend java: %v", err)
	}
	_, err = resolveLangsErr(m, &RawFlags{Arch: "monolith", Lang: "java", TestLang: "php"})
	if err == nil || !strings.Contains(err.Error(), "--test-lang must be") {
		t.Errorf("test-lang php: %v", err)
	}
}

func TestValidateScaffoldArch_MicroservicesNeedsMultitier(t *testing.T) {
	if msg := validateScaffoldArch(testTemplateManifest(t), "microservices"); msg != "" {
		t.Errorf("microservices with multitier: %q", msg)
	}
	m, err := ParseTemplateManifest([]byte("architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\n"), "src")
	if err != nil {
		t.Fatal(err)
	}
	if msg := validateScaffoldArch(m, "microservices"); msg == "" {
		t.Error("microservices without multitier should be refused")
	}
}

func TestValidateAndDeriveForYAML_RejectsArchNotInManifest(t *testing.T) {
	restore := SetTemplateManifestSource(
		func(string) ([]byte, error) {
			return []byte("architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\n"), nil
		},
		func(string) (string, error) { return "r", nil })
	defer restore()
	_, err := ValidateAndDeriveForYAML(&RawFlags{Owner: "acme", Repo: "shop", SystemName: "Shop", Arch: "multitier", RepoStrategy: "monorepo"})
	if err == nil || !strings.Contains(err.Error(), "--arch must be 'monolith' (from optivem/greeter@r:template.yaml)") {
		t.Fatalf("err = %v", err)
	}
}
