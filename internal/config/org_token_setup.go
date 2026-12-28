// The organization half of the token step, `environment setup --org <org>`:
// ask once for each token the pipelines read from the organization's GitHub
// Actions secrets, check them all with GitHub, and only then save them.
//
// A token value reaches gh on standard input, never in an argument, and is
// never printed, logged or put in an error.
package config

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/log"
)

// orgTokenNames are the tokens --org asks for. GHCR_TOKEN is also saved on this
// computer; only pipelines use VERIFY_TOKEN.
var orgTokenNames = []string{"GHCR_TOKEN", verifyTokenSpec.name}

// orgNameShape keeps anything but one path segment out of the API path.
var orgNameShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// orgTokenSetup is tokenSetup for the organization's secrets.
type orgTokenSetup struct {
	tokenSetup
	org string
	// gh runs the gh CLI with stdin and returns its standard output; a failure
	// carries what it wrote to standard error.
	gh func(stdin string, args ...string) (string, error)
}

// SetupOrganizationTokens is `gh optivem environment setup --org <org>`: only
// the token step, for the organization's Actions secrets.
func SetupOrganizationTokens(org string) error {
	log.Section("GitHub Actions secrets of " + org + ":")
	return orgTokenSetup{
		tokenSetup: newTokenSetup(func(format string, args ...any) { log.Infof(format, args...) }),
		org:        org,
		gh:         runGh,
	}.run()
}

