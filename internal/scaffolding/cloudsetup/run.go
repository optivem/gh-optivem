package cloudsetup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// RepoRootEnv is the variable the bundled scripts read the repo from: its
// cloud.yaml, local hooks (setup-gcp.local.sh, teardown-gcp.local.sh; the
// terraform/*.local.tf files are copied in, CopyLocalTerraform), the
// Keycloak Dockerfile check and .tmp/logs. Without it they use their own
// folder, which is the temp dir a run extracts them to.
const RepoRootEnv = "CLOUD_REPO_ROOT"

// ErrNotBundled is returned when the binary was built without the bundle (a
// plain go build).
var ErrNotBundled = errors.New("this gh-optivem build bundles no cloud setup files (a plain go build): " +
	"install a release (gh extension install optivem/gh-optivem), or run scripts/install.sh, " +
	"which bundles them from the latest meta-v* tag of optivem/shop")

// commandScripts maps each `gh optivem cloud` command to the bundled script it runs.
var commandScripts = map[string]string{
	"setup":        "setup-gcp.sh",
	"teardown":     "teardown-gcp.sh",
	"view-all":     "view-everything.sh",
	"teardown-all": "teardown-everything.sh",
	"domains":      "setup-custom-domains.sh",
}

// Commands returns the cloud command names, sorted.
func Commands() []string {
	out := make([]string, 0, len(commandScripts))
	for c := range commandScripts {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// ScriptFor returns the bundled script a cloud command runs.
func ScriptFor(command string) (string, bool) {
	s, ok := commandScripts[command]
	return s, ok
}

// shopReferenceFlavor is the flavor shop's cloud scripts name as their
// reference variant (setup-custom-domains.sh sets FLAVOR to it).
const shopReferenceFlavor = "multitier-typescript"

// Rewrites points the scripts' shop-specific names at a scaffolded repo of
// arch and lang (multitier: the backend language): the flattened stage
// workflow files (acceptance-stage.yml, qa-stage.yml, prod-stage.yml), and
// (multitier) the repo's Cloud Run service names. A scaffold keeps the
// callers' architecture / language inputs, so its services are still named
// <system>-<arch>-<lang>-<stack>-...; only the FLAVOR the domains script
// builds them from changes. arch "" (no single-config repo, e.g. shop itself)
// means no rewrites.
func Rewrites(arch, lang string) [][2]string {
	if arch == "" {
		return nil
	}
	r := [][2]string{
		{"${FLAVOR}-acceptance-stage.yml", "acceptance-stage.yml"},
		{"${FLAVOR}-qa-stage.yml", "qa-stage.yml"},
		{"${FLAVOR}-prod-stage.yml", "prod-stage.yml"},
	}
	if arch != archMultitier || lang == "" {
		return r
	}
	return append(r,
		[2]string{"\nFLAVOR=" + shopReferenceFlavor + "\n", "\nFLAVOR=" + archMultitier + "-" + lang + "\n"},
		[2]string{"of the reference variant (" + shopReferenceFlavor + ")", "of this system"},
		[2]string{"one cloud acceptance run of the reference variant", "one cloud acceptance run (acceptance-stage.yml)"},
	)
}

// Extract writes every bundled file except the bundle README into dir, with
// rewrites applied to the scripts (*.sh). Scripts are written executable,
// because setup-gcp.sh runs check-prereqs.sh and the terraform/ helpers
// directly. A rewrite that matches in no script is an error naming the
// pattern and the scripts searched: the bundled scripts changed, and running
// them unrewritten would point the user at the reference variant.
func Extract(bundle fs.FS, dir string, rewrites [][2]string) error {
	matched := make([]bool, len(rewrites))
	var scripts []string
	err := fs.WalkDir(bundle, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		target := filepath.Join(dir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if p == bundleReadme {
			return nil
		}
		data, err := fs.ReadFile(bundle, p)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if path.Ext(p) == ".sh" {
			mode = 0o755
			scripts = append(scripts, p)
			s := string(data)
			for i, r := range rewrites {
				if strings.Contains(s, r[0]) {
					matched[i] = true
					s = strings.ReplaceAll(s, r[0], r[1])
				}
			}
			data = []byte(s)
		}
		return os.WriteFile(target, data, mode)
	})
	if err != nil {
		return err
	}
	for i, ok := range matched {
		if !ok {
			return fmt.Errorf("cloud bundle rewrite %q matched nothing in the bundled scripts (%s): the scripts changed, so this gh-optivem cannot point them at this repo; upgrade gh-optivem",
				rewrites[i][0], strings.Join(scripts, ", "))
		}
	}
	return nil
}

// localTerraformDir is where a repo keeps its own Terraform files, and where
// the bundle's Terraform lives.
const localTerraformDir = "terraform"

// CopyLocalTerraform copies the repo's terraform/*.local.tf files into the
// extracted bundle's terraform/ folder, so the setup and teardown plan and
// destroy them with the bundled resources (app secrets, extra services). A
// repo file the bundle also ships is refused by name, never overwritten.
// A repo without terraform/*.local.tf copies nothing.
func CopyLocalTerraform(bundle fs.FS, repoDir, dir string) error {
	files, err := filepath.Glob(filepath.Join(repoDir, localTerraformDir, "*.local.tf"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		name := filepath.Base(f)
		info, err := os.Stat(f)
		if err != nil {
			return err
		}
		if info.IsDir() {
			continue
		}
		if _, err := fs.Stat(bundle, path.Join(localTerraformDir, name)); err == nil {
			return fmt.Errorf("%s/%s in the repo would overwrite the bundled %s/%s: rename it (any other *.local.tf name is copied)", localTerraformDir, name, localTerraformDir, name)
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, localTerraformDir)
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(target, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// System32 bash on Windows is WSL's launcher: it runs the script inside WSL,
// where a C:/ path does not exist. findBash prefers Git Bash there.
var (
	lookPath = exec.LookPath
	goos     = runtime.GOOS
	getenv   = os.Getenv
	isFile   = func(p string) bool { info, err := os.Stat(p); return err == nil && !info.IsDir() }
)

// findBash returns the bash to run the scripts with. On Windows a bash in
// %SystemRoot%\System32 (WSL) is skipped for Git Bash (next to git on PATH,
// or under %ProgramFiles%\Git); with none found it is an error.
func findBash() (string, error) {
	bash, err := lookPath("bash")
	if err != nil {
		return "", fmt.Errorf("bash not found on PATH (the cloud scripts are bash scripts): %w", err)
	}
	if goos != "windows" || !isWSLBash(bash) {
		return bash, nil
	}
	var candidates []string
	if git, err := lookPath("git"); err == nil {
		root := filepath.Dir(filepath.Dir(git)) // <Git>\cmd\git.exe or <Git>\bin\git.exe
		candidates = append(candidates, filepath.Join(root, "bin", "bash.exe"), filepath.Join(root, "usr", "bin", "bash.exe"))
	}
	for _, env := range []string{"ProgramFiles", "ProgramW6432"} {
		if pf := getenv(env); pf != "" {
			candidates = append(candidates, filepath.Join(pf, "Git", "bin", "bash.exe"))
		}
	}
	for _, c := range candidates {
		if isFile(c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("the bash on PATH (%s) is WSL's, which cannot run the extracted scripts' C:/ paths; install Git for Windows (Git Bash) or put its bin folder first on PATH", bash)
}

// isWSLBash reports whether path is the WSL bash launcher in System32.
func isWSLBash(path string) bool {
	p := strings.ToLower(filepath.Clean(path))
	if root := getenv("SystemRoot"); root != "" && strings.HasPrefix(p, strings.ToLower(filepath.Join(root, "System32"))+string(filepath.Separator)) {
		return true
	}
	return strings.Contains(p, `\windows\system32\`)
}

// RunOptions is one `gh optivem cloud` run.
type RunOptions struct {
	// Command is setup, teardown, domains, view-all or teardown-all.
	Command string
	// RepoDir is the repo the script works on: its working directory and
	// CLOUD_REPO_ROOT.
	RepoDir string
	// Args are passed to the script unchanged.
	Args []string
	// Env is the script's environment (SystemEnv); nil: this process's.
	Env []string
	// Rewrites are applied while extracting (Rewrites).
	Rewrites [][2]string
	// Bash is the bash to run the script with; "" looks it up on PATH.
	Bash   string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Run extracts bundle to a fresh temp dir, runs the command's script from it
// with the repo as working directory and CLOUD_REPO_ROOT, and removes the
// temp dir. Terraform state is remote, so nothing in the temp dir has to
// outlive the run. The environment (SYSTEM_NAME, FLAVORS, ...) is passed on.
// A script that exits non-zero returns its *exec.ExitError.
func Run(bundle fs.FS, o RunOptions) error {
	script, ok := ScriptFor(o.Command)
	if !ok {
		return fmt.Errorf("unknown cloud command %q (want one of %s)", o.Command, strings.Join(Commands(), ", "))
	}
	if _, err := fs.Stat(bundle, script); err != nil {
		return fmt.Errorf("the bundled cloud setup files have no %s: %w", script, err)
	}
	bash := o.Bash
	if bash == "" {
		var err error
		if bash, err = findBash(); err != nil {
			return err
		}
	}
	repo, err := filepath.Abs(o.RepoDir)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "gh-optivem-cloud-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := Extract(bundle, tmp, o.Rewrites); err != nil {
		return fmt.Errorf("extract the cloud setup files: %w", err)
	}
	if script == "setup-gcp.sh" || script == "teardown-gcp.sh" {
		if err := CopyLocalTerraform(bundle, repo, tmp); err != nil {
			return err
		}
	}
	cmd := exec.Command(bash, append([]string{filepath.ToSlash(filepath.Join(tmp, script))}, o.Args...)...)
	cmd.Dir = repo
	env := o.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(slices.Clip(env), RepoRootEnv+"="+filepath.ToSlash(repo))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
	return cmd.Run()
}
