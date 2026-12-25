// Package config provides CLI parsing, validation, and the Config struct.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
	"github.com/optivem/gh-optivem/internal/kernel/cmdctx"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/kernel/version"
)

// RawInputs captures the raw CLI flag values before any resolution/defaulting.
// Surfaced in the startup banner so the user can audit exactly what they typed
// (vs. the resolved/derived values the scaffold will actually act on).
type RawInputs struct {
	Repo         string // --repo as-passed
	TemplateRef  string // --template-ref before resolving empty → baked-in SHA → latest meta-v*
	TestLang     string // --test-lang (required; the system-test tier's language is independent of the impl lang)
	VerifyLevel  string // --verify-level as-passed (flag default: "release")
	WorkDir      string // --workdir before defaulting to temp dir
	KeepLocal    bool   // --keep-local flag as-passed
	RandomSuffix bool   // --random-suffix flag as-passed
}

type Config struct {
	Owner        string
	Repo         string
	FullRepo     string
	SystemName   string
	Arch         string // "monolith" or "multitier"
	RepoStrategy string // "monorepo" or "multirepo"

	// BranchingStrategy is how the team works (pluginsettings.BranchingStrategies).
	// Its one home is .claude/optivem.json, never gh-optivem.yaml.
	BranchingStrategy string

	Raw RawInputs

	// UserSetFlags is the set of flag names the user passed explicitly on the
	// command line (populated via flag.Visit after flag.Parse). Lets the banner
	// distinguish user-provided values from defaults by appending "(default)"
	// to unset flags.
	UserSetFlags map[string]bool

	Lang         string // monolith only
	BackendLang  string // multitier only
	FrontendLang string // multitier (and microservices) frontend
	TestLang     string

	// BackendServices is the microservices backend: one entry per declared
	// service location, in sorted-name order. Empty for monolith/multitier
	// (which carry a single backend via Lang / BackendLang+BackendPath).
	// Authored only from the loaded gh-optivem.yaml backend-services: map
	// (mirroring external-systems:, D7) — never from --backend-* flags, which
	// can't bind arbitrary per-service names. Scaffolding iterates this slice
	// to produce one backend scaffold per service.
	BackendServices []BackendService

	// Tier paths written into gh-optivem.yaml. Each is required when Arch is
	// set (the YAML emitter does no path derivation — every call site that
	// produces a Config supplies the paths matching its own on-disk layout).
	// SystemPath applies only to monolith; BackendPath/FrontendPath apply only
	// to multitier. SystemTestPath applies to both.
	SystemPath     string
	SystemTestPath string
	BackendPath    string
	FrontendPath   string

	License string

	// CopyrightHolder names the legal entity in the scaffolded LICENSE's
	// copyright notice, for the licenses whose notice is inline (mit, mit-0,
	// bsd-2-clause, bsd-3-clause, 0bsd; every other license ships verbatim
	// and ignores it). Empty falls back to Owner — a GitHub
	// handle is a serviceable default but not a legal name, so operators who
	// care set this in gh-optivem.yaml. Deliberately absent from `config
	// init`'s prompt: an optional refinement does not earn a question in the
	// zero-config flow.
	CopyrightHolder string

	// ProjectURL is the repository URL whose issues are tracked, written
	// into gh-optivem.yaml as project.url at the "Write gh-optivem.yaml"
	// step. Defaults to the scaffolded repository when --project-url is
	// not given.
	ProjectURL string

	// SourceConfigPath is the absolute path of an on-disk gh-optivem.yaml
	// that init read or was asked to write to via --config / $GH_OPTIVEM_CONFIG
	// (or a pre-existing file at the default CWD path). Empty when init ran
	// with the default path and auto-generated the config in memory —
	// steps.WriteOptivemYAML materializes the only on-disk copy inside the
	// scaffold dir. Downstream guards on SourceConfigPath == "" rely on this
	// contract: empty is not a defensive corner case but the expected state
	// for default-path runs that didn't find a pre-existing file.
	SourceConfigPath string

	// SourceProjectURLWasEmpty records whether project.url in the source
	// gh-optivem.yaml was empty at init startup. The Path A write-back gate
	// reads this so reused-by-title runs (where the URL is already set in
	// the source file) leave the file alone — no churn, no marshalling
	// round-trip that drops comments.
	SourceProjectURLWasEmpty bool

	VerifyLevel   string // "none", "local", "commit", "acceptance", "qa", "release"
	IncludeLegacy bool   // include legacy in runs (local tests, acceptance stage) and in the scaffolded output; off by default
	NoLocalTests  bool   // skip the "Verify local testing" step (runner package over system-test/)
	NoLocalSonar  bool   // skip the "Verify local SonarCloud scan" step (per-component `gh optivem sonar` analysis)
	NoAtdd        bool   // skip the "Install ATDD assets" step (skip copying agents/commands/prompts from shop)
	KeepLocal     bool   // keep the local scaffolded clone dir after a successful run (default: delete it)
	BugReport     bool   // opt in to auto-creating a GitHub issue on failure (default: off)
	Verbose       bool   // enable debug output
	Quiet         bool   // suppress info-level output
	JSON          bool   // print the final summary as one JSON object on stdout; all other output goes to stderr
	LogFile       string // optional path to mirror plain-text log output
	AssumeYes     bool   // skip all interactive confirmations (--report-bug, project-board status-ensure)
	Overwrite     bool   // opt in to scaffolding into repositories that already exist on GitHub
	DryRun        bool   // render the preview of changes to existing repositories, then exit before any remote write

	// Approval is the global auto-approve policy resolved from --auto /
	// --confirm at root command startup. Init reads it in runInit and the
	// scaffolder threads it through to every y/n confirmation site
	// (confirmReposExist, readProjectConfirmation, bug-report) so the
	// policy applies consistently regardless of where the prompt lives.
	// Zero value (Auto=false, ConfirmFloor at the zero tier) is the safe
	// cautious default — confirmations fall through to the interactive
	// prompt.
	Approval     approval.Resolved
	WorkDir      string
	TemplatePath string
	TemplateRef  string // Pinned optivem/greeter ref (SHA, tag, or branch). Never empty.
	// GhOptivemRef, when set, pins every optivem/actions/install-gh-optivem
	// step in the scaffolded workflows to this gh-optivem ref (built from
	// source) instead of the latest release. Hidden --gh-optivem-ref; set by
	// gh-optivem's own acceptance tests so the scaffolded app runs the CLI
	// under test (optivem/gh-optivem#505). Empty: the latest release.
	GhOptivemRef string
	// Template is greeter's template.yaml at TemplateRef: the architectures and
	// languages init accepts (optivem/gh-optivem#427). Never nil after
	// ParseAndValidate.
	Template *TemplateManifest

	DockerHubUsername string
	DockerHubToken    string
	SonarToken        string
	GHCRToken         string
	WorkflowToken     string
	RepoToken         string // Classic PAT with `repo` scope for cross-repo Contents:read+write; also used for consumer-CI-push in multirepo multitier

	// Derived naming
	OwnerPascal   string
	OwnerLower    string
	RepoPascal    string
	RepoNoHyphens string

	// Casings for the generic placeholder passes. OwnerCasings maps the 6
	// company forms (MyCompany / myCompany / my-company / mycompany /
	// my_company / MY_COMPANY) to the user's owner; SysNameCasings maps the
	// 6 system forms (MyShop / myShop / my-shop / myshop / my_shop / MY_SHOP)
	// to the user's system name.
	OwnerCasings   Casings
	SysNameCasings Casings

	// Namespace patterns
	JavaNsOld   string
	JavaNsNew   string
	DotnetNsOld string
	DotnetNsNew string
	TsPkgOld    string
	TsPkgNew    string

	// System name casing variants (template -> user)
	SysNamePascalOld string // "Shop"
	SysNamePascalNew string // "SkyTravel"
	SysNameCamelOld  string // "shop"
	SysNameCamelNew  string // "skyTravel"
	SysNameKebabOld  string // "shop"
	SysNameKebabNew  string // "sky-travel"
	SysNameLowerOld  string // "shop"
	SysNameLowerNew  string // "skytravel"

	// Multi-repo (multitier)
	FrontendRepo     string
	BackendRepo      string
	FrontendFullRepo string
	BackendFullRepo  string

	// Multi-repo (monolith)
	SystemRepo     string
	SystemFullRepo string

	// Microservices frontend repo slug (owner/name), read from the loaded YAML
	// (D5 single frontend). Carried so BuildOptivemYAML re-emits the authored
	// slug without re-deriving. Empty for monolith/multitier.
	FrontendRepoSlug string

	// Set after clone
	RepoDir         string
	FrontendRepoDir string
	BackendRepoDir  string
	SystemRepoDir   string

	// PreExistingRepos is the set of "owner/name" repos that already existed on
	// GitHub when scaffold started (only ever non-empty when Overwrite is set;
	// otherwise confirmReposExist fails the run). CreateRepos skips creating
	// these, and finalize allows a clean working tree for them (re-scaffold of
	// identical content is a no-op) while treating a clean tree on a freshly
	// created repo as a hard error.
	PreExistingRepos map[string]bool
}

