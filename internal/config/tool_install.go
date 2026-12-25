// Package config — install table for `environment setup`.
//
// Every local tool `environment verify` can find missing, and how to put it
// there. The install strings live here, next to the checks in tool_checks.go,
// and the checks' failure messages are built from the same constants, so the
// two cannot drift: the hint `verify` prints is the command `setup` runs.
//
// Tiers bound what setup attempts:
//
//  1. auto-installable, unattended — Go, actionlint, Git Bash, Node, Java, .NET
//  2. installable, a human finishes — gh (then `gh auth login`), Claude Code
//     (then run `claude` once and sign in)
//  3. human-only — Docker Desktop and the credentials. Not in this table:
//     setup detects and instructs, it never installs them.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/log"
)

// Command-line tokens shared by the install probes and PowerShell calls.
const (
	versionFlag         = "--version"
	powershellExe       = "powershell.exe"
	powershellNoProfile = "-NoProfile"
	powershellCommand   = "-Command"
)

// Install hints shared with the failure messages in tool_checks.go.
const (
	ghInstallURL         = "https://cli.github.com/"
	gitBashInstallURL    = "https://git-scm.com/download/win"
	actionlintGoPackage  = "github.com/rhysd/actionlint/cmd/actionlint@v1"
	claudeInstallURL     = "https://claude.com/claude-code"
	claudeWindowsInstall = "irm https://claude.ai/install.ps1 | iex"
	claudeUnixInstall    = "curl -fsSL https://claude.ai/install.sh | bash"
	goInstallURL         = "https://go.dev/dl/"
	npmInstallURL        = "https://nodejs.org/"
	dotnetInstallURL     = "https://dotnet.microsoft.com/download"
	javaInstallURL       = "https://adoptium.net/"
)

// installTier is how far setup can take a tool; see the package comment.
type installTier int

const (
	tierAuto          installTier = 1
	tierHumanFinishes installTier = 2
)

// installKind is the mechanism that installs a tool on Windows.
type installKind int

const (
	// installWinget: `winget install --id <winget> -e`.
	installWinget installKind = iota
	// installPowerShell: run the PowerShell command in installTool.script.
	installPowerShell
	// installGoInstall: `go install <goPackage>`; needs Go runnable first.
	installGoInstall
)

// installTool is one row of the table.
type installTool struct {
	label string
	// probe is the command that proves the tool runs (not merely that a file
	// of that name sits on PATH): probe[0] must resolve on PATH and the whole
	// command must exit 0.
	probe []string
	tier  installTier
	kind  installKind

	winget    string // winget package id (installWinget)
	script    string // PowerShell command (installPowerShell)
	goPackage string // package@version (installGoInstall)

	// docURL is where to install it by hand: the fallback on platforms setup
	// does not automate, and the pointer in a failure message.
	docURL string
	// unixHint overrides docURL as the manual-install pointer off Windows
	// when there is a one-line command to give instead of a page.
	unixHint string

	// pathDir returns a directory the install leaves the tool in that the
	// installer itself declines to add to PATH. Nil when the installer
	// handles PATH. goBin is the runner for `go env GOPATH`.
	pathDir func(r *installer) (string, error)

	// needs is the label of a tool that must run first (actionlint needs Go).
	needs string

	// version, when set, is the version the tool must have for the probe to
	// pass: a language toolchain in another major version is not good enough.
	version *versionCheck
	// wingetCurrent is an alternative to winget; see toolchain.wingetCurrent.
	wingetCurrent string
	// searchInstalled: see toolchain.searchInstalled.
	searchInstalled bool
}

// claudeBinDir is where claude.ai/install.ps1 drops claude.exe without
// touching PATH. Built from the user profile rather than $HOME because the
// installer installs relative to the Windows profile.
func claudeBinDir(*installer) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// goBinDir is $(go env GOPATH)/bin, where `go install` puts binaries and the
// Go installer does not add to PATH.
func goBinDir(r *installer) (string, error) {
	out, err := r.run("go", "env", "GOPATH")
	if err != nil {
		return "", err
	}
	gopath := strings.TrimSpace(out)
	if gopath == "" {
		return "", os.ErrNotExist
	}
	return filepath.Join(gopath, "bin"), nil
}

