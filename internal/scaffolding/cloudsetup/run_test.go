package cloudsetup

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

// customDomains is the shape of shop's setup-custom-domains.sh lines the
// rewrites touch.
const customDomains = "# Maps the permanent acceptance (stub) and E2E (real) environments of the reference variant\n" +
	"# (multitier-java) to custom domains, and sets the repo variables the acceptance stage reads.\n" +
	"#   - one cloud acceptance run of multitier-java, so the services to map exist\n" +
	"SYSTEM=\"${SYSTEM:-$(gh variable get SYSTEM_NAME)}\"\n" +
	"    echo \"     Run the cloud acceptance stage once (gh workflow run multitier-java-acceptance-stage.yml), then re-run this script.\"\n" +
	"ensure_mapping ACC_DOMAIN \"${ACC_DOMAIN:-}\" \"${SYSTEM}-multitier-java-stub-frontend\"\n" +
	"ensure_mapping E2E_DOMAIN \"${E2E_DOMAIN:-}\" \"${SYSTEM}-multitier-java-real-frontend\"\n"

func fakeBundle() fstest.MapFS {
	return fstest.MapFS{
		"README.md":               {Data: []byte("# Bundled cloud setup\n")},
		"setup-gcp.sh":            {Data: []byte("echo setup \"$@\" \"$CLOUD_REPO_ROOT\" \"$SYSTEM_NAME\" \"$(pwd)\"\nsource \"$(dirname \"$0\")/terraform/neon.sh\"\n")},
		"teardown-gcp.sh":         {Data: []byte("echo teardown \"$@\"\nexit 3\n")},
		"setup-custom-domains.sh": {Data: []byte(customDomains)},
		"terraform/neon.sh":       {Data: []byte("echo neon sourced\n")},
		"terraform/main.tf":       {Data: []byte("# <system>-multitier-java-real-frontend\n")},
	}
}

func TestCommands(t *testing.T) {
	if got := strings.Join(Commands(), ","); got != "domains,setup,teardown" {
		t.Errorf("Commands() = %s", got)
	}
	for cmd, want := range map[string]string{"setup": "setup-gcp.sh", "teardown": "teardown-gcp.sh", "domains": "setup-custom-domains.sh"} {
		if got, ok := ScriptFor(cmd); !ok || got != want {
			t.Errorf("ScriptFor(%q) = %q, %v", cmd, got, ok)
		}
	}
}

func TestExtract_Multitier(t *testing.T) {
	for _, lang := range []string{"java", "dotnet", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			dir := t.TempDir()
			if err := Extract(fakeBundle(), dir, Rewrites("multitier", lang)); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
				t.Error("bundle README extracted")
			}
			info, err := os.Stat(filepath.Join(dir, "terraform", "neon.sh"))
			if err != nil {
				t.Fatalf("terraform/neon.sh not extracted: %v", err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
				t.Errorf("terraform/neon.sh not executable: %v", info.Mode())
			}
			// Only scripts are rewritten.
			tf, _ := os.ReadFile(filepath.Join(dir, "terraform", "main.tf"))
			if !strings.Contains(string(tf), "multitier-java-real-frontend") {
				t.Errorf("main.tf rewritten: %s", tf)
			}
			data, _ := os.ReadFile(filepath.Join(dir, "setup-custom-domains.sh"))
			s := string(data)
			for _, want := range []string{
				`PREFIX="multitier-` + lang + `"`,
				`"${SYSTEM}-${PREFIX}-stub-frontend"`,
				`"${SYSTEM}-${PREFIX}-real-frontend"`,
				"gh workflow run acceptance-stage.yml",
				"environments of this system to custom domains",
				"one cloud acceptance run (acceptance-stage.yml)",
			} {
				if !strings.Contains(s, want) {
					t.Errorf("setup-custom-domains.sh lacks %q:\n%s", want, s)
				}
			}
			leftovers := []string{"multitier-java-acceptance-stage", "multitier-" + lang + "-"}
			if lang != "java" {
				leftovers = append(leftovers, "multitier-java")
			}
			for _, l := range leftovers {
				if strings.Contains(s, l) {
					t.Errorf("setup-custom-domains.sh still contains %q:\n%s", l, s)
				}
			}
		})
	}
}

func TestRewrites(t *testing.T) {
	if r := Rewrites("", ""); r != nil {
		t.Errorf("no config: want no rewrites, got %v", r)
	}
	if r := Rewrites("monolith", "java"); len(r) != 1 || r[0][1] != "acceptance-stage.yml" {
		t.Errorf("monolith: want only the acceptance-stage hint, got %v", r)
	}
	if r := Rewrites("multitier", "typescript"); len(r) != 5 {
		t.Errorf("multitier: want 5 rewrites, got %d", len(r))
	}
}

func TestRun(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	repo := t.TempDir()
	t.Setenv("SYSTEM_NAME", "bookshop")
	t.Setenv(RepoRootEnv, "")
	var out bytes.Buffer
	err = Run(fakeBundle(), RunOptions{Command: "setup", RepoDir: repo, Args: []string{"--yes", "--env", "qa"},
		Bash: bash, Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{"setup --yes --env qa", "bookshop", "neon sourced"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	// CLOUD_REPO_ROOT and the working directory are the repo, not the temp dir.
	if strings.Count(got, filepath.Base(repo)) < 2 {
		t.Errorf("CLOUD_REPO_ROOT / cwd not the repo %s:\n%s", repo, got)
	}

	out.Reset()
	err = Run(fakeBundle(), RunOptions{Command: "teardown", RepoDir: repo, Bash: bash, Stdout: &out, Stderr: &out})
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("teardown: want exit 3, got %v", err)
	}

	if err := Run(fakeBundle(), RunOptions{Command: "nope", RepoDir: repo, Bash: bash}); err == nil {
		t.Error("unknown command accepted")
	}
}

// TestRun_RemovesTempDir checks the per-run temp dir is gone after the run.
func TestRun_RemovesTempDir(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	var out bytes.Buffer
	if err := Run(fakeBundle(), RunOptions{Command: "setup", RepoDir: t.TempDir(), Bash: bash, Stdout: &out, Stderr: &out}); err != nil {
		t.Fatalf("setup: %v\n%s", err, out.String())
	}
	entries, _ := os.ReadDir(tmp)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "gh-optivem-cloud-") {
			t.Errorf("temp dir %s left behind", e.Name())
		}
	}
}
