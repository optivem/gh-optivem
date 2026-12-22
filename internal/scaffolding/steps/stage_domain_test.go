package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeStageCaller(t *testing.T, repoDir, name, body string) string {
	t.Helper()
	dir := filepath.Join(repoDir, Names.TargetWorkflowsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const stageCallerWithoutDomain = `jobs:
  qa-stage:
    uses: ./.github/workflows/_qa-stage.yml
    with:
      architecture: multitier
      version: ${{ inputs.version }}

  bump-patch-version:
    uses: ./.github/workflows/bump-patch-version.yml
`

// A template ref whose callers pass no domain gets one per stage, from the
// stage's repo variable, inside the caller's with: block.
func TestEnsureStageDomains_AddsDomain(t *testing.T) {
	repo := t.TempDir()
	qa := writeStageCaller(t, repo, "qa-stage.yml", stageCallerWithoutDomain)
	prod := writeStageCaller(t, repo, "prod-stage.yml", strings.ReplaceAll(stageCallerWithoutDomain, "qa-stage", "prod-stage"))
	ensureStageDomains(repo)
	for path, want := range map[string]string{qa: "QA_DOMAIN", prod: "PROD_DOMAIN"} {
		data, _ := os.ReadFile(path)
		line := "      version: ${{ inputs.version }}\n      # `gh optivem cloud domains` sets this once the domain mapping is ready.\n      domain: ${{ vars." + want + " }}\n\n  bump-patch-version:"
		if !strings.Contains(string(data), line) {
			t.Errorf("%s does not pass vars.%s after version:\n%s", filepath.Base(path), want, data)
		}
	}
}

// A caller that already passes a domain (greeter since optivem/greeter#165)
// is left as it is: run twice, nothing changes.
func TestEnsureStageDomains_KeepsExistingDomain(t *testing.T) {
	repo := t.TempDir()
	withDomain := strings.Replace(stageCallerWithoutDomain, "version: ${{ inputs.version }}\n", "version: ${{ inputs.version }}\n      domain: ${{ vars.QA_DOMAIN }}\n", 1)
	qa := writeStageCaller(t, repo, "qa-stage.yml", withDomain)
	writeStageCaller(t, repo, "prod-stage.yml", strings.ReplaceAll(stageCallerWithoutDomain, "qa-stage", "prod-stage"))
	ensureStageDomains(repo)
	ensureStageDomains(repo)
	data, _ := os.ReadFile(qa)
	if string(data) != withDomain {
		t.Errorf("qa-stage.yml changed:\n%s", data)
	}
	prod, _ := os.ReadFile(filepath.Join(repo, Names.TargetWorkflowsDir, "prod-stage.yml"))
	if n := strings.Count(string(prod), "domain: ${{ vars.PROD_DOMAIN }}"); n != 1 {
		t.Errorf("prod-stage.yml passes the domain %d times, want 1:\n%s", n, prod)
	}
}

// Only the stage job's own `domain:` input counts: one elsewhere in the
// caller still leaves the stage without its domain.
func TestEnsureStageDomains_UnrelatedDomainKey(t *testing.T) {
	cases := map[string]string{
		"workflow_dispatch input": "on:\n  workflow_dispatch:\n    inputs:\n      domain:\n        type: string\n\n" + stageCallerWithoutDomain,
		"another job":             stageCallerWithoutDomain + "    with:\n      domain: example.com\n      version: ${{ inputs.version }}\n",
		"another job first": strings.Replace(stageCallerWithoutDomain, "jobs:\n",
			"jobs:\n  check:\n    uses: ./.github/workflows/check.yml\n    with:\n      domain: example.com\n      version: ${{ inputs.version }}\n\n", 1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			qa := writeStageCaller(t, repo, "qa-stage.yml", body)
			writeStageCaller(t, repo, "prod-stage.yml", strings.ReplaceAll(body, "qa-stage", "prod-stage"))
			ensureStageDomains(repo)
			data, _ := os.ReadFile(qa)
			want := "      architecture: multitier\n      version: ${{ inputs.version }}\n      # `gh optivem cloud domains` sets this once the domain mapping is ready.\n      domain: ${{ vars.QA_DOMAIN }}\n"
			if !strings.Contains(string(data), want) {
				t.Errorf("the stage job does not pass vars.QA_DOMAIN:\n%s", data)
			}
		})
	}
}
