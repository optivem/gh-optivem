package cloudsetup

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFiles(t *testing.T) {
	want := []Entry{
		{Path: "setup-gcp.sh"},
		{Path: "teardown-gcp.sh"},
		{Path: "view-everything.sh"},
		{Path: "teardown-everything.sh"},
		{Path: "check-prereqs.sh"},
		{Path: "setup-custom-domains.sh", MultitierOnly: true},
		{Path: "terraform", Dir: true},
	}
	if got := Files(); !reflect.DeepEqual(got, want) {
		t.Errorf("Files() = %+v, want %+v", got, want)
	}
}

func TestFilesFor(t *testing.T) {
	if got := len(FilesFor("monolith")); got != 6 {
		t.Errorf("monolith entries = %d, want 6 (no custom domains)", got)
	}
	if got := len(FilesFor("multitier")); got != 7 {
		t.Errorf("multitier entries = %d, want 7", got)
	}
}

func TestScripts(t *testing.T) {
	want := []string{"setup-gcp.sh", "teardown-gcp.sh", "view-everything.sh", "teardown-everything.sh", "check-prereqs.sh", "setup-custom-domains.sh"}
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

// TestBundle_HoldsEveryListedFile: every entry in files.txt is committed under
// bundle/ and embedded, so a plain go build ships the cloud setup files.
func TestBundle_HoldsEveryListedFile(t *testing.T) {
	bundle, ok := Bundle()
	if !ok {
		t.Fatal("Bundle() holds no setup files")
	}
	for _, e := range Files() {
		info, err := fs.Stat(bundle, e.Path)
		if err != nil {
			t.Errorf("bundle is missing %s: %v", e.Path, err)
			continue
		}
		if info.IsDir() != e.Dir {
			t.Errorf("%s: dir = %v, want %v", e.Path, info.IsDir(), e.Dir)
		}
	}
}

// TestBundle_ScriptsParse: every bundled script is valid bash.
func TestBundle_ScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	bundle, _ := Bundle()
	dir := t.TempDir()
	if err := Extract(bundle, dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range Scripts() {
		if out, err := exec.Command(bash, "-n", filepath.ToSlash(filepath.Join(dir, s))).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n%s", s, err, out)
		}
	}
}

