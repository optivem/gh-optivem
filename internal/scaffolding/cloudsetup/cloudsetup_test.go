package cloudsetup

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestFiles(t *testing.T) {
	want := []Entry{
		{Path: "setup-gcp.sh"},
		{Path: "teardown-gcp.sh"},
		{Path: "check-prereqs.sh"},
		{Path: "setup-custom-domains.sh", MultitierOnly: true},
		{Path: "terraform", Dir: true},
	}
	if got := Files(); !reflect.DeepEqual(got, want) {
		t.Errorf("Files() = %+v, want %+v", got, want)
	}
}

func TestFilesFor(t *testing.T) {
	if got := len(FilesFor("monolith")); got != 4 {
		t.Errorf("monolith entries = %d, want 4 (no custom domains)", got)
	}
	if got := len(FilesFor("multitier")); got != 5 {
		t.Errorf("multitier entries = %d, want 5", got)
	}
}

func TestScripts(t *testing.T) {
	want := []string{"setup-gcp.sh", "teardown-gcp.sh", "check-prereqs.sh", "setup-custom-domains.sh"}
	if got := Scripts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Scripts() = %q, want %q", got, want)
	}
}

func TestParse_CommentsAndQualifiers(t *testing.T) {
	got := parse("# c\n\n a.sh \nb/ multitier\n")
	want := []Entry{{Path: "a.sh"}, {Path: "b", Dir: true, MultitierOnly: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parse = %+v, want %+v", got, want)
	}
}

// TestBundleScript runs scripts/bundle-cloud-setup.sh against a fake shop
// checkout: it copies every listed file, leaves local Terraform state out,
// and fails when a listed file is missing.
func TestBundleScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the bundle script runs on the Linux release runner")
	}
	script, _ := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "bundle-cloud-setup.sh"))
	shop := t.TempDir()
	for _, p := range []string{
		"setup-gcp.sh", "teardown-gcp.sh", "check-prereqs.sh", "setup-custom-domains.sh",
		"terraform/main.tf", "terraform/neon.sh",
		"terraform/terraform.tfstate", "terraform/.terraform/x", "terraform/tfplan",
		"terraform/terraform.tfvars", "terraform/.build/k.zip", "other.txt",
	} {
		write(t, filepath.Join(shop, p))
	}
	out := t.TempDir()
	cmd := exec.Command(bash, script, "--from", shop, "--out", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bundle script: %v\n%s", err, b)
	}
	for _, p := range []string{"setup-gcp.sh", "teardown-gcp.sh", "check-prereqs.sh", "setup-custom-domains.sh", "terraform/main.tf", "terraform/neon.sh"} {
		if _, err := os.Stat(filepath.Join(out, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	for _, p := range []string{"other.txt", "terraform/terraform.tfstate", "terraform/.terraform", "terraform/tfplan", "terraform/terraform.tfvars", "terraform/.build"} {
		if _, err := os.Stat(filepath.Join(out, p)); err == nil {
			t.Errorf("unexpected %s", p)
		}
	}

	os.Remove(filepath.Join(shop, "teardown-gcp.sh"))
	cmd = exec.Command(bash, script, "--from", shop, "--out", t.TempDir())
	if b, err := cmd.CombinedOutput(); err == nil {
		t.Errorf("bundle script passed with teardown-gcp.sh missing:\n%s", b)
	}
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
