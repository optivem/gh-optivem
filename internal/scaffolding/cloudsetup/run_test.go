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
const customDomains = "# Maps the permanent environments of the reference variant (multitier-typescript) to custom domains:\n" +
	"#   - one cloud acceptance run of the reference variant (and a QA deploy), so the services to map exist\n" +
	"SYSTEM=\"${SYSTEM:-$(gh variable get SYSTEM_NAME)}\"\n" +
	"FLAVOR=multitier-typescript\n" +
	"ensure_mapping ACC_DOMAIN \"${ACC_DOMAIN:-}\" \"${SYSTEM}-${FLAVOR}-stub-frontend\" \"${FLAVOR}-acceptance-stage.yml\"\n" +
	"ensure_mapping QA_DOMAIN \"${QA_DOMAIN:-}\" \"${SYSTEM}-${FLAVOR}-qa-frontend\" \"${FLAVOR}-qa-stage.yml\"\n" +
	"ensure_mapping PROD_DOMAIN \"${PROD_DOMAIN:-}\" \"${SYSTEM}-${FLAVOR}-production-frontend\" \"${FLAVOR}-prod-stage.yml\"\n"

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
	if got := strings.Join(Commands(), ","); got != "domains,setup,teardown,teardown-all,view-all" {
		t.Errorf("Commands() = %s", got)
	}
	for cmd, want := range map[string]string{"setup": "setup-gcp.sh", "teardown": "teardown-gcp.sh", "domains": "setup-custom-domains.sh", "view-all": "view-everything.sh", "teardown-all": "teardown-everything.sh"} {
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
				"\nFLAVOR=multitier-" + lang + "\n",
				`"${SYSTEM}-${FLAVOR}-stub-frontend" "acceptance-stage.yml"`,
				`"qa-stage.yml"`,
				`"prod-stage.yml"`,
				"environments of this system to custom domains",
				"one cloud acceptance run (acceptance-stage.yml)",
			} {
				if !strings.Contains(s, want) {
					t.Errorf("setup-custom-domains.sh lacks %q:\n%s", want, s)
				}
			}
			if strings.Contains(s, "-acceptance-stage.yml\"") || strings.Contains(s, "reference variant") {
				t.Errorf("setup-custom-domains.sh still names the reference variant:\n%s", s)
			}
		})
	}
}

// TestExtract_RealBundle runs every architecture and language init supports
// against the committed bundle, so a script change that breaks a rewrite
// fails here and not in a scaffolded repo.
func TestExtract_RealBundle(t *testing.T) {
	bundle := os.DirFS("bundle")
	for _, arch := range []string{"monolith", "multitier"} {
		for _, lang := range []string{"java", "dotnet", "typescript"} {
			t.Run(arch+"-"+lang, func(t *testing.T) {
				dir := t.TempDir()
				if err := Extract(bundle, dir, Rewrites(arch, lang)); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(filepath.Join(dir, "setup-custom-domains.sh"))
				if err != nil {
					t.Fatal(err)
				}
				s := string(data)
				for _, want := range []string{`"acceptance-stage.yml"`, `"qa-stage.yml"`, `"prod-stage.yml"`} {
					if !strings.Contains(s, want) {
						t.Errorf("lacks %q", want)
					}
				}
				if arch == "multitier" {
					if want := "\nFLAVOR=multitier-" + lang + "\n"; !strings.Contains(s, want) {
						t.Errorf("lacks %q", want)
					}
					if lang != "typescript" && strings.Contains(s, "multitier-typescript") {
						t.Error("still names multitier-typescript")
					}
				}
			})
		}
	}
}

