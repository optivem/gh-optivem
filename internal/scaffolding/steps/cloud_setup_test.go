package steps

import (
	"strings"
	"testing"
)

func TestDerivedSystemName(t *testing.T) {
	// Mirrors shop terraform/main.tf:7.
	for repo, want := range map[string]string{
		"shop":                   "shop",
		"My_Shop.App":            "my-shop-app",
		"my-shop-multitier-java": "my-shop-multit",
		"abcdefghijklm-xyz":      "abcdefghijklm",
		"-abc-":                  "abc",
	} {
		if got := derivedSystemName(repo); got != want {
			t.Errorf("derivedSystemName(%q) = %q, want %q", repo, got, want)
		}
	}
}

func TestCloudRunMaxSystemNameLen(t *testing.T) {
	// shop setup-gcp.sh:6-7: 8 for multitier-typescript, 12 for multitier-dotnet.
	for lang, want := range map[string]int{"typescript": 8, "dotnet": 12, "java": 14} {
		if got := cloudRunMaxSystemNameLen(lang); got != want {
			t.Errorf("cloudRunMaxSystemNameLen(%q) = %d, want %d", lang, got, want)
		}
	}
}

func TestCloudSystemNameWarning(t *testing.T) {
	const long = "my-shop-multitier-x" // derives "my-shop-multit" (14 chars)
	for _, tc := range []struct {
		repo, arch, lang string
		warn             bool
	}{
		{long, "monolith", "", false},
		{long, "multitier", "java", false},
		{long, "multitier", "dotnet", true},
		{long, "multitier", "typescript", true},
		{"myshop12", "multitier", "typescript", false},
		{"myshop123", "multitier", "typescript", true},
		{"myshop123", "multitier", "dotnet", false},
		{"my-shop-1234", "multitier", "dotnet", false},
		{"my-shop-12345", "multitier", "dotnet", true},
	} {
		msg := cloudSystemNameWarning(tc.repo, tc.arch, tc.lang)
		if (msg != "") != tc.warn {
			t.Errorf("%s %s-%s: warn = %v, want %v (%s)", tc.repo, tc.arch, tc.lang, msg != "", tc.warn, msg)
		}
	}
	msg := cloudSystemNameWarning(long, "multitier", "typescript")
	for _, want := range []string{
		`"my-shop-multit"`,
		"longer than 8 characters",
		"SYSTEM_NAME=<short> gh optivem cloud setup",
		"https://github.com/optivem/gh-optivem/blob/main/docs/cloud-setup.md",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning lacks %q:\n%s", want, msg)
		}
	}
}

// TestScaffoldEnvironmentRefs checks the environment-reference check the
// shop-checkout test applies to scaffolded workflows.
func TestScaffoldEnvironmentRefs(t *testing.T) {
	ok := strings.Join([]string{
		"    environment: acceptance",
		"    environment: ${{ inputs.stage }}",
		"          environment: qa",
		"  #         environment: monolith-java-qa", // comment: ignored
	}, "\n")
	if bad := unknownEnvironmentRefs(ok); len(bad) != 0 {
		t.Errorf("unexpected unknown refs: %v", bad)
	}
	bad := unknownEnvironmentRefs("    environment: ${{ inputs.architecture }}-${{ inputs.language }}-acceptance\n      environment: multitier-java-qa\n")
	if len(bad) != 2 {
		t.Errorf("want 2 unknown refs, got %v", bad)
	}
}