// BackendService is one microservices backend service: its identity (the
// backend-services: map key) and the TierSpec facts the scaffolder needs to
// materialize it — repo-relative Path, source Lang, owning Repo slug, and the
// SonarCloud project key. RepoDir is the local clone directory the service's
// code is written into; it is resolved after clone (mono-repo: the shared
// RepoDir; multi-repo: the service's own clone dir). Mirrors how a single
// multitier backend is carried by BackendPath/BackendLang/BackendRepo +
// BackendRepoDir, but one per service.
type BackendService struct {
	Name         string
	Path         string
	Lang         string
	Repo         string
	SonarProject string
	RepoDir      string
}

// Casings is the set of case variants for a single identifier token (owner or
// system name). Produced by OwnerCasings / SystemCasings and consumed by the
// generic placeholder replacement passes in internal/steps.
type Casings struct {
	Pascal    string // "MyCompany"
	Camel     string // "myCompany"
	Kebab     string // "my-company"
	Lower     string // "mycompany" (no separator)
	Snake     string // "my_company"
	Screaming string // "MY_COMPANY"
}

// OwnerCasings derives the 6 case variants from a GitHub owner name. Owner
// names follow GitHub rules (alphanumeric + single hyphens), so word
// boundaries are the hyphens.
func OwnerCasings(owner string) Casings {
	return casingsFromWords(strings.Split(strings.ToLower(owner), "-"))
}

// SystemCasings derives the 6 case variants from a space-separated system
// name, e.g. "Page Turner" → Pascal "PageTurner", Kebab "page-turner", etc.
func SystemCasings(name string) Casings {
	words := strings.Fields(name)
	lower := make([]string, len(words))
	for i, w := range words {
		lower[i] = strings.ToLower(w)
	}
	return casingsFromWords(lower)
}

func casingsFromWords(words []string) Casings {
	if len(words) == 0 {
		return Casings{}
	}
	var pascal, camel strings.Builder
	for i, w := range words {
		if len(w) == 0 {
			continue
		}
		titled := strings.ToUpper(w[:1]) + w[1:]
		pascal.WriteString(titled)
		if i == 0 {
			camel.WriteString(w)
		} else {
			camel.WriteString(titled)
		}
	}
	kebab := strings.Join(words, "-")
	snake := strings.Join(words, "_")
	return Casings{
		Pascal:    pascal.String(),
		Camel:     camel.String(),
		Kebab:     kebab,
		Lower:     strings.Join(words, ""),
		Snake:     snake,
		Screaming: strings.ToUpper(snake),
	}
}

func ToPascalCase(s string) string {
	parts := strings.Split(s, "-")
	var b strings.Builder
	for _, p := range parts {
		if len(p) > 0 {
			b.WriteString(strings.ToUpper(p[:1]) + p[1:])
		}
	}
	return b.String()
}

func ToJavaLower(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "-", ""))
}

// SplitCamelCase splits a camelCase or PascalCase string into words.
// Consecutive uppercase letters are treated as an acronym.
// Examples: "skyTravel" -> ["sky", "Travel"], "ABCStore" -> ["ABC", "Store"],
// "myAPIClient" -> ["my", "API", "Client"], "eShop" -> ["e", "Shop"]
func SplitCamelCase(s string) []string {
	if len(s) == 0 {
		return nil
	}
	var words []string
	start := 0
	for i := 1; i < len(s); i++ {
		if isUpper(s[i]) {
			// Split before s[i] when either:
			//   - previous char was lowercase (lowercase -> uppercase boundary), or
			//   - next char is lowercase (end of an acronym run).
			if !isUpper(s[i-1]) || (i+1 < len(s) && !isUpper(s[i+1])) {
				words = append(words, s[start:i])
				start = i
			}
		}
	}
	words = append(words, s[start:])
	return words
}

func isUpper(b byte) bool {
	return b >= 'A' && b <= 'Z'
}

// CamelCaseToPascal converts camelCase to PascalCase: "skyTravel" -> "SkyTravel"
func CamelCaseToPascal(s string) string {
	if len(s) == 0 {
		return s
	}
	words := SplitCamelCase(s)
	var b strings.Builder
	for _, w := range words {
		b.WriteString(strings.ToUpper(w[:1]) + w[1:])
	}
	return b.String()
}

// CamelCaseToKebab converts camelCase to kebab-case: "skyTravel" -> "sky-travel"
func CamelCaseToKebab(s string) string {
	words := SplitCamelCase(s)
	lower := make([]string, len(words))
	for i, w := range words {
		lower[i] = strings.ToLower(w)
	}
	return strings.Join(lower, "-")
}

// CamelCaseToLower converts camelCase to lowercase: "skyTravel" -> "skytravel"
func CamelCaseToLower(s string) string {
	return strings.ToLower(s)
}

// SpacesToCamel converts space-separated words to camelCase: "Sky Travel" -> "skyTravel"
func SpacesToCamel(s string) string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(strings.ToLower(words[0]))
	for _, w := range words[1:] {
		if len(w) > 0 {
			b.WriteString(strings.ToUpper(w[:1]) + w[1:])
		}
	}
	return b.String()
}

// SpacesToPascal converts space-separated words to PascalCase: "Sky Travel" -> "SkyTravel"
func SpacesToPascal(s string) string {
	words := strings.Fields(s)
	var b strings.Builder
	for _, w := range words {
		if len(w) > 0 {
			b.WriteString(strings.ToUpper(w[:1]) + w[1:])
		}
	}
	return b.String()
}

// SpacesToKebab converts space-separated words to kebab-case: "Sky Travel" -> "sky-travel"
func SpacesToKebab(s string) string {
	words := strings.Fields(s)
	lower := make([]string, len(words))
	for i, w := range words {
		lower[i] = strings.ToLower(w)
	}
	return strings.Join(lower, "-")
}

// SpacesToLower converts space-separated words to lowercase: "Sky Travel" -> "skytravel"
func SpacesToLower(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, " ", ""))
}

// ValidateOwnerFormat checks the owner against GitHub's username/org naming rules.
// Returns an error message or empty string if valid.
//
// GitHub rules: 1–39 chars; alphanumeric or single hyphens; cannot begin or end
// with a hyphen; cannot contain consecutive hyphens.
func ValidateOwnerFormat(owner string) string {
	if len(owner) == 0 {
		return "owner cannot be empty"
	}
	if len(owner) > 39 {
		return "owner exceeds 39 character limit"
	}
	if strings.HasPrefix(owner, "-") || strings.HasSuffix(owner, "-") {
		return "owner cannot start or end with a hyphen"
	}
	if strings.Contains(owner, "--") {
		return "owner cannot contain consecutive hyphens"
	}
	for _, c := range owner {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
			return fmt.Sprintf("owner contains invalid character %q — only alphanumeric and hyphens allowed", c)
		}
	}
	return ""
}

// ValidateRepoFormat checks the repo name against GitHub's repository naming rules.
// Returns an error message or empty string if valid.
//
// GitHub rules: 1–100 chars; alphanumeric, hyphen, underscore, or period;
// cannot start with hyphen or period; cannot be "." or "..".
func ValidateRepoFormat(repo string) string {
	if len(repo) == 0 {
		return "repo cannot be empty"
	}
	if len(repo) > 100 {
		return "repo exceeds 100 character limit"
	}
	if repo == "." || repo == ".." {
		return fmt.Sprintf("repo cannot be %q", repo)
	}
	if strings.HasPrefix(repo, ".") || strings.HasPrefix(repo, "-") {
		return "repo cannot start with '.' or '-'"
	}
	for _, c := range repo {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return fmt.Sprintf("repo contains invalid character %q — only alphanumeric, hyphen, underscore, period allowed", c)
		}
	}
	return ""
}

// ValidateSystemName checks the system name against all naming constraints.
// Returns an error message or empty string if valid.
//
// Thin shim over projectconfig.ValidateSystemName — the canonical rules
// live with the YAML schema so `gh-optivem.yaml` round-trip validation
// and `--system-name` flag validation share one source of truth.
func ValidateSystemName(name string) string {
	return projectconfig.ValidateSystemName(name)
}

// ValidateRepoStrategy checks --repo-strategy / interactive repo-strategy input.
// Returns an error message or empty string if valid.
func ValidateRepoStrategy(rs string) string {
	if rs != "monorepo" && rs != "multirepo" {
		return "must be 'monorepo' or 'multirepo'"
	}
	return ""
}