// installTable returns every installable tool, tier 1 and 2, in dependency
// order: Go before actionlint. Language toolchains are included only for the
// requested langs (deduped, unknown values skipped — same contract as
// compilerChecksFor), in the versions m names; m may be nil without langs.
func installTable(langs []string, m *TemplateManifest) []installTool {
	tools := []installTool{
		{label: "GitHub CLI", probe: []string{"gh", versionFlag}, tier: tierHumanFinishes,
			kind: installWinget, winget: "GitHub.cli", docURL: ghInstallURL},
		{label: "Git Bash", probe: []string{"bash", versionFlag}, tier: tierAuto,
			kind: installWinget, winget: "Git.Git", docURL: gitBashInstallURL},
		{label: "Go", probe: []string{"go", "version"}, tier: tierAuto,
			kind: installWinget, winget: "GoLang.Go", docURL: goInstallURL, pathDir: goBinDir},
		{label: "actionlint", probe: []string{"actionlint", versionFlag}, tier: tierAuto,
			kind: installGoInstall, goPackage: actionlintGoPackage,
			docURL: "https://github.com/rhysd/actionlint", pathDir: goBinDir, needs: "Go"},
		{label: "Claude Code", probe: []string{"claude", versionFlag}, tier: tierHumanFinishes,
			kind: installPowerShell, script: claudeWindowsInstall,
			docURL: claudeInstallURL, unixHint: claudeUnixInstall, pathDir: claudeBinDir},
	}
	for _, tc := range toolchainsFor(langs) {
		major := tc.major(m.Toolchains)
		t := installTool{label: fmt.Sprintf("%s %d", tc.label, major), probe: tc.probe, tier: tierAuto,
			kind: installWinget, winget: forMajor(tc.winget, major), wingetCurrent: tc.wingetCurrent,
			docURL: tc.docURL, version: tc.version(m), searchInstalled: tc.searchInstalled}
		tools = append(tools, t)
	}
	return tools
}

// installOutcome is what ensure did about one tool.
type installOutcome int

const (
	// outcomeAlreadyInstalled: the probe passed, nothing was touched.
	outcomeAlreadyInstalled installOutcome = iota
	// outcomeInstalled: setup installed it and the re-probe passed.
	outcomeInstalled
	// outcomeManual: setup does not automate this tool on this platform; the
	// caller prints the manual-install pointer. Not a failure: `verify`
	// reports the true state afterwards.
	outcomeManual
	// outcomeElsewhere: the version is installed but is not the default; setup
	// installs no second copy and leaves the default alone.
	outcomeElsewhere
)

// installer carries the seams setup runs through, so the install flow can be
// exercised without a package manager.
type installer struct {
	// goos selects the backend. Only "windows" (winget) is automated; every
	// other value yields outcomeManual.
	goos string
	// lookPath resolves a command on the current process PATH.
	lookPath func(file string) (string, error)
	// run executes a command and returns its combined output.
	run func(name string, args ...string) (string, error)
	// refreshPath re-reads the persisted PATH into this process.
	refreshPath func() error
	// persistPath adds dir to the user's persisted PATH, idempotently, and
	// reports whether it changed anything.
	persistPath func(dir string) (added bool, err error)
	// say prints one line of progress.
	say func(format string, args ...any)
	// tokens checks and renews the GitHub tokens; nil skips the step.
	tokens func() error
	// findJDK looks for an installed JDK that is not the default.
	findJDK func(major int) jdkResult
	// elsewhere holds the lines for each tool found but not the default.
	elsewhere []string
}