func runGh(stdin string, args ...string) (string, error) {
	cmd := exec.Command("gh", args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "", ghNotFoundErr()
	case errors.As(err, &exit):
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

// orgToken is a token the user pasted.
type orgToken struct{ name, value string }

func (o orgTokenSetup) run() error {
	if !orgNameShape.MatchString(o.org) {
		return fmt.Errorf("--org %q is not an organization name (e.g. --org my-org)", o.org)
	}
	if !o.interactive() {
		return fmt.Errorf("standard input is not a terminal, so no token was asked for. "+
			"Run `gh optivem environment setup --org %s` in a terminal (in mintty: `winpty gh optivem environment setup --org %s`)", o.org, o.org)
	}
	if err := o.canStore(); err != nil {
		return fmt.Errorf("no token was asked for, because GHCR_TOKEN could not be saved on this computer: %w", err)
	}
	visibility, err := o.visibilityFlags()
	if err != nil {
		return err
	}
	tokens, err := o.ask()
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		o.say("  No token was pasted, so nothing was saved.")
		return nil
	}
	if err := o.checkAll(tokens); err != nil {
		return err
	}
	return o.save(tokens, visibility)
}

// visibilityFlags returns, for each token, the `gh secret set` flags that keep
// the repository visibility its secret has now, or that make a new one visible
// to all repositories. Listing the secrets needs the permission to manage them,
// so this is also the permission check.
func (o orgTokenSetup) visibilityFlags() (map[string][]string, error) {
	secrets := "orgs/" + o.org + "/actions/secrets"
	out, err := o.gh("", "api", "--paginate", secrets+"?per_page=100", "--jq", `.secrets[] | [.name, .visibility] | @tsv`)
	if err != nil {
		return nil, o.secretsUnreadable(err)
	}
	flags := map[string][]string{}
	for _, name := range orgTokenNames {
		flags[name] = []string{"--visibility", "all"}
	}
	for line := range strings.Lines(out) {
		name, visibility, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if flags[name] == nil {
			continue
		}
		switch visibility {
		case "all", "private":
			flags[name] = []string{"--visibility", visibility}
		case "selected":
			repos, err := o.gh("", "api", "--paginate", secrets+"/"+name+"/repositories?per_page=100", "--jq", ".repositories[].name")
			if err != nil {
				return nil, fmt.Errorf("no token was asked for: could not read which repositories see the %s secret %s: %w", o.org, name, err)
			}
			flags[name] = []string{"--visibility", visibility, "--no-repos-selected"}
			if names := strings.Fields(repos); len(names) > 0 {
				flags[name] = []string{"--visibility", visibility, "--repos", strings.Join(names, ",")}
			}
		default:
			return nil, fmt.Errorf("no token was asked for: the %s secret %s has the unknown visibility %q, which could not be kept", o.org, name, visibility)
		}
	}
	return flags, nil
}

// secretsUnreadable says why the organization's secrets cannot be managed.
// GitHub answers 404 both for an unknown organization and for one whose secrets
// this login may not see.
func (o orgTokenSetup) secretsUnreadable(err error) error {
	fix := "Fix: `gh auth refresh -h github.com -s admin:org`, signed in as an owner of the organization " +
		"(when GH_TOKEN or GITHUB_TOKEN is set, gh uses that token instead: unset it, or give it admin:org)"
	switch {
	case strings.Contains(err.Error(), "(HTTP 403)"):
		return fmt.Errorf("no token was asked for: your gh login may not manage the Actions secrets of %s: %w\n    %s", o.org, err, fix)
	case strings.Contains(err.Error(), "(HTTP 404)"):
		return fmt.Errorf("no token was asked for: there is no organization with that name, or your gh login may not manage the Actions secrets of %s: %w\n    %s", o.org, err, fix)
	}
	return fmt.Errorf("no token was asked for: could not read the Actions secrets of %s: %w\n    Check: gh auth status", o.org, err)
}

// ask reads each token once; one the user skips is left out.
func (o orgTokenSetup) ask() ([]orgToken, error) {
	var tokens []orgToken
	for _, name := range orgTokenNames {
		o.say("  %s (scopes: %s): when the token is still valid, paste its current value. Else:", name, strings.Join(githubTokenScopes(name), ", "))
		for _, line := range renewAdvice(name, githubTokenStatus{state: tokenRejected}) {
			o.say("    %s", line)
		}
		value, err := o.readSecret(fmt.Sprintf("    Paste %s, or press Enter to skip it: ", name))
		if err != nil {
			return nil, fmt.Errorf("%s: could not read the token, nothing was saved: %w", name, err)
		}
		if value = strings.TrimSpace(value); value == "" {
			o.say("    %s skipped.", name)
			continue
		}
		tokens = append(tokens, orgToken{name, value})
	}
	return tokens, nil
}

// checkAll fails, naming every token that is not good, unless all of them are.
func (o orgTokenSetup) checkAll(tokens []orgToken) error {
	var failures []error
	for _, t := range tokens {
		st, warning, err := o.check(t.name, t.value)
		// Goes first: ghcr.io may refuse such a token too, which says less.
		if st.scopesUnreported {
			err = fmt.Errorf("its scopes can't be checked, because GitHub does not report them (a fine-grained token). Make a classic token, the scopes are ticked: %s", newTokenLink(t.name))
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", t.name, err))
			if st.state == tokenMissingScope {
				for _, line := range renewAdvice(t.name, st) {
					o.say("    %s", line)
				}
			}
			continue
		}
		if warning != "" {
			o.say("  Warning: %s", warning)
			continue
		}
		o.say("  %s: %s", t.name, st.describe())
	}
	if len(failures) > 0 {
		return fmt.Errorf("nothing was saved, because not every token is good:\n%w", errors.Join(failures...))
	}
	return nil
}

// save writes the organization's secrets, and GHCR_TOKEN on this computer too.
func (o orgTokenSetup) save(tokens []orgToken, visibility map[string][]string) error {
	var failures []error
	for i, t := range tokens {
		args := append([]string{"secret", "set", t.name, "--org", o.org}, visibility[t.name]...)
		if _, err := o.gh(t.value, args...); err != nil {
			var left []string
			for _, u := range tokens[i:] {
				left = append(left, u.name)
			}
			// gh does not print the value; this keeps it so if that changes.
			reason := strings.ReplaceAll(err.Error(), t.value, "***")
			failures = append(failures, fmt.Errorf("could not write the %s secret %s, not saved: %s: %s", o.org, t.name, strings.Join(left, ", "), reason))
			break
		}
		o.say("  %s: %s secret updated.", t.name, o.org)
		if t.name != "GHCR_TOKEN" {
			continue
		}
		where, note, err := o.store(t.name, t.value)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: the %s secret is updated, but the token could not be saved on this computer: %w", t.name, o.org, err))
			continue
		}
		o.say("  %s: saved to %s. Restart VS Code and your terminals so they see the new value.", t.name, where)
		if note != "" {
			o.say("    %s", note)
		}
	}
	return errors.Join(failures...)
}