// ValidateBranchingStrategy checks --branching-strategy / the interactive
// branching-strategy input. Returns an error message, or "" when valid.
func ValidateBranchingStrategy(bs string) string {
	if slices.Contains(pluginsettings.BranchingStrategies, bs) {
		return ""
	}
	return fmt.Sprintf("must be one of %s, got: %q", strings.Join(pluginsettings.BranchingStrategies, ", "), bs)
}

// ValidateComponentLang checks a kind: component config's language: any
// language gh-optivem has a toolchain check for (IsValidLang). A component
// lives in its own repo, not in the template, so template.yaml does not
// restrict it. Returns an error message or empty string if valid.
func ValidateComponentLang(lang string) string {
	if !IsValidLang(lang) {
		return "must be " + oneOf(ToolchainLangs())
	}
	return ""
}

// ValidateProjectURLFormat checks --project-url / interactive project-url
// input: the repository URL https://github.com/<owner>/<repo> whose issues
// are tracked. A legacy Projects v2 URL
// (https://github.com/{orgs,users}/<owner>/projects/<n>) is rejected: the
// tracker never reads the project. Only new input is checked here, so an
// existing config with such a URL still loads (doctor warns about it).
// Empty is valid: init then tracks the scaffolded repository itself.
func ValidateProjectURLFormat(url string) string {
	if url == "" {
		return ""
	}
	if !strings.HasPrefix(url, "https://github.com/") {
		return "must be a https://github.com/... URL (e.g. https://github.com/acme/shop)"
	}
	if legacyProjectURLRe.MatchString(url) {
		return "is a legacy Projects v2 URL, which the tracker ignores: use the repository URL https://github.com/<owner>/<repo>"
	}
	if repoURLRe.MatchString(url) {
		return ""
	}
	return "must be the repository URL https://github.com/<owner>/<repo>"
}

// defaultProjectURL returns url, or the repository URL
// https://github.com/<owner>/<repo> when url is empty (and both parts are
// known).
func defaultProjectURL(url, owner, repo string) string {
	if url != "" || owner == "" || repo == "" {
		return url
	}
	return "https://github.com/" + owner + "/" + repo
}

// IsRepoURL reports whether url is a repository URL
// https://github.com/<owner>/<repo> (optionally .git or a trailing slash):
// the tracker URL form config validation and doctor both accept.
func IsRepoURL(url string) bool { return repoURLRe.MatchString(url) }

// IsLegacyProjectURL reports whether url is a legacy Projects v2 URL
// https://github.com/{orgs,users}/<owner>/projects/<n>, which the tracker
// ignores: new input rejects it, doctor warns about it in an existing config.
func IsLegacyProjectURL(url string) bool { return legacyProjectURLRe.MatchString(url) }

