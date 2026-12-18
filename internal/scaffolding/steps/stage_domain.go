package steps

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/log"
)

// stageDomains maps each multitier stage caller the scaffold writes to the
// repo variable that holds its custom domain. `gh optivem cloud domains` sets
// the variable once the domain mapping is ready; while it is unset the input
// is empty and the stage stays on run.app.
var stageDomains = []struct{ workflow, variable string }{
	{"qa-stage.yml", "QA_DOMAIN"},
	{"prod-stage.yml", "PROD_DOMAIN"},
}

// stageVersionInputRE matches the `version: ${{ inputs.version }}` input of a
// stage caller's `with:` block, capturing its indentation.
var stageVersionInputRE = regexp.MustCompile(`(?m)^([ \t]+)version: \$\{\{ inputs\.version \}\}[ \t]*\r?\n`)

// stageDomainInputRE matches a `domain:` input already in the caller.
var stageDomainInputRE = regexp.MustCompile(`(?m)^[ \t]+domain:`)

// ensureStageDomains makes a multitier scaffold's QA and production stage
// callers pass their custom domain to _qa-stage.yml / _prod-stage.yml
// (optivem/gh-optivem#478). Greeter's callers pass it since optivem/greeter#165;
// a template ref from before that has none, so the input is added after
// `version:`. A caller that already passes a domain is left alone.
func ensureStageDomains(repoDir string) {
	for _, s := range stageDomains {
		path := filepath.Join(repoDir, Names.TargetWorkflowsDir, s.workflow)
		data, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("Custom domain: cannot read %s: %v", path, err)
		}
		content := string(data)
		if stageDomainInputRE.MatchString(content) {
			continue
		}
		loc := stageVersionInputRE.FindStringSubmatchIndex(content)
		if loc == nil {
			log.Fatalf("Custom domain: %s has no `version: ${{ inputs.version }}` input to add `domain:` after; the template's stage caller changed shape", path)
		}
		indent := content[loc[2]:loc[3]]
		nl := "\n"
		if strings.Contains(content[loc[0]:loc[1]], "\r\n") {
			nl = "\r\n"
		}
		insert := indent + "# `gh optivem cloud domains` sets this once the domain mapping is ready." + nl +
			indent + "domain: ${{ vars." + s.variable + " }}" + nl
		content = content[:loc[1]] + insert + content[loc[1]:]
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			log.Fatalf("Custom domain: cannot write %s: %v", path, err)
		}
		log.Successf("Custom domain: %s passes vars.%s", s.workflow, s.variable)
	}
}
