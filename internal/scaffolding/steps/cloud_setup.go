package steps

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
)

// Cloud setup: scaffolds carry no GCP setup scripts or Terraform; the user
// runs them through `gh optivem cloud setup|teardown|domains`, which runs the
// copy the gh-optivem binary bundles (internal/scaffolding/cloudsetup). The
// cloud acceptance, QA and production stages are manual-dispatch only and
// fail fast without the GCP repo variables (gh-optivem docs/cloud-setup.md).

const (
	// cloudSetupGuideURL is the scaffold user's guide to the cloud stages.
	cloudSetupGuideURL = "https://github.com/optivem/gh-optivem/blob/main/docs/cloud-setup.md"

	// systemNameMaxLen is terraform/main.tf's cut of the derived name.
	systemNameMaxLen = 14
)

var nonSystemNameChar = regexp.MustCompile(`[^a-z0-9-]`)

// derivedSystemName mirrors shop's terraform/main.tf local.system_name for a
// repo name: lowercased, every character outside [a-z0-9-] replaced by "-",
// cut to 14 characters, leading/trailing "-" trimmed.
func derivedSystemName(repo string) string {
	s := nonSystemNameChar.ReplaceAllString(strings.ToLower(repo), "-")
	if len(s) > systemNameMaxLen {
		s = s[:systemNameMaxLen]
	}
	return strings.Trim(s, "-")
}

// cloudRunMaxSystemNameLen is the longest SYSTEM_NAME that keeps a multitier
// flavor's longest Cloud Run service name,
// <system>-multitier-<lang>-production-frontend, within Cloud Run's 49
// characters (shop setup-gcp.sh:6-7, terraform/main.tf:10-13). Monolith
// names are shorter and always fit the 14-character cut, as does
// multitier-java.
func cloudRunMaxSystemNameLen(lang string) int {
	const longestSuffix = len("-multitier-") + len("-production-frontend")
	return 49 - longestSuffix - len(lang)
}

// WarnCloudSystemName warns (never fails) when the SYSTEM_NAME
// `gh optivem cloud setup` (setup-gcp.sh) would derive from the repo name is too long for the scaffold's Cloud Run
// service names: over 8 characters for multitier-typescript, over 12 for
// multitier-dotnet. It does not pick a name; the user passes SYSTEM_NAME to
// `gh optivem cloud setup`.
func WarnCloudSystemName(cfg *config.Config) {
	if msg := cloudSystemNameWarning(cfg.Repo, cfg.Arch, cfg.BackendLang); msg != "" {
		for _, line := range strings.Split(msg, "\n") {
			log.Warn(line)
		}
	}
}

// cloudSystemNameWarning returns the warning for repo, or "" when the derived
// SYSTEM_NAME fits the flavor's Cloud Run service names.
func cloudSystemNameWarning(repo, arch, lang string) string {
	if arch != "multitier" || lang == "" {
		return ""
	}
	name := derivedSystemName(repo)
	limit := cloudRunMaxSystemNameLen(lang)
	if len(name) <= limit {
		return ""
	}
	return fmt.Sprintf("Cloud setup: gh optivem cloud setup would name this system %q (from the repo name), longer than %d characters, "+
		"so the multitier-%s production Cloud Run service names would exceed Cloud Run's 49-character limit and the production deploy would fail.\n"+
		"  The Docker pipeline is unaffected. Before deploying to Cloud Run, pick a name of 4-%d characters and run: SYSTEM_NAME=<short> gh optivem cloud setup\n"+
		"  See %s", name, limit, lang, limit, cloudSetupGuideURL)
}