var (
	legacyProjectURLRe = regexp.MustCompile(`^https://github\.com/(orgs|users)/[A-Za-z0-9][A-Za-z0-9-]*/projects/\d+/?$`)
	repoURLRe          = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`)
)

// RawFlags holds the unparsed CLI flag values for `init`. Flags bind directly
// to these fields on the Cobra command via BindInitFlags; ParseAndValidate then
// consumes the populated struct after Cobra has parsed the command line.
type RawFlags struct {
	Owner           string
	SystemName      string
	Repo            string
	Arch            string
	RepoStrategy    string
	Lang            string
	TestLang        string
	BackendLang     string
	FrontendLang    string
	License         string
	CopyrightHolder string
	VerifyLevel     string
	WorkDir         string
	TemplateRef     string
	GhOptivemRef    string
	LogFile         string
	ProjectURL      string
	// BranchingStrategy is written to .claude/optivem.json, not gh-optivem.yaml.
	// Empty means not chosen: the interactive setup then asks, init defaults it.
	BranchingStrategy string
	SystemPath        string
	SystemTestPath    string
	BackendPath       string
	FrontendPath      string

	// BackendServices carries the microservices backend-services: map from
	// the loaded gh-optivem.yaml. Not bound to any CLI flag (no --backend-*
	// flag family for it, D7) — populated only by FillRawFlagsFromYAML and
	// threaded into Config.BackendServices by ParseAndValidate.
	BackendServices []BackendService

	// FrontendRepoSlug is the microservices frontend's owner/name repo slug,
	// read verbatim from the loaded YAML (the single frontend, D5). Carried so
	// BuildOptivemYAML can re-emit it without re-deriving — multi-repo
	// microservices has no flag-derived frontend repo. Empty for
	// monolith/multitier (which derive their slugs from the workspace repo).
	FrontendRepoSlug string

	KeepLocal     bool
	IncludeLegacy bool
	NoLegacy      bool // deprecated no-op
	NoLocalTests  bool
	NoLocalSonar  bool
	NoAtdd        bool
	BugReport     bool
	Verbose       bool
	Quiet         bool
	JSON          bool
	AssumeYes     bool
	Overwrite     bool
	DryRun        bool
}

// bindYAMLAffectingFlags binds the subset of init flags that influence the
// generated gh-optivem.yaml. Shared between BindInitFlags and BindConfigInitFlags
// so adding a new YAML-affecting flag (e.g. another scope axis) flows to both
// the `init` and `config init` surfaces in lockstep.
//
// Project-stable scalars (--system-name, --license) live here too:
// the YAML now carries the templating inputs `init` needs to scaffold, not
// just the scope axes the ATDD runtime reads. See the corresponding
// system_name / license YAML fields on projectconfig.Config.
func bindYAMLAffectingFlags(fs *pflag.FlagSet, f *RawFlags) {
	fs.StringVar(&f.Owner, "owner", "", "GitHub username or org (required)")
	fs.StringVar(&f.Repo, "repo", "", "Repository name, e.g. page-turner (required, or pass positionally)")
	fs.StringVar(&f.SystemName, "system-name", "", `System name, e.g. "Page Turner" (required)`)
	fs.StringVar(&f.Arch, "arch", "", "Architecture: one the template's template.yaml lists, e.g. monolith (required)")
	fs.StringVar(&f.RepoStrategy, "repo-strategy", "", "Repo strategy: monorepo or multirepo (required)")
	fs.StringVar(&f.Lang, "monolith-lang", "", "System language: one template.yaml lists for the architecture (monolith)")
	fs.StringVar(&f.TestLang, "test-lang", "", "System-test language: one template.yaml lists under test-languages (required; independent of --monolith-lang / --backend-lang)")
	fs.StringVar(&f.BackendLang, "backend-lang", "", "Backend language: one template.yaml lists for the architecture (multitier)")
	fs.StringVar(&f.FrontendLang, "frontend-lang", "", "Frontend language: the language of a frontend template.yaml lists, e.g. typescript for react (multitier)")
	fs.StringVar(&f.License, "license", "mit", "License: "+projectconfig.LicenseKeyList())
	fs.StringVar(&f.CopyrightHolder, "copyright-holder", "", "Copyright holder named in the LICENSE notice (optional; defaults to --owner)")
	fs.StringVar(&f.ProjectURL, "project-url", "", "Repository URL whose issues are tracked, baked into gh-optivem.yaml as project.url (optional — defaults to the scaffolded repository; e.g. https://github.com/<owner>/<repo>)")
	fs.StringVar(&f.BranchingStrategy, "branching-strategy", "", "How the team works: "+strings.Join(pluginsettings.BranchingStrategies, ", ")+". Written to .claude/optivem.json as branchingStrategy; a value already there is kept (init default: "+pluginsettings.TrunkBased+")")
	// Tier paths default to the flat scaffold layout — the same layout
	// `gh optivem init` itself produces. Pass these flags only to point
	// the YAML at a non-flat existing repo.
	fs.StringVar(&f.SystemPath, "system-path", "", "Repo-relative path to system code (monolith only; default: "+DefaultSystemPath+")")
	fs.StringVar(&f.SystemTestPath, "system-test-path", "", "Repo-relative path to system tests (default: "+DefaultSystemTestPath+")")
	fs.StringVar(&f.BackendPath, "backend-path", "", "Repo-relative path to backend code (multitier only; default: "+DefaultBackendPath+")")
	fs.StringVar(&f.FrontendPath, "frontend-path", "", "Repo-relative path to frontend code (multitier only; default: "+DefaultFrontendPath+")")
}

// BindInitFlags binds every `gh optivem init` CLI flag to the corresponding
// field on f. Cobra parses on Execute(); ParseAndValidate then validates the
// populated struct.
//
// Two flag groups land here:
//   - YAML-affecting flags (--owner, --repo, --system-name, --arch,
//     --repo-strategy, --monolith-lang / --backend-lang / --frontend-lang,
//     --test-lang, --project-url, --license, tier-path overrides)
//     bound via bindYAMLAffectingFlags — same set lives on `config init`.
//   - Per-invocation flags (--keep-local, --verify-level, --no-*, --workdir,
//     --template-ref, logging flags, --yes) bound directly below.
//
// The YAML-affecting flags live on `init` so non-interactive callers (CI,
// `go test` smoke matrix) can scaffold in one command without a pre-existing
// gh-optivem.yaml. When passed, runInit writes them to the YAML before
// loading; when absent, runInit prompts on a TTY or returns
// MissingFileError non-TTY.
func BindInitFlags(cmd *cobra.Command, f *RawFlags) {
	bindYAMLAffectingFlags(cmd.Flags(), f)
	fs := cmd.Flags()
	fs.BoolVar(&f.KeepLocal, "keep-local", false, "Keep the local scaffolded clone dir instead of deleting it on success")
	fs.StringVar(&f.VerifyLevel, "verify-level", "release", "Verification level: none, local, commit, acceptance, qa, release. qa and release verify the QA/production stages only when the repo has the GCP variables from setup-gcp.sh; otherwise they stop after the Docker acceptance gates")
	fs.BoolVar(&f.IncludeLegacy, "include-legacy", false, "Include the legacy suites in runs (local tests, acceptance stage) and in the scaffolded output (gh-optivem.legacy.yaml, legacy tests, acceptance-stage-docker-compose-legacy workflow + badge). Off by default: a new project gets the end architecture only")
	fs.BoolVar(&f.NoLegacy, "no-legacy", false, "Deprecated no-op: legacy is off by default; use --include-legacy to keep it")
	fs.BoolVar(&f.NoLocalTests, "no-local-tests", false, "Skip the 'Verify local testing' step (runner package over system-test/)")
	fs.BoolVar(&f.NoLocalSonar, "no-local-sonar", false, "Skip the 'Verify local SonarCloud scan' step (per-component `gh optivem sonar` analysis against the SonarCloud project)")
	fs.BoolVar(&f.NoAtdd, "no-atdd", false, "No-op, retained for backward compatibility: ATDD assets ship embedded in the binary and are never installed per-repo")
	fs.Bool("no-project", false, "No-op, retained for backward compatibility: init no longer creates a GitHub Project board (issue statuses are native to the repository)")
	fs.BoolVar(&f.BugReport, "report-bug", false, "On failure, auto-create a GitHub issue in optivem/gh-optivem with scaffold config. Off by default — file one yourself if the failure is worth reporting.")
	fs.StringVar(&f.WorkDir, "workdir", "", "Working directory for cloning (default: temp dir)")
	fs.StringVar(&f.TemplateRef, "template-ref", "", "Pin optivem/greeter (the template init copies) to this ref (tag, SHA, or branch — e.g. meta-v1.2.3, main, a1b2c3d). Overrides build-time pin. Default: latest meta-v* release.")
	fs.StringVar(&f.GhOptivemRef, "gh-optivem-ref", "", "Pin the scaffolded workflows' install-gh-optivem steps to this gh-optivem ref (built from source) instead of the latest release. For gh-optivem's own acceptance tests.")
	_ = fs.MarkHidden("gh-optivem-ref")
	fs.BoolVarP(&f.Verbose, "verbose", "v", false, "Enable debug output (retry/wait chatter, diagnostics)")
	fs.BoolVarP(&f.Quiet, "quiet", "q", false, "Suppress info-level output (warnings and errors still shown)")
	fs.BoolVar(&f.JSON, "json", false, "Print the final summary as one JSON object on stdout (keys: system, repository, actions, backend_repo, frontend_repo, system_repo, errors, duration_seconds, pipeline_bug_workflows; if init stops before the summary, one object {error: ...} instead); the banner, step output and success message go to stderr")
	fs.StringVar(&f.LogFile, "log-file", "", "Override path for the plain-text log mirror (default: $TEMP/gh-optivem-<timestamp>.log; always written so failures can be attached to bug reports)")
	fs.BoolVarP(&f.AssumeYes, "yes", "y", false, "Skip interactive confirmations (--report-bug confirmation, project-board status-ensure on supplied --project-url, and the --overwrite preview prompt). Does not imply --overwrite and still prints the preview. Expected pattern for CI/unattended runs.")
	fs.BoolVar(&f.Overwrite, "overwrite", false, "Opt in to scaffolding into repositories that already exist on GitHub: existing repos are reused (not recreated), new files are added, and files that clash with the scaffold are replaced. Without this flag, init fails if any target repository already exists.")
	fs.BoolVar(&f.DryRun, "dry-run", false, "With --overwrite: build and print the preview of what would change in the existing repositories (files and remote resources), then exit 0 before anything is written to GitHub or SonarCloud. Requires every target repository to already exist. Use --verbose to include full per-file diffs.")
}

// BindConfigInitFlags binds the YAML-affecting flag subset for `gh optivem
// config init`. The --force / --dir flags are command-local and bound by the
// caller (newConfigInitCmd); they don't belong on RawFlags because they have
// no analog on `init`.
func BindConfigInitFlags(cmd *cobra.Command, f *RawFlags) {
	bindYAMLAffectingFlags(cmd.Flags(), f)
}

func resolveVerifyLevel(level string) string {
	validLevels := map[string]bool{"none": true, "local": true, "commit": true, "acceptance": true, "qa": true, "release": true}
	if !validLevels[level] {
		log.FatalExit("--verify-level must be none, local, commit, acceptance, qa, or release")
	}
	return level
}

func validateCommonFlags(m *TemplateManifest, arch, repoStrategy string) {
	// ParseAndValidate is the scaffold path — its arch may have arrived from a
	// loaded gh-optivem.yaml (FillRawFlagsFromYAML), so microservices is a
	// legitimate value here even though the --arch FLAG path
	// (TemplateManifest.ValidateArch, used by `config init` / the interactive
	// prompt) rejects it (D7). Microservices is built from the multitier
	// template's backend and frontend, so it is valid when the template ships
	// multitier.
	if msg := validateScaffoldArch(m, arch); msg != "" {
		log.FatalExit("--arch " + msg)
	}
	if msg := ValidateRepoStrategy(repoStrategy); msg != "" {
		log.FatalExit("--repo-strategy " + msg)
	}
}

// validateScaffoldArch accepts every architecture template.yaml lists, plus
// microservices when it lists multitier (whose parts microservices reuses).
func validateScaffoldArch(m *TemplateManifest, arch string) string {
	allowed := m.Archs()
	if _, ok := m.Architectures[ArchMultitier]; ok {
		allowed = append(allowed, ArchMicroservices)
	}
	return m.checkIn(arch, allowed)
}

type langChoice struct {
	lang, backendLang, frontendLang, testLang string
	// serviceLangs holds the per-service backend languages for the
	// microservices architecture (one entry per backend-services: service,
	// D2 heterogeneous stacks). Empty for monolith/multitier.
	serviceLangs []string
}

// IsValidLang reports whether s is a language gh-optivem has a toolchain
// check for (toolchainsFor): the set `environment verify --lang` and
// LangsFromConfigs accept. Which languages init can scaffold is not this set:
// it comes from the template's template.yaml (TemplateManifest).
func IsValidLang(s string) bool {
	return len(toolchainsFor([]string{s})) == 1
}

// ToolchainLangs returns the languages IsValidLang accepts, sorted.
func ToolchainLangs() []string {
	return []string{projectconfig.LangDotnet, projectconfig.LangJava, projectconfig.LangTypescript}
}

// collectLangs flattens a langChoice into the unique non-empty languages the
// scaffold will compile. The slice is the input to compilerChecksFor —
// order doesn't matter (the dispatcher dedupes internally). resolveLangs
// runs upstream of every caller, so each non-empty entry is already one of
// the IsValidLang set.
func collectLangs(lc langChoice) []string {
	var out []string
	for _, l := range []string{lc.lang, lc.backendLang, lc.frontendLang, lc.testLang} {
		if l != "" {
			out = append(out, l)
		}
	}
	// Microservices carries no single backend lang on the langChoice — each
	// service brings its own (heterogeneous stacks, D2). Fold in every
	// service lang so the environment verify step checks each compiler.
	out = append(out, lc.serviceLangs...)
	return out
}

// resolveLangs validates the tier languages of f against the template
// manifest and fatals on the first problem. It is the init-time wrapper of
// resolveLangsErr.
func resolveLangs(m *TemplateManifest, f *RawFlags) langChoice {
	c, err := resolveLangsErr(m, f)
	if err != nil {
		log.FatalExit(err.Error())
	}
	return c
}

// resolveLangsErr validates the tier languages of f against template.yaml:
// the system language against the arch's languages:/backend:, the frontend
// against its frontend frameworks, the system-test language against
// test-languages:. One body for the init path (resolveLangs) and the
// `config init` path (ValidateAndDeriveForYAML).
func resolveLangsErr(m *TemplateManifest, f *RawFlags) (langChoice, error) {
	var c langChoice
	if f.Arch == ArchMicroservices {
		if len(f.BackendServices) == 0 {
			return c, fmt.Errorf("microservices architecture requires at least one backend service in gh-optivem.yaml's backend-services:")
		}
		for _, svc := range f.BackendServices {
			if msg := m.ValidateSystemLang(ArchMultitier, svc.Lang); msg != "" {
				return c, fmt.Errorf("backend-services.%s.lang %s", svc.Name, msg)
			}
			c.serviceLangs = append(c.serviceLangs, svc.Lang)
		}
		if msg := m.ValidateFrontendLang(ArchMultitier, f.FrontendLang); msg != "" {
			return c, fmt.Errorf("microservices frontend lang %s", msg)
		}
		c.frontendLang = f.FrontendLang
		return c, resolveTestLang(m, f, &c, "the backend services")
	}
	if m.IsSingleTier(f.Arch) {
		if f.Lang == "" {
			return c, fmt.Errorf("--monolith-lang is required for %s architecture", f.Arch)
		}
		if msg := m.ValidateSystemLang(f.Arch, f.Lang); msg != "" {
			return c, fmt.Errorf("--monolith-lang %s", msg)
		}
		c.lang = f.Lang
		return c, resolveTestLang(m, f, &c, "--monolith-lang")
	}
	if f.BackendLang == "" {
		return c, fmt.Errorf("--backend-lang is required for %s architecture", f.Arch)
	}
	if f.FrontendLang == "" {
		return c, fmt.Errorf("--frontend-lang is required for %s architecture", f.Arch)
	}
	if msg := m.ValidateSystemLang(f.Arch, f.BackendLang); msg != "" {
		return c, fmt.Errorf("--backend-lang %s", msg)
	}
	if msg := m.ValidateFrontendLang(f.Arch, f.FrontendLang); msg != "" {
		return c, fmt.Errorf("--frontend-lang %s", msg)
	}
	c.backendLang = f.BackendLang
	c.frontendLang = f.FrontendLang
	return c, resolveTestLang(m, f, &c, "--backend-lang")
}

// resolveTestLang checks --test-lang is set (it is not derived from the
// system language named by from) and listed in test-languages:.
func resolveTestLang(m *TemplateManifest, f *RawFlags, c *langChoice, from string) error {
	if f.TestLang == "" {
		return fmt.Errorf("--test-lang is required (the system-test tier's language is not derived from %s)", from)
	}
	if msg := m.ValidateTestLang(f.TestLang); msg != "" {
		return fmt.Errorf("--test-lang %s", msg)
	}
	c.testLang = f.TestLang
	return nil
}

// Default tier paths — the flat layout `gh optivem init` itself produces.
// resolvePathFlagsForYAML fills empties with these so `gh optivem config
// init` defaults to the same layout without the operator having to type
// six flags whose values are already the obvious ones.
const (
	DefaultSystemPath     = "system"
	DefaultSystemTestPath = "system-test"
	DefaultBackendPath    = "backend"
	DefaultFrontendPath   = "frontend"
)

type envTokens struct {
	dockerHubUsername, dockerHubToken, sonarToken, ghcrToken, workflowToken, repoToken string
}

func readEnvTokens() envTokens {
	return envTokens{
		dockerHubUsername: os.Getenv("DOCKERHUB_USERNAME"),
		dockerHubToken:    os.Getenv("DOCKERHUB_TOKEN"),
		sonarToken:        os.Getenv("SONAR_TOKEN"),
		ghcrToken:         os.Getenv("GHCR_TOKEN"),
		workflowToken:     os.Getenv("WORKFLOW_TOKEN"),
		repoToken:         os.Getenv("REPO_TOKEN"),
	}
}

// readInitTokens returns the credentials init uses: the GitHub tokens are the
// ones `environment verify` checks (useSavedTokens), not a terminal's older
// copy, and they replace it in this run's environment.
func readInitTokens(s tokenStore, setenv func(name, value string) error, warn func(string)) (envTokens, error) {
	if err := useSavedTokens(s, setenv, warn); err != nil {
		return envTokens{}, err
	}
	return readEnvTokens(), nil
}

// requiredEnvVar pairs a credential env-var name with its current value,
// so presence checks and live-auth checks iterate the same source.
type requiredEnvVar struct{ name, val string }

// requiredEnvVars returns the canonical (name, current-value) list of the
// environment variables every gh-optivem pipeline run needs. It is the
// single source of truth shared by the live-auth pass (VerifyEnvironment)
// and the presence-only preflight check (MissingRequiredEnvVars) so the two
// can never drift on which vars count as required.
func requiredEnvVars() []requiredEnvVar {
	e := readEnvTokens()
	return []requiredEnvVar{
		{"DOCKERHUB_USERNAME", e.dockerHubUsername},
		{"DOCKERHUB_TOKEN", e.dockerHubToken},
		{"SONAR_TOKEN", e.sonarToken},
		{"GHCR_TOKEN", e.ghcrToken},
		{"WORKFLOW_TOKEN", e.workflowToken},
		{"REPO_TOKEN", e.repoToken},
	}
}

// MissingRequiredEnvVars returns the names of every required credential env
// var that is currently unset, in canonical order. Presence-only: it does
// not hit the network. Preflight wires this into preflight.Run so a missing
// var folds into the one aggregated failure block alongside repo/tier/suite
// failures — the operator sees every gap in one pass and fixes them with a
// single shell restart instead of fix-one-restart-discover-next.
//
// The GitHub tokens are the ones `environment verify` checks (useSavedToken),
// not a terminal's older copy, and they replace it in this run's environment.
// The error names each one whose saved value could not be read, with the
// reason; such a token is not listed as missing.
func MissingRequiredEnvVars() ([]string, error) {
	return missingRequiredEnvVars(newTokenStore(), os.Setenv, log.Warn)
}

func missingRequiredEnvVars(s tokenStore, setenv func(name, value string) error, warn func(string)) ([]string, error) {
	var errs []error
	var unknown []string
	for _, spec := range githubTokenSpecs {
		if err := useSavedToken(s, spec.name, setenv, warn); err != nil {
			errs = append(errs, err)
			unknown = append(unknown, spec.name)
		}
	}
	missing := slices.DeleteFunc(missingRequiredEnvNames(), func(name string) bool { return slices.Contains(unknown, name) })
	return missing, errors.Join(errs...)
}

// resolveTemplateRefErr resolves --template-ref: the flag, else the baked-in pin,
// else the latest meta-v* release of the template repo.
func resolveTemplateRefErr(templateRef string) (string, error) {
	ref := templateRef
	if ref == "" {
		ref = version.TemplateRef
	}
	if ref == "" {
		latest, err := latestMetaRelease()
		if err != nil {
			return "", err
		}
		ref = latest
		// Surfaced in the banner's Derived block; log at debug for --verbose traces.
		log.Debugf("Resolved empty template-ref to latest meta-v* release: %s", ref)
	}
	return ref, nil
}

type multirepoNames struct {
	frontendRepo, backendRepo, frontendFullRepo, backendFullRepo string
	systemRepo, systemFullRepo                                   string
}

func deriveMultirepoNames(strategy, arch, owner, repoName string) multirepoNames {
	var m multirepoNames
	if strategy != "multirepo" {
		return m
	}
	if arch == "multitier" {
		m.frontendRepo = repoName + "-frontend"
		m.backendRepo = repoName + "-backend"
		m.frontendFullRepo = owner + "/" + m.frontendRepo
		m.backendFullRepo = owner + "/" + m.backendRepo
	} else {
		m.systemRepo = repoName + "-system"
		m.systemFullRepo = owner + "/" + m.systemRepo
	}
	return m
}

func resolveWorkDir(wd string) string {
	if wd != "" {
		return wd
	}
	dir, err := os.MkdirTemp("", "scaffold-")
	if err != nil {
		log.FatalExit("Cannot create temp directory: " + err.Error())
	}
	return dir
}

// cloneDirs holds the absolute local paths where the template and every
// scaffolded repo will be cloned. Pre-computed up-front (before Phase 1) so the
// startup banner can display them deterministically. Fields not applicable to
// the current arch+strategy combination are left empty.
type cloneDirs struct {
	Template string
	Repo     string
	Frontend string
	Backend  string
	System   string
}

func resolveCloneDirs(workDir, strategy, arch string) cloneDirs {
	d := cloneDirs{
		Template: filepath.Join(workDir, "template"),
		Repo:     filepath.Join(workDir, "repo"),
	}
	if strategy == "multirepo" {
		if arch == "multitier" {
			d.Frontend = filepath.Join(workDir, "repo-frontend")
			d.Backend = filepath.Join(workDir, "repo-backend")
		} else {
			d.System = filepath.Join(workDir, "repo-system")
		}
	}
	return d
}

func computeOwnerPascal(owner string) string {
	p := ToPascalCase(owner)
	if !strings.Contains(owner, "-") {
		return strings.ToUpper(owner[:1]) + owner[1:]
	}
	return p
}

// ghAPISilent is the flag used with `gh api` to suppress the response body on
// success. 4xx/5xx still produce non-zero exit codes, which is what we key on.
const ghAPISilent = "--silent"

// CheckOwnerExistsFn is the network-validation
// seam shared by ValidateAndDeriveForYAML (flag-driven `gh optivem config
// init` + `gh optivem init`) and configinit.Prompt (interactive recovery
// + interactive `config init`). Tests override these to keep the unit
// surface offline; production wires both to the real `gh` subshell
// probes.
//
// Exported (vs. the unexported steps/project.go test seams) because
// configinit is a sibling package — see interactive-validation-parity
// feedback: prompts and flags must call the same validators.
var (
	CheckOwnerExistsFn = realCheckOwnerExists
)

// CheckOwnerExists verifies the owner resolves as a GitHub user or
// organization. Returns nil on success, an error describing the miss
// otherwise. Empty owner returns nil (callers run format validation
// first; empty is a different failure mode).
func CheckOwnerExists(owner string) error {
	if owner == "" {
		return nil
	}
	return CheckOwnerExistsFn(owner)
}

// realCheckOwnerExists is the production CheckOwnerExistsFn. Hits
// `gh api users/<owner>` first (the more common case), falls back to
// `gh api orgs/<owner>` on 404.
//
// Only an HTTP 404 from *both* probes is a definitive "no such owner".
// Anything else — gh not on PATH, an unauthenticated or expired token
// (401/403), a GitHub 5xx, a proxy/DNS failure — means we could not tell,
// and reporting it as "no GitHub user or organization named X" sends the
// operator hunting for a typo in a name that exists. Those cases fail hard
// with gh's own stderr and the likely fix instead. Stderr is captured
// rather than discarded so it can be surfaced; the first probe's 404 is
// still swallowed on the fallback path.
func realCheckOwnerExists(owner string) error {
	userStderr, userErr := runGhOwnerProbe("users/" + owner)
	if userErr == nil {
		return nil
	}
	if !isGhNotFound(userStderr) {
		return ghOwnerProbeUndecided(owner, "users/"+owner, userStderr, userErr)
	}
	orgStderr, orgErr := runGhOwnerProbe("orgs/" + owner)
	if orgErr == nil {
		return nil
	}
	if !isGhNotFound(orgStderr) {
		return ghOwnerProbeUndecided(owner, "orgs/"+owner, orgStderr, orgErr)
	}
	return fmt.Errorf("no GitHub user or organization named %q", owner)
}

// runGhOwnerProbe runs `gh api <path> --silent` and returns the captured
// stderr alongside the run error. A nil error means the endpoint answered 200.
func runGhOwnerProbe(path string) (string, error) {
	var stderr strings.Builder
	cmd := exec.Command("gh", "api", path, ghAPISilent)
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.String(), err
}

// isGhNotFound reports whether gh's stderr is a plain 404 — the only answer
// that lets us conclude the owner does not exist. gh writes
// `gh: Not Found (HTTP 404)` for a missing user/org.
func isGhNotFound(stderr string) bool {
	return strings.Contains(stderr, "(HTTP 404)")
}

// ghOwnerProbeUndecided builds the fail-hard error for a probe that neither
// confirmed nor denied the owner. Names the command, echoes gh's stderr, and
// points at the check that resolves the overwhelmingly common cause (a gh CLI
// that is not authenticated, or a GH_TOKEN/GITHUB_TOKEN that is set but stale
// — an env token silently overrides `gh auth login`).
func ghOwnerProbeUndecided(owner, path, stderr string, runErr error) error {
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = runErr.Error()
	}
	return fmt.Errorf("could not verify whether %q exists on GitHub — `gh api %s` failed:\n    %s\n    "+
		"This is not a \"no such owner\" answer; %q may well exist.\n    "+
		"Check: gh auth status   (and unset a stale GH_TOKEN / GITHUB_TOKEN — an env token overrides `gh auth login`)",
		owner, path, detail, owner)
}