// TestViewEverything_ListsGCPAndNeon runs view-everything.sh against fake
// gcloud and neonctl on PATH and checks every project is listed.
func TestViewEverything_ListsGCPAndNeon(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	fakes := t.TempDir()
	writeFake(t, fakes, "gcloud", `case "$*" in
  "auth list"*) echo me@example.com ;;
  "projects list --filter=lifecycleState:ACTIVE"*) echo proj-a; echo proj-b ;;
  "projects list --filter=lifecycleState:DELETE_REQUESTED"*) echo "old-proj  Old" ;;
  "services list"*) : ;;
esac`)
	writeFake(t, fakes, "neonctl", `case "$1 $2" in
  "me "*) echo '{"email":"me@example.com"}' ;;
  "orgs list") echo '[{"id":"org-1"}]' ;;
  "projects list") echo '[{"id":"neon-1","name":"shopdb","region_id":"aws-eu"}]' ;;
  "branches list") echo '[{"id":"br-1","name":"main"}]' ;;
  "databases list") echo '[{"name":"app","owner_name":"owner"}]' ;;
esac`)
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out bytes.Buffer
	err = Run(mustBundle(t), RunOptions{Command: "view-all", RepoDir: t.TempDir(), Bash: bash, Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatalf("view-all: %v\n%s", err, out.String())
	}
	for _, want := range []string{"--- proj-a ---", "--- proj-b ---", "old-proj", "--- shopdb (neon-1, aws-eu", "app  (owner: owner)", "Nothing was changed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func mustBundle(t *testing.T) fs.FS {
	t.Helper()
	b, ok := Bundle()
	if !ok {
		t.Fatal("no bundle")
	}
	return b
}

// writeFake writes an executable fake command script into dir.
func writeFake(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// runTeardownAll runs teardown-everything.sh against fake gcloud and neonctl
// that log every call to a file, so no real account is ever touched. It
// returns the output and the logged calls.
// teardownAllFailing is the same run with one listing command failing.
func teardownAllFailing(t *testing.T, fail string) (string, string, error) {
	t.Helper()
	t.Setenv("FAKE_FAIL", fail)
	return runTeardownAll(t, "delete everything\n", "--execute")
}

func runTeardownAll(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	fakes := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("FAKE_CALLS", filepath.ToSlash(calls))
	t.Setenv("ASK_TTY", filepath.ToSlash(filepath.Join(fakes, "no-tty")))
	writeFake(t, fakes, "gcloud", `echo "gcloud $*" >> "$FAKE_CALLS"
[[ "$FAKE_FAIL" == "gcloud projects list" && "$*" == "projects list"* ]] && exit 1
case "$*" in
  "auth list"*) echo me@example.com ;;
  "projects list"*"--format=value(projectId)"*) echo proj-a; echo proj-b ;;
  "projects list"*) echo "proj-a  A"; echo "proj-b  B" ;;
esac`)
	writeFake(t, fakes, "neonctl", `echo "neonctl $*" >> "$FAKE_CALLS"
[[ "$FAKE_FAIL" == "neonctl $1 $2" ]] && exit 1
case "$1 $2" in
  "me "*) echo '{"email":"me@example.com"}' ;;
  "orgs list") echo '[{"id":"org-1"}]' ;;
  "projects list") echo '[{"id":"neon-1","name":"shopdb","region_id":"aws-eu"}]' ;;
esac`)
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out bytes.Buffer
	runErr := Run(mustBundle(t), RunOptions{Command: "teardown-all", RepoDir: t.TempDir(), Args: args, Bash: bash,
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &out})
	logged, _ := os.ReadFile(calls)
	return out.String(), string(logged), runErr
}

// teardownAll is runTeardownAll for a run that must succeed.
func teardownAll(t *testing.T, stdin string, args ...string) (string, string) {
	t.Helper()
	out, calls, err := runTeardownAll(t, stdin, args...)
	if err != nil {
		t.Fatalf("teardown-all: %v\n%s", err, out)
	}
	return out, calls
}

func TestTeardownAll_DryRunDeletesNothing(t *testing.T) {
	out, calls := teardownAll(t, "delete everything\n")
	for _, want := range []string{"DRY RUN", "proj-a", "proj-b", "neon-1  shopdb", "DRY RUN complete"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(calls, "delete") {
		t.Errorf("dry run called a delete:\n%s", calls)
	}
}

func TestTeardownAll_ExecuteNeedsTypedConfirmation(t *testing.T) {
	out, calls := teardownAll(t, "yes\n", "--execute")
	if !strings.Contains(out, "Aborted.") {
		t.Errorf("wrong answer did not abort:\n%s", out)
	}
	if strings.Contains(calls, "delete") {
		t.Errorf("an unconfirmed run called a delete:\n%s", calls)
	}
}

func TestTeardownAll_ExecuteDeletesEveryProject(t *testing.T) {
	out, calls := teardownAll(t, "delete everything\n", "--execute")
	for _, want := range []string{"neonctl projects delete neon-1", "gcloud projects delete proj-a --quiet", "gcloud projects delete proj-b --quiet"} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls lack %q:\n%s", want, calls)
		}
	}
	if !strings.Contains(out, "Teardown Complete!") {
		t.Errorf("no completion line:\n%s", out)
	}
}

func TestTeardownAll_FailsLoudlyWhenAListingFails(t *testing.T) {
	for fail, want := range map[string]string{
		"gcloud projects list":  "Could not list the GCP projects",
		"neonctl orgs list":     "Could not list the Neon organizations",
		"neonctl projects list": "Could not list the Neon projects",
	} {
		out, calls, err := teardownAllFailing(t, fail)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Errorf("%s fails: want exit 1, got %v\n%s", fail, err, out)
		}
		if !strings.Contains(out, want) {
			t.Errorf("%s fails: output lacks %q:\n%s", fail, want, out)
		}
		if strings.Contains(out, "Nothing to delete") || strings.Contains(out, "to delete:") {
			t.Errorf("%s fails: a preview or 'nothing to delete' was printed:\n%s", fail, out)
		}
		if strings.Contains(calls, "delete") {
			t.Errorf("%s fails: a delete was called:\n%s", fail, calls)
		}
	}
}
