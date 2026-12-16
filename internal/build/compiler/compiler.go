// Package compiler runs source-level compile sequences for one tier of a
// scaffolded project, dispatching by language.
//
// Compile is the entry point used by the `gh optivem compile` Cobra commands
// (compile_commands.go) and, indirectly, the structural-cycle compile_all
// action — which shells out to `gh optivem compile`. CompileIn is the same
// dispatch keyed only on (lang, cwd), for callers without a TierSpec — most
// importantly internal/steps.VerifyCompileSystem / VerifyCompileTests, which
// `gh optivem init` calls against a freshly-cloned shop variant before the
// YAML is in scope.
//
// Per-language commands compile main source AND unit tests together so a
// structural change cannot silently break test typechecking:
//
//	dotnet     -> dotnet build  (the .sln in the tier root pulls in Tests/)
//	java       -> gradlew compileJava compileTestJava  (src/test/java)
//	typescript -> npm ci && npx tsc --noEmit  (tsconfig include covers tests)
//
// TypeScript runs `npm ci` first because bare `npx tsc --noEmit` errors with
// "This is not the tsc command you are looking for" when no install ever ran.
package compiler

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
)

// Runner abstracts subprocess execution so tests can capture invocations
// without spawning real processes. The real implementation streams the
// child's stdout/stderr through to the user's terminal, matching today's
// `compile-all.sh` verbosity (so warnings — Sonar, nullability, etc. —
// stay visible and failure output stays informative).
type Runner interface {
	Run(commandLine, cwd string) error
}

type passthroughShell struct{}

func (passthroughShell) Run(commandLine, cwd string) error {
	return shell.RunPassthrough(commandLine, cwd)
}

// Compile runs the per-language compile sequence for tier inside repoRoot.
// repoRoot is typically "." (the user's cwd, where gh-optivem.yaml lives);
// tier.Path is appended to form the per-tier cwd. Sequential commands run
// in declaration order; the first non-zero exit halts the rest.
//
// Before exec, the cwd is checked for a per-language sentinel build file
// (e.g. build.gradle for java) so a misconfigured tier path surfaces a
// readable error instead of a raw `fork/exec` / `MSBuild MSB1003` / `npm
// ENOENT` from the underlying tool. The sentinel check is here (not in
// CompileWith) so the unit tests that pass fake paths to CompileWith are
// not coupled to the real filesystem.
func Compile(tier projectconfig.TierSpec, repoRoot string) error {
	cwd := filepath.Join(repoRoot, tier.Path)
	if err := checkTierLayout(tier.Lang, cwd); err != nil {
		return err
	}
	return CompileWith(tier, repoRoot, passthroughShell{})
}

// langSentinels lists the build-manifest filenames that must exist in a
// tier's cwd for it to be a valid compile target. Patterns are matched with
// filepath.Glob, so wildcards are honored (`*.csproj`). Filenames only
// (no executables) — this keeps the check OS-agnostic; e.g. the Gradle
// wrapper is `gradlew.bat` on Windows and `gradlew` elsewhere, but
// `build.gradle` is identical everywhere.
var langSentinels = map[string][]string{
	projectconfig.LangDotnet:     {"*.csproj", "*.sln"},
	projectconfig.LangJava:       {"build.gradle", "build.gradle.kts"},
	projectconfig.LangTypescript: {"package.json"},
}

func checkTierLayout(lang, cwd string) error {
	pats, ok := langSentinels[lang]
	if !ok {
		return nil
	}
	for _, p := range pats {
		matches, _ := filepath.Glob(filepath.Join(cwd, p))
		if len(matches) > 0 {
			return nil
		}
	}
	return fmt.Errorf("compile (%s): no %s in %s — check the tier path in gh-optivem.yaml",
		lang, strings.Join(pats, " or "), cwd)
}

