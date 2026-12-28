// Package config — the language toolchains and the versions the template
// needs. The versions live once, in the toolchains: block of the template's
// template.yaml; `environment setup` installs them and `environment verify`
// checks them. There is deliberately no version constant to fall back to.
package config

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TemplateToolchains is template.yaml's toolchains: block: the major version
// of each language toolchain the template builds with.
type TemplateToolchains struct {
	Java   int `yaml:"java"`
	Dotnet int `yaml:"dotnet"`
	Node   int `yaml:"node"`
}

// check reports every key of the block that is missing or not a positive
// major version.
func (tc *TemplateToolchains) check(source string) error {
	var bad []string
	for _, k := range []struct {
		key string
		v   int
	}{{"java", tc.Java}, {"dotnet", tc.Dotnet}, {"node", tc.Node}} {
		if k.v <= 0 {
			bad = append(bad, "toolchains."+k.key)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s is malformed: %s must be set to a major version (e.g. 25)", source, strings.Join(bad, ", "))
	}
	return nil
}

// requireToolchains fails when the manifest has no toolchains: block. init
// does not call it: it can scaffold from a template that names no versions.
func (m *TemplateManifest) requireToolchains() error {
	if m.Toolchains == nil {
		return fmt.Errorf("%s has no toolchains: key, so the Java, .NET and Node.js versions to install and check are unknown.\n    "+
			"Use a gh-optivem version whose template names them: gh extension upgrade optivem/gh-optivem", m.Source)
	}
	return nil
}

// loadToolchainManifest reads the manifest `environment setup` and
// `environment verify` take the toolchain versions from: the one init reads
// without --template-ref. With no langs there is no toolchain to look up, so
// nothing is read and the manifest is nil.
func loadToolchainManifest(langs []string) (*TemplateManifest, error) {
	if len(langs) == 0 {
		return nil, nil
	}
	m, _, err := LoadTemplateManifest("")
	if err != nil {
		return nil, err
	}
	if err := m.requireToolchains(); err != nil {
		return nil, err
	}
	return m, nil
}

// toolchain is one language's toolchain: how to find it, read its version
// and install it. The %d in a package name is the major version.
type toolchain struct {
	lang  string
	bin   string // the binary the compile sequence calls; names the check
	label string // the name in setup's install table
	what  string // the name in an install hint
	key   string // the key under toolchains:

	major func(*TemplateToolchains) int

	probe        []string // proves the tool runs (installTool.probe)
	versionCmd   []string
	versionRegex *regexp.Regexp // group 1: the major version

	// searchInstalled: another major version on PATH does not mean the required
	// one is missing from the machine (JDKs install side by side).
	searchInstalled bool

	winget string
	// wingetCurrent is the winget package that carries the major version while
	// winget has no package of its own for it. Empty when every major has one.
	wingetCurrent string
	brew          string
	// brewCurrent is the Homebrew package that carries the newest major version,
	// which has no package of its own there. Empty when every major has one.
	brewCurrent string
	docURL      string
}

var toolchains = []toolchain{
	{
		lang: projectconfig.LangTypescript, bin: "npm", label: "Node.js", what: "Node.js (bundles npm)", key: "node",
		major: func(tc *TemplateToolchains) int { return tc.Node },
		probe: []string{"npm", versionFlag}, versionCmd: []string{"node", versionFlag},
		versionRegex: regexp.MustCompile(`(?m)^v(\d+)\.`),
		winget:       "OpenJS.NodeJS.%d", wingetCurrent: "OpenJS.NodeJS.LTS", brew: "node@%d", docURL: npmInstallURL,
	},
	{
		lang: projectconfig.LangDotnet, bin: "dotnet", label: ".NET SDK", what: "the .NET SDK", key: "dotnet",
		major: func(tc *TemplateToolchains) int { return tc.Dotnet },
		// SDKs install side by side, so every installed one is listed.
		probe: []string{"dotnet", versionFlag}, versionCmd: []string{"dotnet", "--list-sdks"},
		versionRegex: regexp.MustCompile(`(?m)^(\d+)\.`),
		winget:       "Microsoft.DotNet.SDK.%d", brew: "--cask dotnet-sdk@%d", brewCurrent: "--cask dotnet-sdk", docURL: dotnetInstallURL,
	},
	{
		lang: projectconfig.LangJava, bin: "java", label: "Java JDK", what: "a JDK (Temurin recommended)", key: "java",
		major: func(tc *TemplateToolchains) int { return tc.Java },
		probe: []string{"java", "-version"}, versionCmd: []string{"java", "-version"},
		versionRegex: regexp.MustCompile(`version "(\d+)`),
		winget:       "EclipseAdoptium.Temurin.%d.JDK", brew: "--cask temurin@%d", docURL: javaInstallURL,
		searchInstalled: true,
	},
}

// toolchainsFor returns the toolchains of langs, in that order, deduped;
// unknown languages are skipped.
func toolchainsFor(langs []string) []toolchain {
	seen := map[string]bool{}
	var out []toolchain
	for _, l := range langs {
		if seen[l] {
			continue
		}
		seen[l] = true
		for _, tc := range toolchains {
			if tc.lang == l {
				out = append(out, tc)
			}
		}
	}
	return out
}

func forMajor(pattern string, major int) string {
	return strings.ReplaceAll(pattern, "%d", strconv.Itoa(major))
}

// version is the check that the toolchain has the major version m names.
func (tc toolchain) version(m *TemplateManifest) *versionCheck {
	return &versionCheck{
		tool: tc.versionCmd[0], cmd: tc.versionCmd, regex: tc.versionRegex,
		want: tc.major(m.Toolchains), source: m.Source + ", toolchains." + tc.key,
	}
}

// installHint is the install line for the toolchain on this machine. Without
// versions (no manifest, or one with no toolchains: block) it names only the
// download page: a package id would need a version nobody gave.
func (tc toolchain) installHint(m *TemplateManifest) string {
	return tc.installHintOn(runtime.GOOS, m)
}

func (tc toolchain) installHintOn(goos string, m *TemplateManifest) string {
	if m == nil || m.Toolchains == nil {
		return toolInstallHint("", tc.what, "", "", tc.docURL)
	}
	major := tc.major(m.Toolchains)
	what := fmt.Sprintf("%s, version %d", tc.what, major)
	if tc.wingetCurrent != "" && goos == "windows" {
		// Which package holds this version changes over time; setup asks winget.
		return "Install " + what + ": gh optivem environment setup --lang " + tc.lang + "   (then restart the terminal)\n    " +
			"Download: " + tc.docURL
	}
	if tc.brewCurrent != "" && goos == "darwin" {
		// Which package holds this version changes when a new one is released.
		versioned := forMajor(tc.brew, major)
		return "Install " + what + ": brew install " + versioned + "\n    " +
			fmt.Sprintf("If Homebrew has no %s, version %d is still its newest one: brew install %s\n    ", strings.TrimPrefix(versioned, "--cask "), major, tc.brewCurrent) +
			"Download: " + tc.docURL
	}
	return toolInstallHint(goos, what, forMajor(tc.winget, major), forMajor(tc.brew, major), tc.docURL)
}

// verifyInstalled checks that the toolchain's binary is on PATH.
func (tc toolchain) verifyInstalled(m *TemplateManifest) error {
	if _, err := exec.LookPath(tc.bin); err != nil {
		return errors.New(tc.bin + " not found on PATH.\n    " + tc.installHint(m))
	}
	return nil
}

// remedy is what to do about a missing or wrong-version toolchain: use an
// installed one that matches, else install it.
func (tc toolchain) remedy(m *TemplateManifest) string {
	if !tc.searchInstalled {
		return tc.installHint(m)
	}
	major := tc.major(m.Toolchains)
	return findJDK(major).hint(major, tc.installHint(m))
}

// verifyVersion checks that the toolchain is on PATH in the version m names.
func (tc toolchain) verifyVersion(m *TemplateManifest) error {
	if _, err := exec.LookPath(tc.bin); err != nil {
		return errors.New(tc.bin + " not found on PATH.\n    " + tc.remedy(m))
	}
	if err := tc.version(m).run(execRun); err != nil {
		return fmt.Errorf("%w.\n    %s", err, tc.remedy(m))
	}
	return nil
}

// versionCheck asks a tool for its version and compares the major version.
type versionCheck struct {
	tool   string
	cmd    []string
	regex  *regexp.Regexp
	want   int
	source string // where want comes from, for the error
}

// versionMismatchError: the tool runs, in another major version.
type versionMismatchError struct{ msg string }

func (e *versionMismatchError) Error() string { return e.msg }

func (v *versionCheck) run(run func(name string, args ...string) (string, error)) error {
	cmdLine := strings.Join(v.cmd, " ")
	out, err := run(v.cmd[0], v.cmd[1:]...)
	if err != nil {
		return fmt.Errorf("'%s' failed: %w: %s", cmdLine, err, strings.TrimSpace(out))
	}
	var found []string
	for _, match := range v.regex.FindAllStringSubmatch(out, -1) {
		if match[1] == strconv.Itoa(v.want) {
			return nil
		}
		found = appendUnique(found, match[1])
	}
	if len(found) == 0 {
		return fmt.Errorf("'%s' reported no version, need %d (%s); it printed: %q", cmdLine, v.want, v.source, strings.TrimSpace(out))
	}
	return &versionMismatchError{fmt.Sprintf("%s: found version %s, need %d (%s)", v.tool, strings.Join(found, ", "), v.want, v.source)}
}

// compilerChecksFor returns the presence checks for the toolchains of langs:
// what init needs. Duplicates in langs are deduped. Unknown language strings
// are silently skipped (the language-flag validators in resolveLangs /
// IsValidLang run earlier and reject anything outside the known set, so
// reaching this dispatcher with an unknown value would be a programmer error,
// not user input). m only fills the install hints and may be nil.
func compilerChecksFor(langs []string, m *TemplateManifest) []check {
	var out []check
	for _, tc := range toolchainsFor(langs) {
		out = append(out, check{tc.bin, func() error { return tc.verifyInstalled(m) }, "installed"})
	}
	return out
}

// toolchainChecks returns the checks `environment verify` runs for langs: each
// toolchain is installed in the version the template's manifest names. A
// manifest that cannot be read, or names no versions, is a failed check of its
// own; the toolchains are then still checked for presence, so one run reports
// everything that is broken.
func toolchainChecks(langs []string) []check {
	m, err := loadToolchainManifest(langs)
	if err != nil {
		failed := check{"toolchain versions", func() error { return err }, ""}
		return append([]check{failed}, compilerChecksFor(langs, nil)...)
	}
	var out []check
	for _, tc := range toolchainsFor(langs) {
		out = append(out, check{tc.bin, func() error { return tc.verifyVersion(m) },
			fmt.Sprintf("installed, version %d (%s)", tc.major(m.Toolchains), m.Source)})
	}
	return out
}
