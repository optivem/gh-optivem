package kickoff

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const sampleManifestYAML = `# Sample manifest
files:
  # docs
  - docs/use-cases/UC-001-greet-user
  - system/db/migrations/V1__init.sql
  - system/monolith/java/src/main/java/com/mycompany/mygreeter/core/
  - system/monolith/dotnet/Controllers/GreetingController.cs
  - system/multitier/backend-java/src/main/java/com/mycompany/mygreeter/backend/core/services/GreetingService.java
  - system/multitier/frontend-react/src/pages/Greeting.tsx
  - system-test/typescript/src/greet.spec.ts
  - system-test/java/src/test/java/com/mycompany/mygreeter/GreetTest.java
`

func TestParseSampleManifest(t *testing.T) {
	got, err := ParseSampleManifest([]byte(strings.ReplaceAll(sampleManifestYAML, "\n", "\r\n")), "greeter@x:sample-manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 8 || got[0] != "docs/use-cases/UC-001-greet-user" || got[2] != "system/monolith/java/src/main/java/com/mycompany/mygreeter/core" {
		t.Errorf("paths = %q", got)
	}
	for name, bad := range map[string]string{
		"empty":    "# nothing\n",
		"no files": "other:\n  - a\n",
		"escaping": "files:\n  - ../outside\n",
		"absolute": "files:\n  - /etc/passwd\n",
	} {
		if _, err := ParseSampleManifest([]byte(bad), "m"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLoadSampleManifest_ReadsGreeterAtThePinnedRef(t *testing.T) {
	origFetch, origResolve := fetchSampleManifest, resolveTemplateRef
	t.Cleanup(func() { fetchSampleManifest, resolveTemplateRef = origFetch, origResolve })
	resolveTemplateRef = func() (string, error) { return "meta-v1.2.3", nil }
	var gotRef string
	fetchSampleManifest = func(ref string) ([]byte, error) { gotRef = ref; return []byte(sampleManifestYAML), nil }
	paths, source, err := LoadSampleManifest()
	if err != nil || len(paths) != 8 || gotRef != "meta-v1.2.3" || source != "optivem/greeter@meta-v1.2.3:sample-manifest.yaml" {
		t.Fatalf("paths=%d source=%q ref=%q err=%v", len(paths), source, gotRef, err)
	}
	fetchSampleManifest = func(string) ([]byte, error) { return nil, errors.New("404") }
	if _, _, err := LoadSampleManifest(); err == nil || !strings.Contains(err.Error(), "optivem/greeter@meta-v1.2.3:sample-manifest.yaml") {
		t.Errorf("err = %v, want one naming the manifest", err)
	}
}

func mapAll(s SampleLayout, paths []string) []SampleTarget {
	var out []SampleTarget
	for _, p := range paths {
		out = append(out, s.Map(p)...)
	}
	return out
}

func TestSampleLayout_Map(t *testing.T) {
	paths, err := ParseSampleManifest([]byte(sampleManifestYAML), "m")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		s    SampleLayout
		want []SampleTarget
	}{
		{"monolith java monorepo", SampleLayout{UseCases: "specs/use-cases", Arch: "monolith", Lang: "java", TestLang: "java", Owner: "acme-corp", SystemName: "Page Turner"}, []SampleTarget{
			{SampleRepoMain, "specs/use-cases/UC-000-greet-user"},
			{SampleRepoMain, "db/migrations/V1__init.sql"},
			{SampleRepoMain, "system/src/main/java/com/acmecorp/pageturner/core"},
			{SampleRepoMain, "system-test/src/test/java/com/acmecorp/pageturner/GreetTest.java"},
		}},
		{"monolith dotnet multirepo", SampleLayout{Arch: "monolith", Multirepo: true, Lang: "dotnet", TestLang: "typescript"}, []SampleTarget{
			{SampleRepoMain, "docs/use-cases/UC-000-greet-user"},
			{SampleRepoMain, "db/migrations/V1__init.sql"},
			{SampleRepoSystem, "db/migrations/V1__init.sql"},
			{SampleRepoSystem, "system/Controllers/GreetingController.cs"},
			{SampleRepoMain, "system-test/src/greet.spec.ts"},
		}},
		{"multitier multirepo", SampleLayout{Arch: "multitier", Multirepo: true, BackendLang: "java", FrontendFramework: "react", TestLang: "dotnet", Owner: "acme", SystemName: "Shop"}, []SampleTarget{
			{SampleRepoMain, "docs/use-cases/UC-000-greet-user"},
			{SampleRepoMain, "db/migrations/V1__init.sql"},
			{SampleRepoBackend, "db/migrations/V1__init.sql"},
			{SampleRepoBackend, "backend/src/main/java/com/acme/shop/backend/core/services/GreetingService.java"},
			{SampleRepoFrontend, "frontend/src/pages/Greeting.tsx"},
		}},
	}
	for _, c := range cases {
		if got := mapAll(c.s, paths); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
	}
}

func TestStripSampleRegions(t *testing.T) {
	in := "keep 1\r\n" +
		"  // optivem-sample:begin\r\n" +
		"  greet();\r\n" +
		"  // optivem-sample:end\r\n" +
		"<!-- optivem-sample:begin -->\n| UC-000 | Greet User |\n<!-- optivem-sample:end -->\n" +
		"{/* optivem-sample:begin */}\n<Greeting />\n{/* optivem-sample:end */}\n" +
		"-- optivem-sample:begin\nCREATE TABLE greetings();\n-- optivem-sample:end\n" +
		"/* optivem-sample:begin */\n.greeting{}\n/* optivem-sample:end */\n" +
		"# optivem-sample:begin\ngreeting: on\n# optivem-sample:end\n" +
		"x = 1 // optivem-sample:begin is not a marker\n" +
		"keep 2\n"
	got, n, err := StripSampleRegions(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "keep 1\r\nx = 1 // optivem-sample:begin is not a marker\nkeep 2\n"
	if got != want || n != 6 {
		t.Errorf("got %q (%d regions), want %q (6)", got, n, want)
	}
	for name, bad := range map[string]string{
		"nested":   "// optivem-sample:begin\n// optivem-sample:begin\n// optivem-sample:end\n",
		"no begin": "a\n// optivem-sample:end\n",
		"open":     "// optivem-sample:begin\na\n",
	} {
		if out, _, err := StripSampleRegions(bad); err == nil || out != bad {
			t.Errorf("%s: err = %v, content changed = %v", name, err, out != bad)
		}
	}
}
