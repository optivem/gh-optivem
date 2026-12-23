package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// No test reads this machine's Java setup: whatever goes through findJDK finds
// nothing unless a test says so.
func init() { findJDK = func(int) jdkResult { return jdkResult{} } }

// testSearch searches only folders below root: home, Program Files and the
// file system root.
func testSearch(root string) jdkSearch {
	return jdkSearch{
		goos: "windows", root: root,
		getenv: func(name string) string {
			if name == "ProgramFiles" {
				return filepath.Join(root, "Program Files")
			}
			return ""
		},
		home:    func() (string, error) { return filepath.Join(root, "home"), nil },
		readDir: os.ReadDir,
		run:     func(string, ...string) (string, error) { return "", errors.New("exit status 1") },
	}
}

// fakeJDK makes a JDK folder; release "" writes no release file.
func fakeJDK(t *testing.T, dir, release string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{filepath.Join("bin", "javac.exe"), filepath.Join("bin", "java.exe")}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if release != "" {
		content := fmt.Sprintf("IMPLEMENTOR=\"made up\"\nJAVA_VERSION=\"%s\"\n", release)
		if err := os.WriteFile(filepath.Join(dir, "release"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJDKSearch_OneMatchAmongSeveral(t *testing.T) {
	root := t.TempDir()
	jdks := filepath.Join(root, "home", ".jdks")
	fakeJDK(t, filepath.Join(jdks, "temurin-21"), "21.0.2")
	fakeJDK(t, filepath.Join(jdks, "temurin-25"), "25.0.1")
	fakeJDK(t, filepath.Join(root, "Program Files", "Java", "jdk1.8"), "1.8.0_402")
	res := testSearch(root).find(25)
	if res.home != filepath.Join(jdks, "temurin-25") || res.matches != 1 || len(res.problems) != 0 {
		t.Errorf("got %+v", res)
	}
	if strings.Contains(res.found(25), "newest") {
		t.Errorf("one match: %s", res.found(25))
	}
	if old := testSearch(root).find(8); old.matches != 1 {
		t.Errorf("1.8 is Java 8: %+v", old)
	}
}

func TestJDKSearch_NewestOfSeveralMatches(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "Program Files", "Eclipse Adoptium", "jdk-25.0.10")
	fakeJDK(t, want, "25.0.10")
	fakeJDK(t, filepath.Join(root, "home", ".jdks", "temurin-25.0.9"), "25.0.9")
	res := testSearch(root).find(25)
	if res.home != want || res.matches != 2 || !strings.Contains(res.found(25), "the newest of 2 matching") {
		t.Errorf("got %+v", res)
	}
}

func TestJDKSearch_NoMatch(t *testing.T) {
	root := t.TempDir()
	// Every folder but ~/.jdks is missing, which is no problem to report.
	fakeJDK(t, filepath.Join(root, "home", ".jdks", "temurin-21"), "21")
	// A JRE (no javac), a plain file and another Microsoft product are no JDKs.
	for _, dir := range []string{"Java/jre1.8/bin", "Microsoft/Edge/bin"} {
		if err := os.MkdirAll(filepath.Join(root, "Program Files", filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "home", ".jdks", "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := testSearch(root).find(25)
	if res.home != "" || len(res.problems) != 0 || res.hint(25, "install it") != "install it" {
		t.Errorf("got %+v", res)
	}
}

func TestJDKSearch_UnreadableFolderAndUnknownVersionAreNamed(t *testing.T) {
	root := t.TempDir()
	unknown := filepath.Join(root, "home", ".jdks", "mystery")
	fakeJDK(t, unknown, "")
	denied := filepath.Join(root, "Program Files", "Java")
	s := testSearch(root)
	s.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == denied {
			return nil, fs.ErrPermission
		}
		return os.ReadDir(dir)
	}
	res := s.find(25)
	wantAll(t, res.hint(25, "install it"), "install it", "could not read "+denied, "permission denied", "could not tell the Java version of "+unknown)
}

func TestJDKSearch_AsksJavaWithoutAReleaseFile(t *testing.T) {
	root := t.TempDir()
	fakeJDK(t, filepath.Join(root, "home", ".jdks", "old"), "")
	s := testSearch(root)
	s.run = func(string, ...string) (string, error) { return `openjdk version "25.0.3" 2026-04-21`, nil }
	if res := s.find(25); res.version != "25.0.3" {
		t.Errorf("got %+v", res)
	}
}

func TestBashPath(t *testing.T) {
	cases := []struct{ goos, in, want string }{
		{"windows", `C:\Program Files\Java\jdk-25`, "/c/Program Files/Java/jdk-25"},
		{"windows", `D:\a$b\jdk`, `/d/a\$b/jdk`},
		{"linux", "/usr/lib/jvm/java-25", "/usr/lib/jvm/java-25"},
	}
	for _, c := range cases {
		if got := bashPath(c.goos, c.in); got != c.want {
			t.Errorf("bashPath(%s, %s) = %s, want %s", c.goos, c.in, got, c.want)
		}
	}
}

// foundJDK makes findJDK report a JDK under Program Files for one test.
func foundJDK(t *testing.T) func(int) jdkResult {
	t.Helper()
	prev := findJDK
	t.Cleanup(func() { findJDK = prev })
	findJDK = func(int) jdkResult {
		return jdkResult{goos: "windows", home: `C:\Program Files\Java\jdk-25`, version: "25.0.1", matches: 1}
	}
	return findJDK
}

const javaHomeLine = `export JAVA_HOME="/c/Program Files/Java/jdk-25"`

func TestVerifyVersion_PointsAtTheInstalledJDK(t *testing.T) {
	foundJDK(t)
	cases := []struct{ name, stub, want string }{
		{"no java on PATH", "", "java not found on PATH"},
		{"another version", `echo 'openjdk version "21.0.2"'`, "found version 21, need 25"},
		// macOS has a java on PATH that only fails when no JDK is registered.
		{"a java that does not run", "echo Unable to locate a Java Runtime.\nexit 1", "Unable to locate a Java Runtime"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := mkPathDir(t)
			if c.stub != "" {
				writeStub(t, dir, "java", c.stub)
			}
			err := toolchainsFor([]string{projectconfig.LangJava})[0].verifyVersion(testTemplateManifest(t))
			if err == nil {
				t.Fatal("the check still fails")
			}
			wantAll(t, err.Error(), c.want, javaHomeLine, `export PATH="$JAVA_HOME/bin:$PATH"`)
			if strings.Contains(err.Error(), "Download:") || strings.Contains(err.Error(), "winget") {
				t.Errorf("still says to install:\n%s", err)
			}
		})
	}
}

func TestSetup_InstallsNoSecondJDK(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		var said strings.Builder
		var calls []string
		r := &installer{
			goos:     goos,
			lookPath: func(f string) (string, error) { return f, nil },
			run: func(name string, args ...string) (string, error) {
				calls = append(calls, name)
				return `openjdk version "21.0.2"`, nil
			},
			refreshPath: func() error { return nil },
			say:         func(format string, args ...any) { fmt.Fprintf(&said, format+"\n", args...) },
			findJDK:     foundJDK(t),
		}
		tool := installTool{label: "Java JDK 25", probe: []string{"java", "-version"}, kind: installWinget,
			searchInstalled: true, version: &versionCheck{tool: "java", cmd: []string{"java", "-version"}, regex: toolchains[2].versionRegex, want: 25}}
		outcome, err := r.ensure(tool)
		if err != nil || outcome != outcomeElsewhere || len(r.elsewhere) != 1 {
			t.Fatalf("%s: outcome = %v, err = %v", goos, outcome, err)
		}
		for _, c := range calls {
			if c != "java" {
				t.Errorf("%s: ran %s; nothing may be installed or changed", goos, c)
			}
		}
		wantAll(t, said.String(), javaHomeLine, "nothing was installed")
	}
}

func TestJDKFolders_EveryOSSearchesDotJdks(t *testing.T) {
	if len(jdkFolders[""]) != 1 || jdkFolders[""][0].path != ".jdks" || len(jdkFolders[runtime.GOOS]) == 0 {
		t.Errorf("search folders: %+v", jdkFolders)
	}
}