// confirmReposExist probes every repo in fullRepos ("<owner>/<name>") and
// returns the subset that already exist on GitHub.
//
// Without overwrite, any pre-existing repo fails the run immediately
// (FatalExit), naming the repo(s) and pointing at --overwrite -- a repo name
// typo must not silently scaffold into someone else's repository, so adoption
// is always an explicit opt-in. With overwrite, the pre-existing set is
// returned so callers can skip creating those repos (CreateRepos) and relax
// the clean-tree rule for them (finalize).
//
// Batched (vs one check per repo) so multirepo runs report every pre-existing
// repo in one message instead of failing on the first and leaving the rest
// undiagnosed.
func confirmReposExist(fullRepos []string, overwrite bool) []string {
	existing := reposThatExist(fullRepos)
	if len(existing) == 0 || overwrite {
		return existing
	}

	if len(existing) == 1 {
		log.FatalExit(fmt.Sprintf("Repository %s already exists on GitHub -- re-run with --overwrite to scaffold into it", existing[0]))
	}
	log.Errorf("The following repositories already exist on GitHub:")
	for _, r := range existing {
		log.Errorf("  - %s", r)
	}
	log.FatalExit("re-run with --overwrite to scaffold into the existing repositories")
	return existing
}

// requireAllReposExistForDryRun fails the run when --dry-run cannot honour its
// no-write promise: it needs --overwrite, and every target repository must
// already exist, because creating a missing repository is itself a remote
// write that happens before the preview can be shown.
func requireAllReposExistForDryRun(fullRepos []string, overwrite bool, existing map[string]bool) {
	if !overwrite {
		log.FatalExit("--dry-run previews changes to existing repositories and requires --overwrite")
	}
	for _, r := range fullRepos {
		if r != "" && !existing[r] {
			log.FatalExit(fmt.Sprintf("--dry-run requires every target repository to already exist, but %s does not: creating it would be a remote write. Create it first or drop --dry-run", r))
		}
	}
}