// CompileIn runs the per-language compile sequence in cwd. Same dispatch
// table as Compile, but for callers that already have an absolute cwd and
// no TierSpec — i.e. internal/steps.VerifyCompileSystem / VerifyCompileTests,
// which compile each component of a freshly-cloned shop variant by absolute
// path before any gh-optivem.yaml exists.
func CompileIn(lang, cwd string) error {
	if err := checkTierLayout(lang, cwd); err != nil {
		return err
	}
	return runCommands(lang, cwd, passthroughShell{})
}

// CompileWith is the testable variant of Compile. Production callers use
// Compile, which injects the passthrough Runner. Tests inject a fake Runner
// to assert the dispatched command sequence.
func CompileWith(tier projectconfig.TierSpec, repoRoot string, sh Runner) error {
	return runCommands(tier.Lang, filepath.Join(repoRoot, tier.Path), sh)
}

func runCommands(lang, cwd string, sh Runner) error {
	cmds, err := commandsFor(lang)
	if err != nil {
		return err
	}
	for _, c := range cmds {
		if err := sh.Run(c, cwd); err != nil {
			return fmt.Errorf("compile (%s) %q in %s: %w", lang, c, cwd, err)
		}
	}
	return nil
}

// HasRecipe reports whether Compile knows a compile sequence for lang.
// System tiers may declare any language (system.lang is informational), so
// callers compiling a system tier check this first and skip with a message
// rather than fail on a language gh optivem has no recipe for.
func HasRecipe(lang string) bool {
	_, err := commandsFor(lang)
	return err == nil
}

// commandsFor returns the command sequence for the given language. Returned
// command lines are bash-style; shell.RunPassthrough splits them on
// whitespace and normalizes the executable path cross-platform via
// pathx.NormalizeExe — so `.\gradlew.bat` works on Windows and resolves to
// `./gradlew` elsewhere.
func commandsFor(lang string) ([]string, error) {
	switch lang {
	case projectconfig.LangDotnet:
		return []string{"dotnet build"}, nil
	case projectconfig.LangJava:
		return []string{`.\gradlew.bat compileJava compileTestJava`}, nil
	case projectconfig.LangTypescript:
		return []string{"npm ci", "npx tsc --noEmit"}, nil
	default:
		return nil, fmt.Errorf("compile: unsupported lang %q (want one of %q, %q, %q)",
			lang, projectconfig.LangDotnet, projectconfig.LangJava, projectconfig.LangTypescript)
	}
}

// lintCommandsFor returns the lint / format-check sequence for lang, the one
// the repos' own pre-commit scripts run after compiling: checkstyle for java,
// the project's lint script for typescript (skipped when package.json has
// none), `dotnet format --verify-no-changes` for dotnet.
func lintCommandsFor(lang string) ([]string, error) {
	switch lang {
	case projectconfig.LangDotnet:
		return []string{"dotnet format --verify-no-changes --verbosity quiet"}, nil
	case projectconfig.LangJava:
		return []string{`.\gradlew.bat checkstyleMain`}, nil
	case projectconfig.LangTypescript:
		return []string{"npm run lint --if-present --silent"}, nil
	default:
		return nil, fmt.Errorf("lint: unsupported lang %q (want one of %q, %q, %q)",
			lang, projectconfig.LangDotnet, projectconfig.LangJava, projectconfig.LangTypescript)
	}
}

// Lint runs the per-language lint / format check for tier inside repoRoot,
// after the same sentinel check as Compile. The first non-zero exit halts the
// rest.
func Lint(tier projectconfig.TierSpec, repoRoot string) error {
	cwd := filepath.Join(repoRoot, tier.Path)
	if err := checkTierLayout(tier.Lang, cwd); err != nil {
		return err
	}
	return LintWith(tier, repoRoot, passthroughShell{})
}

// LintWith is the testable variant of Lint.
func LintWith(tier projectconfig.TierSpec, repoRoot string, sh Runner) error {
	cwd := filepath.Join(repoRoot, tier.Path)
	cmds, err := lintCommandsFor(tier.Lang)
	if err != nil {
		return err
	}
	for _, c := range cmds {
		if err := sh.Run(c, cwd); err != nil {
			return fmt.Errorf("lint (%s) %q in %s: %w", tier.Lang, c, cwd, err)
		}
	}
	return nil
}
