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
	"sort"
	"strings"
)

// RepoRootEnv is the variable the bundled scripts read the repo from: its
// cloud.yaml, local hooks (setup-gcp.local.sh, teardown-gcp.local.sh), the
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
	"setup":    "setup-gcp.sh",
	"teardown": "teardown-gcp.sh",
	"domains":  "setup-custom-domains.sh",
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

// shopReferenceFlavor is the flavor shop's cloud scripts name in their hints
// (the reference variant).
const shopReferenceFlavor = "multitier-java"

// Rewrites points the scripts' shop-specific hints at a scaffolded repo of
// arch and lang (multitier: the backend language): the flattened
// acceptance-stage.yml, and (multitier) the repo's Cloud Run service names.
// A scaffold keeps the callers' architecture / language inputs, so its
// services are still named <system>-<arch>-<lang>-<stack>-...; only the
// flavor segment changes. arch "" (no single-config repo, e.g. shop itself)
// means no rewrites.
func Rewrites(arch, lang string) [][2]string {
	if arch == "" {
		return nil
	}
	r := [][2]string{
		{shopReferenceFlavor + "-acceptance-stage.yml", "acceptance-stage.yml"},
	}
	if arch != archMultitier || lang == "" {
		return r
	}
	flavor := archMultitier + "-" + lang
	return append(r,
		[2]string{`SYSTEM="${SYSTEM:-$(gh variable get SYSTEM_NAME)}"`,
			`SYSTEM="${SYSTEM:-$(gh variable get SYSTEM_NAME)}"` + "\nPREFIX=\"" + flavor + "\"   # <architecture>-<language> of this repo's Cloud Run services"},
		[2]string{`"${SYSTEM}-` + shopReferenceFlavor + `-`, `"${SYSTEM}-${PREFIX}-`},
		[2]string{"of the reference variant\n# (" + shopReferenceFlavor + ")", "of this system"},
		[2]string{"one cloud acceptance run of " + shopReferenceFlavor, "one cloud acceptance run (acceptance-stage.yml)"},
	)
}

// Extract writes every bundled file except the bundle README into dir, with
// rewrites applied to the scripts (*.sh). Scripts are written executable,
// because setup-gcp.sh runs check-prereqs.sh and the terraform/ helpers
// directly.
func Extract(bundle fs.FS, dir string, rewrites [][2]string) error {
	return fs.WalkDir(bundle, ".", func(p string, d fs.DirEntry, err error) error {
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
			s := string(data)
			for _, r := range rewrites {
				s = strings.ReplaceAll(s, r[0], r[1])
			}
			data = []byte(s)
		}
		return os.WriteFile(target, data, mode)
	})
}

// RunOptions is one `gh optivem cloud` run.
type RunOptions struct {
	// Command is setup, teardown or domains.
	Command string
	// RepoDir is the repo the script works on: its working directory and
	// CLOUD_REPO_ROOT.
	RepoDir string
	// Args are passed to the script unchanged.
	Args []string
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
		if bash, err = exec.LookPath("bash"); err != nil {
			return fmt.Errorf("bash not found on PATH (the cloud scripts are bash scripts): %w", err)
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
	cmd := exec.Command(bash, append([]string{filepath.ToSlash(filepath.Join(tmp, script))}, o.Args...)...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), RepoRootEnv+"="+filepath.ToSlash(repo))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
	return cmd.Run()
}