// reposThatExist probes every repo in fullRepos ("<owner>/<name>") via
// `gh api repos/<fullRepo>` and returns the subset that already exist on
// GitHub. Prints a "Repo: <owner/name> — available"/"already exists" row as
// each is probed — same visible-progress convention as the Owner/Project
// checks above. Split out from confirmReposExist so the probing logic is
// testable without triggering confirmReposExist's FatalExit.
func reposThatExist(fullRepos []string) []string {
	var existing []string
	for _, fullRepo := range fullRepos {
		if fullRepo == "" {
			continue
		}
		cmd := exec.Command("gh", "api", "repos/"+fullRepo, ghAPISilent)
		cmd.Stderr = nil // 404 is the expected case — suppress the noise
		if err := cmd.Run(); err == nil {
			existing = append(existing, fullRepo)
			log.Errorf("  Repo: %s — already exists", fullRepo)
			continue
		}
		// On error, repo doesn't exist (or API is unreachable). Report it as
		// available — if it's really unreachable, later steps will fail with
		// a clearer error.
		log.Successf("  Repo: %s — available", fullRepo)
	}
	return existing
}

// resolveLogFilePath returns the log-file destination for this run. Always
// writes a log to a predictable temp path when --log-file isn't given, so the
// on-failure bug-report prompt can always offer to attach a log tail without
// requiring upfront opt-in via --report-bug.
func resolveLogFilePath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return filepath.Join(os.TempDir(),
		fmt.Sprintf("gh-optivem-%s.log", time.Now().UTC().Format("20060102-150405")))
}

