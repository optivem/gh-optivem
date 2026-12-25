package configinit

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
)

// stubExistenceChecks replaces config.CheckOwnerExistsFn
// with the supplied function for the duration of the test. The default
// that passes everything is used when nil is passed. Returned restore func reverses the swap on t.Cleanup.
func stubExistenceChecks(t *testing.T, owner func(string) error) {
	t.Helper()
	prevOwner := config.CheckOwnerExistsFn
	if owner == nil {
		owner = func(string) error { return nil }
	}
	config.CheckOwnerExistsFn = owner
	t.Cleanup(func() {
		config.CheckOwnerExistsFn = prevOwner
	})
}

// monolithAnswers returns the slim interactive script for a monolith run.
// The order follows Prompt's question sequence: owner → repo →
// system-name → arch → repo-strategy → lang → test-lang →
// project-url-gate → project-url → license → branching-strategy. Enum prompts use numeric
// selections (askChoice presents a numbered menu); the project-url gate
// is a promptio y/n.
func monolithAnswers() []string {
	return []string{
		"acme",                         // owner
		"page-turner",                  // repo
		"Page Turner",                  // system-name
		"1",                            // arch → monolith
		"1",                            // repo-strategy → monorepo
		"2",                            // monolith-lang → java (template.yaml order: dotnet, java, typescript)
		"3",                            // test-lang → typescript
		"y",                            // project-url gate → yes
		"https://github.com/acme/shop", // project-url
		"",                             // license → ENTER = mit (keys are sorted; mit is not [1])
		"",                             // branching-strategy → ENTER = trunk-based
	}
}

func multitierAnswers() []string {
	return []string{
		"acme",                          // owner
		"page-turner",                   // repo
		"Page Turner",                   // system-name
		"2",                             // arch → multitier
		"2",                             // repo-strategy → multirepo
		"1",                             // backend-lang → dotnet
		"2",                             // test-lang → java
		"y",                             // project-url gate → yes
		"https://github.com/acme/other", // project-url
		"",                              // license → ENTER = mit (keys are sorted; mit is not [1])
		"2",                             // branching-strategy → scaled-trunk-based
	}
}

// script joins answers with "\n" and appends a trailing newline so the
// bufio.Reader inside Prompt sees one line per answer.
func script(lines []string) io.Reader {
	return strings.NewReader(strings.Join(lines, "\n") + "\n")
}

