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
var stageDomains = []struct{ workflow, reusable, variable string }{
	{"qa-stage.yml", "_qa-stage.yml", "QA_DOMAIN"},
	{"prod-stage.yml", "_prod-stage.yml", "PROD_DOMAIN"},
}

// stageVersionInputRE matches the `version: ${{ inputs.version }}` input of a
// stage caller's `with:` block, capturing its indentation.
var stageVersionInputRE = regexp.MustCompile(`(?m)^([ \t]+)version: \$\{\{ inputs\.version \}\}[ \t]*\r?\n`)

// stageDomainInputRE matches a `domain:` input in a `with:` block.
var stageDomainInputRE = regexp.MustCompile(`(?m)^[ \t]+domain:`)

// stageWithBlock returns the bounds of the `with:` inputs of the job in
// content that uses the reusable workflow; ok is false when there is no such
// job or it has no `with:` block.
func stageWithBlock(content, reusable string) (start, end int, ok bool) {
	usesRE := regexp.MustCompile(`^([ \t]+)uses:[ \t]*["']?[^ \t"'#]*/` + regexp.QuoteMeta(reusable) + `(@[^ \t"'#]+)?["']?[ \t]*(#.*)?$`)
	lines := strings.SplitAfter(content, "\n")
	offsets := make([]int, len(lines)+1)
	for i, l := range lines {
		offsets[i+1] = offsets[i] + len(l)
	}
	// indent is a line's indentation, or -1 for a blank or comment line, which
	// ends no block.
	indent := func(i int) int {
		text := strings.TrimLeft(strings.TrimRight(lines[i], "\r\n"), " \t")
		if text == "" || strings.HasPrefix(text, "#") {
			return -1
		}
		return len(strings.TrimRight(lines[i], "\r\n")) - len(text)
	}
	// blockEnd is the first line after i that is indented less than depth.
	blockEnd := func(i, depth int) int {
		for i++; i < len(lines); i++ {
			if n := indent(i); n >= 0 && n < depth {
				break
			}
		}
		return i
	}
	for i := range lines {
		m := usesRE.FindStringSubmatch(strings.TrimRight(lines[i], "\r\n"))
		if m == nil {
			continue
		}
		depth := len(m[1])
		first := i
		for first > 0 && (indent(first-1) < 0 || indent(first-1) >= depth) {
			first--
		}
		for j := first; j < blockEnd(i, depth); j++ {
			if indent(j) == depth && strings.HasPrefix(strings.TrimSpace(lines[j]), "with:") {
				return offsets[j+1], offsets[blockEnd(j, depth+1)], true
			}
		}
	}
	return 0, 0, false
}

// ensureStageDomains makes a multitier scaffold's QA and production stage
// callers pass their custom domain to _qa-stage.yml / _prod-stage.yml
// (optivem/gh-optivem#478). Greeter's callers pass it since optivem/greeter#165;
// a template ref from before that has none, so the input is added after
// `version:`. A stage job that already passes a domain is left alone.
func ensureStageDomains(repoDir string) {
	for _, s := range stageDomains {
		path := filepath.Join(repoDir, Names.TargetWorkflowsDir, s.workflow)
		data, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("Custom domain: cannot read %s: %v", path, err)
		}
		content := string(data)
		start, end, ok := stageWithBlock(content, s.reusable)
		if ok && stageDomainInputRE.MatchString(content[start:end]) {
			continue
		}
		var loc []int
		if ok {
			loc = stageVersionInputRE.FindStringSubmatchIndex(content[start:end])
		}
		if loc == nil {
			log.Fatalf("Custom domain: %s has no job using %s with a `version: ${{ inputs.version }}` input to add `domain:` after; the template's stage caller changed shape", path, s.reusable)
		}
		for i := range loc {
			loc[i] += start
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