// ParseAndValidate validates the populated RawFlags (Cobra parses on
// Execute()), runs the network/format validation phases, and returns the
// resolved Config. The cmd is used to detect which flags the user passed
// explicitly (via cmd.Flags().Visit) so the banner can tag defaults.
func ParseAndValidate(cmd *cobra.Command, f *RawFlags) *Config {
	userSet := make(map[string]bool)
	cmd.Flags().Visit(func(fl *pflag.Flag) { userSet[fl.Name] = true })
	resolved := cmdctx.Approval(cmd)

	if f.Owner == "" || f.SystemName == "" || f.Repo == "" || f.Arch == "" || f.RepoStrategy == "" {
		log.FatalExit("Required flags: --owner, --system-name, --repo, --arch, --repo-strategy")
	}

	if f.NoLegacy && f.IncludeLegacy {
		log.FatalExit("--no-legacy and --include-legacy are mutually exclusive")
	}
	if f.NoLegacy {
		fmt.Fprintln(os.Stderr, "--no-legacy is deprecated: legacy is now off by default; pass --include-legacy to keep it")
	}

	if f.Verbose && f.Quiet {
		log.FatalExit("--verbose and --quiet are mutually exclusive")
	}

	// === Phase 1: in-memory format validation (fast, no network) ===
	if err := ValidateOwnerFormat(f.Owner); err != "" {
		log.FatalExit("--owner: " + err)
	}
	if err := ValidateRepoFormat(f.Repo); err != "" {
		log.FatalExit("--repo: " + err)
	}
	if err := ValidateSystemName(f.SystemName); err != "" {
		log.FatalExit("--system-name: " + err)
	}

	resolvedLevel := resolveVerifyLevel(f.VerifyLevel)

	// Resolve the template ref and read its template.yaml (one API call):
	// the architectures and languages below are checked against it, never
	// against a list of our own (optivem/gh-optivem#427). The clone itself
	// happens in the Prepare step.
	template, resolvedTemplateRef, err := LoadTemplateManifest(f.TemplateRef)
	if err != nil {
		log.FatalExit(err.Error())
	}
	validateCommonFlags(template, f.Arch, f.RepoStrategy)
	lc := resolveLangs(template, f)

	repoName := f.Repo

	env, err := readInitTokens(newTokenStore(), os.Setenv, log.Warn)
	if err != nil {
		log.FatalExit(err.Error())
	}

	mr := deriveMultirepoNames(f.RepoStrategy, f.Arch, f.Owner, repoName)

	// === Phase 2: token presence + provider auth (fail fast before any mutation) ===
	// Same checks as `gh optivem environment verify`, except that a language
	// toolchain only has to be installed: init must also scaffold from a
	// template that names no toolchain versions. Aborts before we touch gh / GitHub /
	// SonarCloud for existence checks since this is the most common failure
	// mode.
	if err := VerifyInitEnvironment(collectLangs(lc), template); err != nil {
		log.FatalExit(err.Error())
	}

	// Each of these runs through the single-check runChecks (rather than a
	// bare if err := ...) so it prints a visible "Owner: <value> — exists"
	// row on success instead of running silently — same OK/FAIL-line
	// convention as VerifyEnvironment above, just one check per call so a
	// failing owner check still stops before the project check runs.
	log.Info("Checking GitHub prerequisites...")
	if failures := runChecks([]check{
		{"Owner", func() error { return CheckOwnerExists(f.Owner) }, f.Owner + " — exists"},
	}); len(failures) > 0 {
		log.FatalExit("--owner: " + failures[0].err.Error())
	}
	preExisting := confirmReposExist([]string{
		f.Owner + "/" + repoName,
		mr.backendFullRepo,
		mr.frontendFullRepo,
		mr.systemFullRepo,
	}, f.Overwrite)
	preExistingSet := make(map[string]bool, len(preExisting))
	for _, r := range preExisting {
		preExistingSet[r] = true
	}
	if f.DryRun {
		requireAllReposExistForDryRun([]string{
			f.Owner + "/" + repoName,
			mr.backendFullRepo,
			mr.frontendFullRepo,
			mr.systemFullRepo,
		}, f.Overwrite, preExistingSet)
	}

	ownerPascal := computeOwnerPascal(f.Owner)
	ownerLower := strings.ToLower(f.Owner)
	repoPascal := ToPascalCase(repoName)
	repoNoHyphens := ToJavaLower(repoName)
	wd := resolveWorkDir(f.WorkDir)
	clones := resolveCloneDirs(wd, f.RepoStrategy, f.Arch)

	logFilePath := resolveLogFilePath(f.LogFile)

	return &Config{
		Owner:        f.Owner,
		Repo:         repoName,
		FullRepo:     f.Owner + "/" + repoName,
		SystemName:   f.SystemName,
		Arch:         f.Arch,
		RepoStrategy: f.RepoStrategy,

		BranchingStrategy: f.BranchingStrategy,

		Raw: RawInputs{
			Repo:        f.Repo,
			TemplateRef: f.TemplateRef,
			TestLang:    f.TestLang,
			VerifyLevel: f.VerifyLevel,
			WorkDir:     f.WorkDir,
			KeepLocal:   f.KeepLocal,
		},
		UserSetFlags: userSet,

		Lang:         lc.lang,
		BackendLang:  lc.backendLang,
		FrontendLang: lc.frontendLang,
		TestLang:     lc.testLang,

		// Microservices backend (D7: YAML-authored). Empty for
		// monolith/multitier. FillRawFlagsFromYAML populated f.BackendServices
		// from the loaded backend-services: map; pass it through verbatim for
		// the scaffolder to iterate.
		BackendServices:  f.BackendServices,
		FrontendRepoSlug: f.FrontendRepoSlug,

		License:         f.License,
		CopyrightHolder: f.CopyrightHolder,
		ProjectURL:      defaultProjectURL(f.ProjectURL, f.Owner, f.Repo),
		SystemPath:      f.SystemPath,
		SystemTestPath:  f.SystemTestPath,
		BackendPath:     f.BackendPath,
		FrontendPath:    f.FrontendPath,
		VerifyLevel:     resolvedLevel,
		IncludeLegacy:   f.IncludeLegacy,
		NoLocalTests:    f.NoLocalTests,
		NoLocalSonar:    f.NoLocalSonar,
		NoAtdd:          f.NoAtdd,
		KeepLocal:       f.KeepLocal,
		BugReport:       f.BugReport,
		Verbose:         f.Verbose,
		Quiet:           f.Quiet,
		JSON:            f.JSON,
		LogFile:         logFilePath,
		AssumeYes:       f.AssumeYes,
		Overwrite:       f.Overwrite,
		DryRun:          f.DryRun,
		Approval:        resolved,
		WorkDir:         wd,
		// TemplatePath, RepoDir, and the multirepo-component dirs are pre-computed
		// from WorkDir so the startup banner can show them before Phase 1. The
		// Prepare and Apply Template phases clone into these paths directly.
		TemplatePath:    clones.Template,
		RepoDir:         clones.Repo,
		FrontendRepoDir: clones.Frontend,
		BackendRepoDir:  clones.Backend,
		SystemRepoDir:   clones.System,
		TemplateRef:     resolvedTemplateRef,
		GhOptivemRef:    f.GhOptivemRef,
		Template:        template,

		DockerHubUsername: env.dockerHubUsername,
		DockerHubToken:    env.dockerHubToken,
		SonarToken:        env.sonarToken,
		GHCRToken:         env.ghcrToken,
		WorkflowToken:     env.workflowToken,
		RepoToken:         env.repoToken,

		OwnerPascal:   ownerPascal,
		OwnerLower:    ownerLower,
		RepoPascal:    repoPascal,
		RepoNoHyphens: repoNoHyphens,

		OwnerCasings:   OwnerCasings(f.Owner),
		SysNameCasings: SystemCasings(f.SystemName),

		JavaNsOld:   "com.optivem.shop",
		JavaNsNew:   "com." + ownerLower + "." + repoNoHyphens,
		DotnetNsOld: "Optivem.Shop",
		DotnetNsNew: ownerPascal + "." + repoPascal,
		TsPkgOld:    "@optivem/shop-system-test",
		TsPkgNew:    "@" + ownerLower + "/" + repoName + "-system-test",

		SysNamePascalOld: "Shop",
		SysNamePascalNew: SpacesToPascal(f.SystemName),
		SysNameCamelOld:  "shop",
		SysNameCamelNew:  SpacesToCamel(f.SystemName),
		SysNameKebabOld:  "shop",
		SysNameKebabNew:  SpacesToKebab(f.SystemName),
		SysNameLowerOld:  "shop",
		SysNameLowerNew:  SpacesToLower(f.SystemName),

		FrontendRepo:     mr.frontendRepo,
		BackendRepo:      mr.backendRepo,
		FrontendFullRepo: mr.frontendFullRepo,
		BackendFullRepo:  mr.backendFullRepo,

		SystemRepo:     mr.systemRepo,
		SystemFullRepo: mr.systemFullRepo,

		PreExistingRepos: preExistingSet,
	}
}

// templateRepo is the repo `init` copies and renames: greeter, a small
// system, so a new repo starts small (optivem/gh-optivem#165; shop before).
const templateRepo = "optivem/greeter"