func execRun(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

// probe reports whether the tool runs: its command resolves on PATH and its
// version command exits 0. Asked of the tool itself rather than of
// `command -v`, which is true of a half-finished install or a shim whose
// target has gone.
func (r *installer) probe(t installTool) error {
	if _, err := r.lookPath(t.probe[0]); err != nil {
		return fmt.Errorf("%s not found on PATH", t.probe[0])
	}
	if out, err := r.run(t.probe[0], t.probe[1:]...); err != nil {
		return fmt.Errorf("'%s' failed: %w\n%s", strings.Join(t.probe, " "), err, strings.TrimSpace(out))
	}
	if t.version != nil {
		return t.version.run(r.run)
	}
	return nil
}

// firstVersionRegex matches the newest version in the output of
// `winget show --versions`, which lists one per line, newest first.
var firstVersionRegex = regexp.MustCompile(`(?m)^\s*(\d+)\.\d`)

// pickPackage settles which winget package installs t. winget gives a Node.js
// release line its own package only once a newer line replaces it; until then
// the line is in the "current" package. The one whose newest version has the
// wanted major is the one to install.
func (r *installer) pickPackage(t installTool) (string, error) {
	if t.wingetCurrent == "" || t.version == nil {
		return t.winget, nil
	}
	var tried []string
	for _, id := range []string{t.winget, t.wingetCurrent} {
		out, err := r.run("winget", "show", "--id", id, "-e", "--source", "winget", "--versions", "--accept-source-agreements")
		if err != nil {
			tried = append(tried, fmt.Sprintf("%s: %v: %s", id, err, strings.TrimSpace(out)))
			continue
		}
		newest := firstVersionRegex.FindStringSubmatch(out)
		if newest != nil && newest[1] == strconv.Itoa(t.version.want) {
			return id, nil
		}
		tried = append(tried, fmt.Sprintf("%s: its newest version is not %d.x", id, t.version.want))
	}
	return "", fmt.Errorf("%s: no winget package found for version %d (%s).\n    %s\n    Install by hand: %s",
		t.label, t.version.want, t.version.source, strings.Join(tried, "\n    "), t.docURL)
}

// packageInstalled asks winget's package database whether id is installed.
// A PATH-free answer, which is the point: `winget list --id <id> -e` exits 0
// when installed and non-zero otherwise, whatever this process's PATH holds.
func (r *installer) packageInstalled(id string) bool {
	_, err := r.run("winget", "list", "--id", id, "-e")
	return err == nil
}

// ensure makes t runnable, or says why it could not.
//
// Windows flow, each step carrying the reasoning of a real clean-room failure:
//
//  1. Probe first; a runnable tool (for a toolchain: in the version the
//     template names) is left alone.
//  2. If not on PATH but winget's database lists it, the usual cause is a PATH
//     that predates the install: refresh and ask again. Installing a package
//     that is already present cannot succeed (winget answers "no upgrade
//     applicable"), so a naive install-then-check reports a false failure.
//  3. Install. winget's exit status is advisory only: several non-zero codes
//     leave the package installed, so the re-probe decides, and the status is
//     kept for the error message so a real failure names its cause.
//  4. Refresh PATH (a fresh install stays "command not found" in the process
//     that ran it) and re-probe. Success is asserted by a tool that runs,
//     never inferred from an exit code or a database row.
func (r *installer) ensure(t installTool) (installOutcome, error) {
	perr := r.probe(t)
	if perr == nil {
		return outcomeAlreadyInstalled, nil
	}
	if t.searchInstalled && r.findJDK != nil {
		outcome, done, err := r.useInstalled(t)
		if done || err != nil {
			return outcome, err
		}
	}
	if r.goos != "windows" {
		return outcomeManual, nil
	}
	if t.kind == installWinget {
		id, err := r.pickPackage(t)
		if err != nil {
			return 0, err
		}
		t.winget = id
	}
	found, err := r.recoverExisting(t)
	if err != nil {
		return 0, err
	}
	if found {
		return outcomeAlreadyInstalled, nil
	}

	r.say("%s: installing ...", t.label)
	out, runErr := r.runInstall(t)
	if runErr != nil {
		r.say("%s: install command exited with an error (%v); the re-probe decides.", t.label, runErr)
	}
	if err := r.refreshPath(); err != nil {
		return 0, fmt.Errorf("%s: could not refresh PATH after install: %w", t.label, err)
	}
	// Declined-PATH installers: the directory exists now, so put it on PATH
	// before the re-probe. A failure to resolve it is only fatal if the
	// re-probe fails too (it then names both causes).
	pathErr := r.fixInstallDirPath(t)
	if perr := r.probe(t); perr != nil {
		if pathErr != nil {
			perr = fmt.Errorf("%v; PATH fix also failed: %v", perr, pathErr)
		}
		var mismatch *versionMismatchError
		if errors.As(perr, &mismatch) {
			return 0, fmt.Errorf("%s: the old version still answers after the install (%v; install exit: %v).\n    "+
				"Open a new terminal and run 'gh optivem environment verify'; if it still finds the old version, uninstall that one or put the new one first on PATH.\n    Install output:\n%s\n    Install by hand: %s",
				t.label, perr, runErr, strings.TrimSpace(out), t.docURL)
		}
		return 0, fmt.Errorf("%s is still not runnable after the install (%v; install exit: %v).\n    Install output:\n%s\n    Install by hand: %s",
			t.label, perr, runErr, strings.TrimSpace(out), t.docURL)
	}
	return outcomeInstalled, nil
}

// useInstalled looks for an installed JDK of t's version. done is true when
// there is nothing to install: one was found, or the PATH refresh showed that
// the default is right after all.
func (r *installer) useInstalled(t installTool) (outcome installOutcome, done bool, err error) {
	res := r.findJDK(t.version.want)
	for _, p := range res.problems {
		r.say("%s: %s", t.label, p)
	}
	if res.home == "" {
		return 0, false, nil
	}
	// A terminal opened before an install has an old PATH.
	if r.goos == "windows" {
		if err := r.refreshPath(); err != nil {
			return 0, false, fmt.Errorf("%s: could not refresh PATH: %w", t.label, err)
		}
		if r.probe(t) == nil {
			return outcomeAlreadyInstalled, true, nil
		}
	}
	lines := append([]string{fmt.Sprintf("%s: %s It is not the default, which is left as it is; nothing was installed. To use it, in bash (Git Bash on Windows):",
		t.label, res.found(t.version.want))}, res.exportLines()...)
	for _, line := range lines {
		r.say("%s", line)
	}
	r.elsewhere = append(r.elsewhere, strings.Join(lines, "\n      "))
	return outcomeElsewhere, true, nil
}

// recoverExisting makes an already-installed but unrunnable t runnable without
// reinstalling it. It returns true when t now runs.
func (r *installer) recoverExisting(t installTool) (bool, error) {
	// Installed earlier into a directory the installer never put on PATH
	// (Claude Code's ~/.local/bin, Go's GOPATH/bin): fix PATH rather than
	// reinstalling. A failure to resolve the directory is not an error here -
	// the tool may simply be absent, and the install below follows.
	if dir, derr := r.installDir(t); derr == nil && dirExists(dir) {
		if err := r.ensurePath(dir); err != nil {
			return false, fmt.Errorf("%s: %w", t.label, err)
		}
		if r.probe(t) == nil {
			return true, nil
		}
	}
	if t.kind != installWinget || !r.packageInstalled(t.winget) {
		return false, nil
	}
	r.say("%s: in the winget package database (%s) but this shell does not find it - refreshing PATH and asking again.", t.label, t.winget)
	if err := r.refreshPath(); err != nil {
		return false, fmt.Errorf("%s: could not refresh PATH: %w", t.label, err)
	}
	if r.probe(t) == nil {
		return true, nil
	}
	r.say("%s (%s) still does not run after the PATH refresh - installing over it.", t.label, t.winget)
	return false, nil
}

// runInstall runs t's install command and returns its output and exit error.
func (r *installer) runInstall(t installTool) (string, error) {
	switch t.kind {
	case installWinget:
		// Without the --accept-* flags winget stops on a licence prompt the
		// first time it sees a source or package - on a fresh machine, always.
		return r.run("winget", "install", "--id", t.winget, "-e", "--source", "winget",
			"--accept-source-agreements", "--accept-package-agreements")
	case installPowerShell:
		return r.run(powershellExe, powershellNoProfile, powershellCommand, t.script)
	case installGoInstall:
		return r.run("go", "install", t.goPackage)
	}
	return "", nil
}

// fixInstallDirPath puts t's install directory on PATH, returning the failure
// (if any) for the caller to report alongside a failed re-probe.
func (r *installer) fixInstallDirPath(t installTool) error {
	dir, derr := r.installDir(t)
	if derr != nil {
		if errors.Is(derr, errNoPathDir) {
			return nil
		}
		return derr
	}
	return r.ensurePath(dir)
}

// newInstaller wires the real seams.
func newInstaller(say func(format string, args ...any)) *installer {
	return &installer{
		goos:        runtime.GOOS,
		lookPath:    exec.LookPath,
		run:         execRun,
		refreshPath: refreshProcessPath,
		persistPath: persistUserPath,
		say:         say,
		findJDK:     findJDK,
	}
}

// mergePath appends to current every entry of persisted that current does not
// already hold. Comparison ignores a trailing separator and, when fold is
// set, case (Windows paths). The order of current is preserved, so nothing
// already resolving can be shadowed by the merge.
func mergePath(current, persisted, sep string, fold bool) string {
	norm := func(p string) string {
		p = strings.TrimRight(strings.TrimSpace(p), `\/`)
		if fold {
			p = strings.ToLower(p)
		}
		return p
	}
	have := map[string]bool{}
	for _, e := range strings.Split(current, sep) {
		if e = norm(e); e != "" {
			have[e] = true
		}
	}
	merged := current
	for _, e := range strings.Split(persisted, sep) {
		n := norm(e)
		if n == "" || have[n] {
			continue
		}
		have[n] = true
		if merged != "" && !strings.HasSuffix(merged, sep) {
			merged += sep
		}
		merged += strings.TrimSpace(e)
	}
	return merged
}

// refreshProcessPath re-reads the machine and user PATH from the registry
// (installers write there; this process keeps the copy it started with) and
// merges any new entries into the process PATH. An empty read is an error:
// merging nothing is indistinguishable from a successful no-op, and the
// later lookups would then fail for the wrong reason.
func refreshProcessPath() error {
	out, err := execRun(powershellExe, powershellNoProfile, powershellCommand,
		`[Environment]::ExpandEnvironmentVariables([Environment]::GetEnvironmentVariable("Path","Machine") + ";" + [Environment]::GetEnvironmentVariable("Path","User"))`)
	if err != nil {
		return fmt.Errorf("reading PATH back from the registry: %w\n%s", err, strings.TrimSpace(out))
	}
	persisted := strings.TrimSpace(out)
	if persisted == "" || persisted == ";" {
		return fmt.Errorf("PATH read back from the registry was empty")
	}
	return os.Setenv("PATH", mergePath(os.Getenv("PATH"), persisted, ";", true))
}

// installDir returns the declined-PATH directory for t, or ("", nil) when the
// tool's installer handles PATH itself.
func (r *installer) installDir(t installTool) (string, error) {
	if t.pathDir == nil {
		return "", errNoPathDir
	}
	return t.pathDir(r)
}

var errNoPathDir = errors.New("tool has no declined-PATH directory")

func dirExists(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

// ensurePath makes dir resolve in this run and in every future shell, and says
// exactly what it did and where. Only dir is ever named: the rest of the PATH
// value is neither read back to the user nor logged.
func (r *installer) ensurePath(dir string) error {
	added, err := r.persistPath(dir)
	if err != nil {
		return fmt.Errorf("could not add %s to the user PATH: %w", dir, err)
	}
	if added {
		r.say("PATH: added %s to the user PATH (HKCU\\Environment, value Path).", dir)
	} else {
		r.say("PATH: %s is already on the user PATH.", dir)
	}
	return os.Setenv("PATH", mergePath(os.Getenv("PATH"), dir, ";", true))
}

// persistUserPath appends dir to the user PATH in HKCU\Environment unless an
// equivalent entry (case-insensitive, trailing backslash ignored) is already
// there. Only the user scope is written: no elevation, and machine PATH is
// not ours to edit. Note [Environment]::SetEnvironmentVariable stores the
// value as a plain string, so a %VAR% reference in the user PATH is kept as
// written but no longer re-expanded by the registry type.
func persistUserPath(dir string) (bool, error) {
	quoted := strings.ReplaceAll(dir, "'", "''")
	script := `$d='` + quoted + `'; ` +
		`$cur=[Environment]::GetEnvironmentVariable('Path','User'); if ($null -eq $cur) { $cur='' }; ` +
		`$has=$false; foreach ($e in $cur -split ';') { if ($e.Trim().TrimEnd('\') -ieq $d.TrimEnd('\')) { $has=$true } }; ` +
		`if ($has) { 'present' } else { ` +
		`[Environment]::SetEnvironmentVariable('Path', ($cur.TrimEnd(';') + ';' + $d).TrimStart(';'), 'User'); 'added' }`
	out, err := execRun(powershellExe, powershellNoProfile, powershellCommand, script)
	if err != nil {
		return false, fmt.Errorf("%w\n%s", err, strings.TrimSpace(out))
	}
	switch strings.TrimSpace(out) {
	case "added":
		return true, nil
	case "present":
		return false, nil
	}
	return false, fmt.Errorf("unexpected output from the PATH update: %q", strings.TrimSpace(out))
}

// SetupEnvironment is `gh optivem environment setup`: install every tier-1 and
// tier-2 tool that is missing, fix the PATH entries the upstream installers
// decline to write, check and renew the GitHub tokens (tokenSetup), then run
// the read-only VerifyEnvironment to report the true remaining state, and
// finish with what only a human can do.
//
// The toolchain versions come from the template's template.yaml. When that
// cannot be read or names no versions, setup stops before installing anything.
//
// The returned error covers installs that were attempted and failed, or whose
// prerequisite failed. Items that are merely outstanding for the human
// (Docker, sign-in, credentials) are reported, not returned: they are the
// expected end state, not a malfunction of setup.
func SetupEnvironment(langs []string) error {
	m, err := loadToolchainManifest(langs)
	if err != nil {
		return fmt.Errorf("nothing was installed: %w", err)
	}
	r := newInstaller(func(format string, args ...any) { log.Infof(format, args...) })
	r.tokens = newTokenSetup(r.say).run
	return setupEnvironment(r, langs, m, VerifyEnvironment)
}

// setupEnvironment is the testable form: the installer and the closing verify
// are supplied by the caller.
func setupEnvironment(r *installer, langs []string, m *TemplateManifest, verify func([]string) error) error {
	skipClaude, err := claudeCheckSkipped()
	if err != nil {
		return err
	}

	log.Section("Installing:")
	var failures []string
	var manual []installTool
	failed := map[string]bool{}
	for _, t := range installTable(langs, m) {
		if t.label == "Claude Code" && skipClaude {
			log.Info("Skipping Claude Code (" + skipClaudeCheckEnv + " set).")
			continue
		}
		if t.needs != "" && failed[t.needs] {
			failed[t.label] = true
			failures = append(failures, fmt.Sprintf("%s: not attempted - it needs %s, which could not be installed.", t.label, t.needs))
			log.Errorf("  %s: skipped (needs %s)", t.label, t.needs)
			continue
		}
		outcome, err := r.ensure(t)
		switch {
		case err != nil:
			failed[t.label] = true
			failures = append(failures, err.Error())
			log.Errorf("  %s: FAILED", t.label)
		case outcome == outcomeAlreadyInstalled:
			log.Successf("  %s: already installed", t.label)
		case outcome == outcomeInstalled:
			log.Successf("  %s: installed", t.label)
		case outcome == outcomeManual:
			manual = append(manual, t)
			log.Warnf("  %s: not automated on %s", t.label, r.goos)
		case outcome == outcomeElsewhere:
			log.Warnf("  %s: installed, not the default", t.label)
		}
	}

	var tokenErr error
	if r.tokens != nil {
		log.Section("GitHub tokens:")
		if tokenErr = r.tokens(); tokenErr != nil {
			log.Errorf("  %v", tokenErr)
		}
	}

	log.Section("Checking the result:")
	verifyErr := verify(langs)

	printOutstanding(r, manual, skipClaude, verifyErr)

	if len(failures) > 0 {
		return errors.Join(fmt.Errorf("%d install(s) failed:\n  %s", len(failures), strings.Join(failures, "\n  ")), tokenErr)
	}
	return tokenErr
}

// printOutstanding prints only what is genuinely left for the human.
func printOutstanding(r *installer, manual []installTool, skipClaude bool, verifyErr error) {
	log.Section("What is left for you:")
	left := false
	item := func(format string, args ...any) {
		left = true
		log.Infof("  - "+format, args...)
	}
	for _, t := range manual {
		hint := t.docURL
		if t.unixHint != "" {
			hint = t.unixHint
		}
		item("Install %s (not automated on %s): %s", t.label, r.goos, hint)
	}
	for _, lines := range r.elsewhere {
		item("%s", lines)
	}
	if verifyDockerInstalled() != nil || verifyDockerRunning() != nil {
		item("Docker: install and start Docker Desktop - setup never installs it (licence acceptance, WSL2, reboot): %s", "https://www.docker.com/products/docker-desktop")
	}
	var scopes []scopeStatus
	var scopeErr error
	if verifyGhInstalled() == nil {
		if verifyGhAuth(&scopes, &scopeErr) != nil {
			item("GitHub: run `gh auth login -s workflow`")
		} else if scopeErr != nil {
			item("GitHub: %s", strings.ReplaceAll(scopeErr.Error(), "\n    ", " "))
		}
	}
	if !skipClaude {
		item("Claude Code sign-in: run `claude` once and sign in. Setup cannot tell whether you already have - `claude` has no non-interactive sign-in check.")
	}
	// The GitHub token step and verify have put the saved values into this run.
	if missing := missingRequiredEnvNames(); len(missing) > 0 {
		item("Set credentials (see docs/setup.md#environment-variables): %s", strings.Join(missing, ", "))
	}
	if !left {
		log.Success("  nothing")
	}
	if verifyErr == nil {
		log.Success("`gh optivem environment verify` passes.")
	} else {
		log.Info("Re-run `gh optivem environment verify` once the items above are done.")
	}
}
