package cloudsetup

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// optivem/gh-optivem#555: the scripts run from a temporary copy of the bundle,
// which is no git repo, so gh cannot tell the repo from the current folder.

// ghStandIn behaves like gh outside a git repo: variable and secret calls work
// only when they name the repo, and `repo view` only in the repo folder.
const ghStandIn = `set -euo pipefail
step_start() { :; }
gh() {
  case "$1" in
    variable|secret)
      if [[ " $* " != *" -R o/r "* ]]; then
        echo "failed to run git: fatal: not a git repository (or any of the parent directories): .git" >&2
        return 1
      fi
      echo "gh $*" >> "$GH_LOG"
      if [[ "$2" == get ]]; then echo value; fi ;;
    repo)
      if [[ "$PWD" != "$(cd "$CLOUD_REPO_ROOT" && pwd)" ]]; then echo "fatal: not a git repository" >&2; return 1; fi
      echo o/r ;;
    api) return 0 ;;
  esac
}
`

// runOutsideRepo runs the script body with the stand-in from dir and returns
// the gh calls made.
func runOutsideRepo(t *testing.T, dir, body string, env ...string) string {
	t.Helper()
	bash, err := findBash()
	if err != nil {
		t.Skipf("no bash: %v", err)
	}
	work := t.TempDir()
	script, log := filepath.Join(work, "step.sh"), filepath.Join(work, "gh.log")
	if err := os.WriteFile(script, []byte(ghStandIn+body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, filepath.ToSlash(script))
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GH_LOG="+filepath.ToSlash(log)), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(calls)
}

func bundleScript(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("bundle", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestGitHubStepNeedsNoRepoFolder(t *testing.T) {
	setup := bundleScript(t, "setup-gcp.sh")
	from := strings.Index(setup, `step_start "Configuring the GitHub repository"`)
	to := strings.Index(setup, "# Secret Manager values")
	if from < 0 || to < from {
		t.Fatal("setup-gcp.sh no longer has the GitHub step between these markers")
	}
	vars := "REPO=o/r PROJECT_ID=p REGION=r WIF_PROVIDER=w SA_EMAIL=s SYSTEM=sys\ngithub_environments_for() { echo qa; }\nSELECTED_FLAVORS=(multitier-java)\n"
	for env, want := range map[string]string{
		"":   "gh variable set GCP_PROJECT_ID -R o/r --body p",
		"qa": "gh variable set GCP_PROJECT_ID -R o/r --env qa --body p",
	} {
		calls := runOutsideRepo(t, t.TempDir(), vars+"ENVIRONMENT="+env+"\n"+setup[from:to])
		if !strings.Contains(calls, want) || !strings.Contains(calls, "gh variable set SYSTEM_NAME -R o/r --body sys") {
			t.Errorf("environment %q: calls\n%s", env, calls)
		}
	}
}

// domainsRun sources setup-custom-domains.sh with a domain whose mapping is
// ready, so it reads and writes the variables.
func domainsRun(t *testing.T) string {
	t.Helper()
	script := bundleScript(t, "setup-custom-domains.sh")
	return `gcloud() { if [[ "$*" == *--format=json* ]]; then echo ready; elif [[ "$*" == *"domain-mappings describe"* ]]; then echo "value-multitier-typescript-stub-frontend"; fi; }
jq() { echo True; }
export ACC_DOMAIN=acc.example.com KEYCLOAK_DOMAIN=auth.example.com GH_ENVS=qa MAIN_PROJECT_ID=
` + strings.ReplaceAll(script, `KEYCLOAK_DOMAIN "${KEYCLOAK_DOMAIN:-}"`, `KEYCLOAK_DOMAIN ""`) + `
set_variable KEYCLOAK_DOMAIN auth.example.com
`
}

func TestCustomDomainsNeedNoRepoFolder(t *testing.T) {
	repo := t.TempDir()
	check := func(t *testing.T, calls string) {
		t.Helper()
		for _, want := range []string{
			"gh variable get GCP_PROJECT_ID -R o/r",
			"gh variable set ACC_DOMAIN -R o/r --body acc.example.com",
			"gh variable set KEYCLOAK_DOMAIN -R o/r --env qa --body auth.example.com",
		} {
			if !strings.Contains(calls, want) {
				t.Errorf("calls lack %q:\n%s", want, calls)
			}
		}
	}
	t.Run("called by setup", func(t *testing.T) {
		check(t, runOutsideRepo(t, t.TempDir(), domainsRun(t), "REPO=o/r", "CLOUD_REPO_ROOT="+filepath.ToSlash(repo)))
	})
	t.Run("run on its own", func(t *testing.T) {
		check(t, runOutsideRepo(t, repo, domainsRun(t), "CLOUD_REPO_ROOT="+filepath.ToSlash(repo)))
	})
}

// ghRepoCall matches a command that reads or writes a variable or secret.
var ghRepoCall = regexp.MustCompile(`\bgh (variable|secret|"\$kind") (set|get|list|delete)\b`)

func TestEveryVariableAndSecretCallNamesItsRepo(t *testing.T) {
	err := fs.WalkDir(os.DirFS("bundle"), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".sh") || strings.HasSuffix(p, ".test.sh") {
			return err
		}
		for n, line := range strings.Split(bundleScript(t, p), "\n") {
			code := strings.TrimSpace(line)
			// Comments and printed advice are not calls.
			if strings.HasPrefix(code, "#") || strings.HasPrefix(code, "echo ") {
				continue
			}
			if ghRepoCall.MatchString(code) && !strings.Contains(code, `-R "$REPO"`) {
				t.Errorf("%s:%d does not name its repo: %s", p, n+1, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProductionStageHasNoReleaseEnvironment(t *testing.T) {
	bash, err := findBash()
	if err != nil {
		t.Skipf("no bash: %v", err)
	}
	script := bundleScript(t, "terraform/state-backend.sh") + "\ngithub_environments_for production monolith-java multitier-dotnet\n"
	path := filepath.Join(t.TempDir(), "envs.sh")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bash, filepath.ToSlash(path)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := strings.Fields(string(out))
	want := []string{"production", "monolith-java-production", "multitier-dotnet-production"}
	if !slices.Equal(got, want) {
		t.Errorf("production stage environments = %q, want %q", got, want)
	}
}