// CloneTemplate clones the template repo optivem/greeter from GitHub into dir, then checks out ref.
// dir is pre-computed during ParseAndValidate (so the startup banner can show
// it); this function creates it on disk and populates it. ref must be non-empty
// (SHA or tag) — HEAD of main is never cloned as a final state. Called by the
// Prepare-phase step (not during ParseAndValidate) so the clone appears as a
// normal phased step in the output.
func CloneTemplate(ref, dir string) error {
	if ref == "" {
		return fmt.Errorf("ref must be non-empty — refusing to clone HEAD of main")
	}
	if dir == "" {
		return fmt.Errorf("dir must be non-empty")
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return fmt.Errorf("cannot create parent dir: %w", err)
	}
	// Clear any leftover template clone from a previous run against the same
	// --workdir. `gh repo clone` refuses to clone into an existing dir.
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("cannot clear existing template dir %s: %w", dir, err)
	}

	cmd := exec.Command("gh", "repo", "clone", templateRepo, dir)
	if out, cerr := cmd.CombinedOutput(); cerr != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("gh repo clone failed: %s\n%s", cerr, string(out))
	}

	checkout := exec.Command("git", "-C", dir, "checkout", ref)
	if cout, cerr := checkout.CombinedOutput(); cerr != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("git checkout %s failed: %s\n%s", ref, cerr, string(cout))
	}
	log.Successf("Cloned "+templateRepo+" to %s (pinned to %s)", dir, ref)
	return nil
}

// latestMetaRelease returns the tag of the most recently created meta-v* release in the template repo.
// Mirrors the resolution logic in .github/workflows/gh-acceptance-stage.yml.
func latestMetaRelease() (string, error) {
	cmd := exec.Command("gh", "api", "repos/"+templateRepo+"/releases?per_page=100",
		"--jq", `[.[] | select(.tag_name | startswith("meta-v"))] | sort_by(.created_at) | last | .tag_name`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gh api failed: %s\n%s", err, string(out))
	}
	tag := strings.TrimSpace(string(out))
	if tag == "" || tag == "null" {
		return "", fmt.Errorf("no meta-v* release found in %s — run its meta-prerelease-stage (and publish its tag as a release) first, or pass an explicit --template-ref", templateRepo)
	}
	return tag, nil
}

// LicenseName returns the human-readable license name. Thin shim over
// projectconfig.LicenseName — the canonical key→name map lives with the
// YAML schema so `gh-optivem.yaml`'s license field and the `--license`
// flag stay in lockstep.
func (c *Config) LicenseName() string {
	return projectconfig.LicenseName(c.License)
}

// EffectiveLang returns the primary system language (lang for monolith, backend-lang for multitier).
func (c *Config) EffectiveLang() string {
	if c.Arch == "monolith" {
		return c.Lang
	}
	return c.BackendLang
}

func applyLicenseDefault(f *RawFlags) error {
	if f.License == "" {
		f.License = projectconfig.LicenseMIT
	}
	if !projectconfig.IsValidLicense(f.License) {
		return fmt.Errorf("--license %q must be one of %s", f.License, projectconfig.LicenseKeyList())
	}
	return nil
}

// ValidateAndDeriveForYAML validates the YAML-affecting flag subset (the flags
// BindConfigInitFlags binds) and returns a *Config populated with just the
// fields steps.WriteOptivemYAMLToPath reads. Used by `gh optivem config init`
// to render gh-optivem.yaml without doing the full ParseAndValidate — no
// GitHub network checks, no env tokens, no workdir/clone-dir derivation.
//
// Returns an error rather than calling log.FatalExit so callers can drive
// behaviour from tests and so the pure local-file-write CLI surface fails
// with a regular error instead of a hard exit.
func ValidateAndDeriveForYAML(f *RawFlags) (*Config, error) {
	if f.Owner == "" || f.Repo == "" || f.SystemName == "" || f.Arch == "" || f.RepoStrategy == "" {
		return nil, fmt.Errorf("required flags: --owner, --repo, --system-name, --arch, --repo-strategy")
	}
	if msg := ValidateOwnerFormat(f.Owner); msg != "" {
		return nil, fmt.Errorf("--owner: %s", msg)
	}
	if msg := ValidateRepoFormat(f.Repo); msg != "" {
		return nil, fmt.Errorf("--repo: %s", msg)
	}
	if msg := ValidateSystemName(f.SystemName); msg != "" {
		return nil, fmt.Errorf("--system-name: %s", msg)
	}
	template, _, err := LoadTemplateManifest(f.TemplateRef)
	if err != nil {
		return nil, err
	}
	if msg := template.ValidateArch(f.Arch); msg != "" {
		return nil, fmt.Errorf("--arch %s", msg)
	}
	if msg := ValidateRepoStrategy(f.RepoStrategy); msg != "" {
		return nil, fmt.Errorf("--repo-strategy %s", msg)
	}
	if f.BranchingStrategy != "" {
		if msg := ValidateBranchingStrategy(f.BranchingStrategy); msg != "" {
			return nil, fmt.Errorf("--branching-strategy %s", msg)
		}
	}
	// License defaults to the same value bindYAMLAffectingFlags
	// uses when the operator doesn't pass the flag. Defaulting here too
	// means callers who build RawFlags by hand (tests, library users)
	// see identical behaviour to flag-driven callers.
	if err := applyLicenseDefault(f); err != nil {
		return nil, err
	}
	if msg := ValidateProjectURLFormat(f.ProjectURL); msg != "" {
		return nil, fmt.Errorf("--project-url %s", msg)
	}
	lc, err := resolveLangsErr(template, f)
	if err != nil {
		return nil, err
	}
	if err := resolvePathFlagsForYAML(f); err != nil {
		return nil, err
	}
	// --project-url may be omitted: project.url then defaults to the
	// scaffolded repository (https://github.com/<owner>/<repo>), whose
	// native issue statuses are the board. Pass it to track issues in
	// another repository.
	//
	// Existence check: the owner must resolve as a GitHub user/org,
	// through the package-level CheckOwnerExistsFn seam so test surfaces
	// stay offline.
	if err := CheckOwnerExists(f.Owner); err != nil {
		return nil, fmt.Errorf("--owner: %s", err.Error())
	}
	mr := deriveMultirepoNames(f.RepoStrategy, f.Arch, f.Owner, f.Repo)
	return &Config{
		Owner:            f.Owner,
		Repo:             f.Repo,
		FullRepo:         f.Owner + "/" + f.Repo,
		SystemName:       f.SystemName,
		Arch:             f.Arch,
		RepoStrategy:     f.RepoStrategy,
		Lang:             lc.lang,
		BackendLang:      lc.backendLang,
		FrontendLang:     lc.frontendLang,
		TestLang:         lc.testLang,
		License:          f.License,
		CopyrightHolder:  f.CopyrightHolder,
		ProjectURL:       defaultProjectURL(f.ProjectURL, f.Owner, f.Repo),
		SystemPath:       f.SystemPath,
		SystemTestPath:   f.SystemTestPath,
		BackendPath:      f.BackendPath,
		FrontendPath:     f.FrontendPath,
		FrontendRepo:     mr.frontendRepo,
		BackendRepo:      mr.backendRepo,
		FrontendFullRepo: mr.frontendFullRepo,
		BackendFullRepo:  mr.backendFullRepo,
		SystemRepo:       mr.systemRepo,
		SystemFullRepo:   mr.systemFullRepo,
	}, nil
}

// resolvePathFlagsForYAML fills any empty tier-path flag with the flat
// scaffold layout — the same defaults `gh optivem init` itself produces
// — so an operator running `gh optivem config init` for a freshly
// scaffolded project doesn't have to retype values that match the
// scaffolder's own output. Override individual paths only when the YAML
// is being written for a non-flat existing repo.
//
// Mismatched flags (e.g. --system-path on multitier) are still rejected
// so a typo doesn't silently land in the YAML.
func resolvePathFlagsForYAML(f *RawFlags) error {
	if f.SystemTestPath == "" {
		f.SystemTestPath = DefaultSystemTestPath
	}
	switch f.Arch {
	case "monolith":
		if f.SystemPath == "" {
			f.SystemPath = DefaultSystemPath
		}
		if f.BackendPath != "" {
			return fmt.Errorf("--backend-path is not valid for --arch %s", f.Arch)
		}
		if f.FrontendPath != "" {
			return fmt.Errorf("--frontend-path is not valid for --arch %s", f.Arch)
		}
	case "multitier":
		if f.BackendPath == "" {
			f.BackendPath = DefaultBackendPath
		}
		if f.FrontendPath == "" {
			f.FrontendPath = DefaultFrontendPath
		}
		if f.SystemPath != "" {
			return fmt.Errorf("--system-path is not valid for --arch %s", f.Arch)
		}
	}
	return nil
}