func TestPrompt_MonolithHappyPath(t *testing.T) {
	stubExistenceChecks(t, nil)
	var out bytes.Buffer
	f, err := Prompt(script(monolithAnswers()), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.Owner != "acme" || f.Repo != "page-turner" {
		t.Errorf("owner/repo: got %q/%q; want acme/page-turner", f.Owner, f.Repo)
	}
	if f.Arch != "monolith" || f.Lang != "java" {
		t.Errorf("arch/lang: got %q/%q", f.Arch, f.Lang)
	}
	if f.TestLang != "typescript" {
		t.Errorf("TestLang: got %q (should reflect the explicit answer, not the impl lang)", f.TestLang)
	}
	// Tier paths are intentionally left empty by Prompt — defaulting
	// happens downstream in config.resolvePathFlagsForYAML so the
	// flag-driven and interactive paths share one definition of "flat
	// layout". End-to-end YAML output is covered by ensure_test.go.
	if f.SystemPath != "" || f.SystemTestPath != "" {
		t.Errorf("path fields should be empty post-Prompt; got system=%q system-test=%q",
			f.SystemPath, f.SystemTestPath)
	}
	if f.ProjectURL != "https://github.com/acme/shop" {
		t.Errorf("ProjectURL: got %q", f.ProjectURL)
	}
}

func TestPrompt_MultitierHappyPath(t *testing.T) {
	stubExistenceChecks(t, nil)
	var out bytes.Buffer
	f, err := Prompt(script(multitierAnswers()), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.Arch != "multitier" {
		t.Errorf("Arch: got %q", f.Arch)
	}
	if f.BackendLang != "dotnet" {
		t.Errorf("BackendLang: got %q", f.BackendLang)
	}
	if f.FrontendLang != "typescript" {
		t.Errorf("FrontendLang should be typescript (the language of template.yaml's react frontend), got %q", f.FrontendLang)
	}
	if f.TestLang != "java" {
		t.Errorf("TestLang: got %q (should reflect the explicit answer, not the backend lang)", f.TestLang)
	}
	// Tier paths are intentionally left empty by Prompt — defaulting
	// happens in config.resolvePathFlagsForYAML.
	if f.BackendPath != "" || f.FrontendPath != "" {
		t.Errorf("multitier path fields should be empty post-Prompt; got backend=%q frontend=%q", f.BackendPath, f.FrontendPath)
	}
	if f.ProjectURL != "https://github.com/acme/other" {
		t.Errorf("ProjectURL: got %q", f.ProjectURL)
	}
}

// TestPrompt_ReAsksOnBadOwner — invalid owner format is rejected and the
// prompt re-asks for that field.
func TestPrompt_ReAsksOnBadOwner(t *testing.T) {
	stubExistenceChecks(t, nil)
	// Prepend "-bad" before the valid owner; everything else is the
	// happy-path script.
	lines := append([]string{"-bad"}, monolithAnswers()...)
	var out bytes.Buffer
	f, err := Prompt(script(lines), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.Owner != "acme" {
		t.Errorf("Owner: got %q (should have re-asked past the bad value)", f.Owner)
	}
	if !strings.Contains(out.String(), "owner cannot start or end with a hyphen") {
		t.Errorf("output should surface the validator error, got:\n%s", out.String())
	}
}

// TestPrompt_ReAsksOnMissingOwner — owner passes format validation but
// the GitHub existence check fails. Mirrors the user-reported "sdgsgd
// went through" case; the prompt re-asks just the owner field instead
// of letting the bad value land in the YAML.
func TestPrompt_ReAsksOnMissingOwner(t *testing.T) {
	stubExistenceChecks(t,
		func(o string) error {
			if o == "ghost" {
				return fmt.Errorf("no GitHub user or organization named %q", o)
			}
			return nil
		},
	)
	lines := append([]string{"ghost"}, monolithAnswers()...)
	var out bytes.Buffer
	f, err := Prompt(script(lines), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.Owner != "acme" {
		t.Errorf("Owner: got %q (should have re-asked past the missing owner)", f.Owner)
	}
	if !strings.Contains(out.String(), `no GitHub user or organization named "ghost"`) {
		t.Errorf("output should surface the existence error, got:\n%s", out.String())
	}
}

// TestPrompt_ReAsksOnBadArch — invalid arch selection (non-numeric and
// out-of-range) re-asks rather than aborting; arch gates the lang
// branch downstream. Arch sits at index 3 in the script (after owner,
// repo, system-name).
func TestPrompt_ReAsksOnBadArch(t *testing.T) {
	stubExistenceChecks(t, nil)
	answers := monolithAnswers()
	const archPos = 3
	lines := append([]string{}, answers[:archPos]...)
	lines = append(lines, "bogus", "9") // non-numeric, then out-of-range
	lines = append(lines, answers[archPos:]...)
	var out bytes.Buffer
	f, err := Prompt(script(lines), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.Arch != "monolith" {
		t.Errorf("Arch: got %q", f.Arch)
	}
	body := out.String()
	if strings.Count(body, "please enter a number between 1 and 2") < 2 {
		t.Errorf("output should surface the choice range error twice (non-numeric, out-of-range), got:\n%s", body)
	}
}

// TestPrompt_ReAsksOnBadProjectURL — after the y/n gate is answered
// "yes", a non-https://github.com URL and a github.com URL that is not a
// repository URL and a legacy Projects v2 URL are rejected by
// ValidateProjectURLFormat; each case re-asks just the project-url field. The URL sits at index 8 (after
// owner, repo, system-name, arch, repo-strategy, lang, test-lang, gate).
func TestPrompt_ReAsksOnBadProjectURL(t *testing.T) {
	stubExistenceChecks(t, nil)
	answers := monolithAnswers()
	const urlPos = 8
	lines := append([]string{}, answers[:urlPos]...)
	lines = append(lines,
		"https://gitlab.com/acme/shop",            // wrong host → format error
		"https://github.com/acme",                 // not a repository URL → format error
		"https://github.com/orgs/acme/projects/1", // legacy Projects v2 URL → rejected
	)
	lines = append(lines, answers[urlPos:]...)
	var out bytes.Buffer
	f, err := Prompt(script(lines), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.ProjectURL != "https://github.com/acme/shop" {
		t.Errorf("ProjectURL: got %q (should have re-asked past the bad values)", f.ProjectURL)
	}
	body := out.String()
	if !strings.Contains(body, "must be a https://github.com/") {
		t.Errorf("output should reject non-github URL, got:\n%s", body)
	}
	if !strings.Contains(body, "must be the repository URL") {
		t.Errorf("output should reject a non-repository URL, got:\n%s", body)
	}
	if !strings.Contains(body, "legacy Projects v2 URL") {
		t.Errorf("output should reject a legacy Projects v2 URL, got:\n%s", body)
	}
}

// TestPrompt_SkipsURLOnNo — answering "no" to the project-URL gate
// leaves ProjectURL empty in RawFlags and does NOT prompt for a URL.
func TestPrompt_SkipsURLOnNo(t *testing.T) {
	stubExistenceChecks(t, nil)
	answers := monolithAnswers()
	const gatePos = 7
	const licensePos = 9
	lines := append([]string{}, answers[:gatePos]...)
	lines = append(lines, "n")                     // gate → no
	lines = append(lines, answers[licensePos:]...) // skip URL, jump to license
	var out bytes.Buffer
	f, err := Prompt(script(lines), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if f.ProjectURL != "" {
		t.Errorf("ProjectURL: got %q, want empty (gate=no path)", f.ProjectURL)
	}
	if strings.Contains(out.String(), "Repository URL,") {
		t.Errorf("URL prompt should not appear when gate=no, got:\n%s", out.String())
	}
}

// TestPrompt_EOFReturnsError — when stdin closes mid-session, Prompt
// surfaces the EOF rather than spinning. EnsureExists's caller treats
// this as "fall back to the terse error".
func TestPrompt_EOFReturnsError(t *testing.T) {
	stubExistenceChecks(t, nil)
	// Only a partial script: owner + repo, then EOF.
	partial := strings.Join([]string{"acme", "page-turner"}, "\n") + "\n"
	var out bytes.Buffer
	_, err := Prompt(strings.NewReader(partial), &out, "")
	if err == nil {
		t.Fatal("want error on EOF, got nil")
	}
}

// TestPrompt_BranchingStrategy: ENTER takes trunk-based, a number takes that
// strategy, and one given up front (--branching-strategy) is not asked for.
func TestPrompt_BranchingStrategy(t *testing.T) {
	stubExistenceChecks(t, nil)
	base := monolithAnswers()
	base = base[:len(base)-1]
	for _, tc := range []struct{ answer, preset, want string }{
		{"", "", "trunk-based"},
		{"1", "", "trunk-based"},
		{"2", "", "scaled-trunk-based"},
		{"3", "", "feature-branching"},
		{"", "feature-branching", "feature-branching"},
	} {
		lines := append([]string{}, base...)
		if tc.preset == "" {
			lines = append(lines, tc.answer)
		}
		var out bytes.Buffer
		f, err := Prompt(script(lines), &out, tc.preset)
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		if f.BranchingStrategy != tc.want {
			t.Errorf("%+v: got %q", tc, f.BranchingStrategy)
		}
		if asked := strings.Contains(out.String(), "[1] trunk-based (default)"); asked != (tc.preset == "") {
			t.Errorf("%+v: asked = %v\n%s", tc, asked, out.String())
		}
	}
}