func TestRewrites(t *testing.T) {
	if r := Rewrites("", ""); r != nil {
		t.Errorf("no config: want no rewrites, got %v", r)
	}
	if r := Rewrites("monolith", "java"); len(r) != 3 || r[0][1] != "acceptance-stage.yml" {
		t.Errorf("monolith: want only the three stage workflow names, got %v", r)
	}
	if r := Rewrites("multitier", "typescript"); len(r) != 6 {
		t.Errorf("multitier: want 6 rewrites, got %d", len(r))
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

func TestExtract_RewriteMatchingNothingFails(t *testing.T) {
	rewrites := append(Rewrites("multitier", "java"), [2]string{"no-such-line-in-any-script", "x"})
	err := Extract(fakeBundle(), t.TempDir(), rewrites)
	if err == nil {
		t.Fatal("a rewrite that matches nothing must fail")
	}
	for _, want := range []string{`"no-such-line-in-any-script"`, "setup-custom-domains.sh", "setup-gcp.sh"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	// Every real rewrite matches the reference scripts.
	if err := Extract(fakeBundle(), t.TempDir(), Rewrites("multitier", "java")); err != nil {
		t.Errorf("matching rewrites: %v", err)
	}
}

// stubBashLookup swaps the bash lookup seams for one test.
func stubBashLookup(t *testing.T, osName string, paths map[string]string, files map[string]bool) {
	t.Helper()
	prevLook, prevOS, prevEnv, prevFile := lookPath, goos, getenv, isFile
	t.Cleanup(func() { lookPath, goos, getenv, isFile = prevLook, prevOS, prevEnv, prevFile })
	goos = osName
	lookPath = func(name string) (string, error) {
		if p, ok := paths[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
	getenv = func(string) string { return "" }
	isFile = func(p string) bool { return files[p] }
}

func TestFindBash(t *testing.T) {
	wsl := `C:\Windows\System32\bash.exe`
	git := filepath.Join("C:", "Git", "cmd", "git.exe")
	gitBash := filepath.Join("C:", "Git", "bin", "bash.exe")

	stubBashLookup(t, "linux", map[string]string{"bash": "/usr/bin/bash"}, nil)
	if got, err := findBash(); err != nil || got != "/usr/bin/bash" {
		t.Errorf("linux: %q, %v", got, err)
	}

	stubBashLookup(t, "windows", map[string]string{"bash": wsl, "git": git}, map[string]bool{gitBash: true})
	if got, err := findBash(); err != nil || got != gitBash {
		t.Errorf("windows WSL bash with Git Bash: %q, %v; want %q", got, err, gitBash)
	}

	stubBashLookup(t, "windows", map[string]string{"bash": wsl}, nil)
	if _, err := findBash(); err == nil || !strings.Contains(err.Error(), "WSL") {
		t.Errorf("windows WSL bash only: err = %v; want a WSL error", err)
	}

	stubBashLookup(t, "windows", map[string]string{"bash": gitBash}, nil)
	if got, err := findBash(); err != nil || got != gitBash {
		t.Errorf("windows Git Bash on PATH: %q, %v", got, err)
	}
}

func TestCopyLocalTerraform(t *testing.T) {
	repo := t.TempDir()
	tf := filepath.Join(repo, "terraform")
	if err := os.MkdirAll(tf, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"secrets.local.tf": "# secret\n", "other.tf": "# not local\n"} {
		if err := os.WriteFile(filepath.Join(tf, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := Extract(fakeBundle(), dir, nil); err != nil {
		t.Fatal(err)
	}
	if err := CopyLocalTerraform(fakeBundle(), repo, dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "terraform", "secrets.local.tf"))
	if err != nil || string(got) != "# secret\n" {
		t.Errorf("secrets.local.tf not copied: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "terraform", "other.tf")); err == nil {
		t.Error("a file that is not *.local.tf was copied")
	}
}

func TestCopyLocalTerraform_RefusesBundledFile(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "terraform"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "terraform", "shop.local.tf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := fakeBundle()
	bundle["terraform/shop.local.tf"] = &fstest.MapFile{Data: []byte("bundled")}
	err := CopyLocalTerraform(bundle, repo, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "terraform/shop.local.tf") {
		t.Errorf("want a refusal naming terraform/shop.local.tf, got %v", err)
	}
}

func TestRun_IncludesLocalTerraform(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "terraform"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "terraform", "app.local.tf"), []byte("# app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := fakeBundle()
	bundle["setup-gcp.sh"] = &fstest.MapFile{Data: []byte("cat \"$(dirname \"$0\")/terraform/app.local.tf\"\n")}
	var out bytes.Buffer
	if err := Run(bundle, RunOptions{Command: "setup", RepoDir: repo, Bash: bash, Stdout: &out, Stderr: &out}); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if !strings.Contains(out.String(), "# app") {
		t.Errorf("the script did not see the repo's app.local.tf: %q", out.String())
	}
}
