// jdk_search.go finds an installed JDK of the required major version when the
// default java is missing or another version, so `environment verify` and
// `environment setup` point at it instead of installing a second copy.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// jdkFolder is one folder whose subfolders are JDK installs: path below base,
// which is HOME, ROOT (the file system root) or an environment variable.
// prefix, when set, limits the subfolders to the ones named so.
type jdkFolder struct{ base, path, prefix string }

const (
	baseHome = "HOME"
	baseRoot = "ROOT"
	// macJavaHome is where a macOS JDK bundle keeps its home.
	macJavaHome = "Contents/Home"
	jvmsDir     = "Library/Java/JavaVirtualMachines"
)

// jdkFolders lists the search folders per OS ("" is every OS).
var jdkFolders = map[string][]jdkFolder{
	// Where IntelliJ puts the JDKs it downloads.
	"": {{base: baseHome, path: ".jdks"}},
	"windows": {
		{base: "ProgramFiles", path: "Eclipse Adoptium"},
		{base: "ProgramFiles", path: "Java"},
		// The folder also holds Microsoft's other products.
		{base: "ProgramFiles", path: "Microsoft", prefix: "jdk"},
		{base: "ProgramFiles", path: "Amazon Corretto"},
		{base: "ProgramFiles", path: "Zulu"},
		{base: "ProgramFiles", path: "BellSoft"},
		{base: "ProgramFiles", path: "Semeru"},
		{base: "ProgramFiles", path: "SapMachine", prefix: "JDK"},
		// A per-user Temurin install.
		{base: "LOCALAPPDATA", path: "Programs/Eclipse Adoptium"},
	},
	"darwin": {{base: baseRoot, path: jvmsDir}, {base: baseHome, path: jvmsDir}},
	"linux": {
		{base: baseRoot, path: "usr/lib/jvm"},
		{base: baseRoot, path: "usr/lib64/jvm"},
		{base: baseRoot, path: "usr/java"},
	},
}

// jdkSearch carries the seams of the search, so tests run it on temp folders.
type jdkSearch struct {
	goos    string
	root    string // what ROOT stands for
	getenv  func(string) string
	home    func() (string, error)
	readDir func(string) ([]os.DirEntry, error)
	run     func(name string, args ...string) (string, error)
}

func newJDKSearch() jdkSearch {
	return jdkSearch{
		goos: runtime.GOOS, root: "/", getenv: os.Getenv, home: os.UserHomeDir,
		readDir: os.ReadDir, run: execRun,
	}
}

// findJDK searches this machine; a variable so no test reads the real one.
var findJDK = func(major int) jdkResult { return newJDKSearch().find(major) }

// jdkResult is what one search found.
type jdkResult struct {
	goos string
	// home and version are the newest matching JDK; "" when there is none.
	home, version string
	// matches counts the matching JDKs.
	matches int
	// problems names what could not be read or told, so that a search that saw
	// less than it should is never read as "no JDK".
	problems []string
}

// find returns the newest JDK of major version major in the search folders.
func (s jdkSearch) find(major int) jdkResult {
	res := jdkResult{goos: s.goos}
	var seen []os.FileInfo
	for _, f := range append(slices.Clone(jdkFolders[""]), jdkFolders[s.goos]...) {
		var base string
		switch f.base {
		case baseHome:
			home, err := s.home()
			if err != nil {
				res.problems = append(res.problems, fmt.Sprintf("could not search %s for JDKs: no home folder: %v", f.path, err))
				continue
			}
			base = home
		case baseRoot:
			base = s.root
		default:
			base = s.getenv(f.base)
		}
		if base == "" {
			continue // this machine has no such folder
		}
		dir := filepath.Join(base, filepath.FromSlash(f.path))
		entries, err := s.readDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			res.problems = append(res.problems, fmt.Sprintf("could not read %s while looking for a JDK: %v", dir, err))
			continue
		}
		for _, e := range entries {
			if !strings.HasPrefix(strings.ToLower(e.Name()), strings.ToLower(f.prefix)) {
				continue
			}
			home, info, err := s.jdkHome(filepath.Join(dir, e.Name()))
			if err != nil {
				res.problems = append(res.problems, fmt.Sprintf("could not read %s while looking for a JDK: %v", filepath.Join(dir, e.Name()), err))
				continue
			}
			// Not a JDK, or one already seen through a link.
			if info == nil || slices.ContainsFunc(seen, func(o os.FileInfo) bool { return os.SameFile(o, info) }) {
				continue
			}
			seen = append(seen, info)
			version, err := s.jdkVersion(home)
			if err != nil {
				res.problems = append(res.problems, fmt.Sprintf("could not tell the Java version of %s: %v", home, err))
				continue
			}
			if majorOf(version) != major {
				continue
			}
			res.matches++
			if res.home == "" || newerVersion(version, res.version) {
				res.home, res.version = home, version
			}
		}
	}
	return res
}

// executable is the file name of a JDK's tool.
func (s jdkSearch) executable(home, tool string) string {
	if s.goos == "windows" {
		tool += ".exe"
	}
	return filepath.Join(home, "bin", tool)
}

// jdkHome returns the JDK home at dir and its file info; a nil info when dir
// holds no JDK (no javac: a JRE, or any other folder).
func (s jdkSearch) jdkHome(dir string) (string, os.FileInfo, error) {
	for _, home := range []string{filepath.Join(dir, filepath.FromSlash(macJavaHome)), dir} {
		_, err := os.Stat(s.executable(home, "javac"))
		// A plain file among the folders has no bin below it.
		if errors.Is(err, fs.ErrNotExist) || isNotDirectory(dir) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		info, err := os.Stat(home)
		if err != nil {
			return "", nil, err
		}
		return home, info, nil
	}
	return "", nil, nil
}

func isNotDirectory(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

var releaseVersionRegex = regexp.MustCompile(`(?m)^JAVA_VERSION="([^"]+)"`)

var javaVersionRegex = regexp.MustCompile(`version "([^"]+)"`)

// jdkVersion reads the version from the JDK's release file, else asks its java.
func (s jdkSearch) jdkVersion(home string) (string, error) {
	release, err := os.ReadFile(filepath.Join(home, "release"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if m := releaseVersionRegex.FindStringSubmatch(string(release)); m != nil && majorOf(m[1]) > 0 {
		return m[1], nil
	}
	java := s.executable(home, "java")
	out, err := s.run(java, "-version")
	if err != nil {
		return "", fmt.Errorf("'%s -version' failed: %w: %s", java, err, strings.TrimSpace(out))
	}
	if m := javaVersionRegex.FindStringSubmatch(out); m != nil && majorOf(m[1]) > 0 {
		return m[1], nil
	}
	return "", fmt.Errorf("no version in its release file or in what 'java -version' printed: %q", strings.TrimSpace(out))
}

// versionNumbers splits "25.0.1" or "1.8.0_402" into its numbers.
func versionNumbers(v string) []int {
	var out []int
	for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r < '0' || r > '9' }) {
		n, err := strconv.Atoi(part)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	return out
}

// majorOf is the major version of v (8 for "1.8.0_402"), 0 when v has none.
func majorOf(v string) int {
	n := versionNumbers(v)
	switch {
	case len(n) == 0:
		return 0
	case n[0] == 1 && len(n) > 1:
		return n[1]
	}
	return n[0]
}

func newerVersion(a, b string) bool { return slices.Compare(versionNumbers(a), versionNumbers(b)) > 0 }

// found says which JDK was found.
func (r jdkResult) found(major int) string {
	s := fmt.Sprintf("JDK %d is already installed: %s (version %s", major, r.home, r.version)
	if r.matches > 1 {
		s += fmt.Sprintf(", the newest of %d matching", r.matches)
	}
	return s + ")."
}

// exportLines are the bash lines that use the found JDK in one terminal.
func (r jdkResult) exportLines() []string {
	return []string{
		fmt.Sprintf(`export JAVA_HOME="%s"`, bashPath(r.goos, r.home)),
		`export PATH="$JAVA_HOME/bin:$PATH"`,
	}
}

// bashPath is p as bash takes it between double quotes: Git Bash form
// (/c/Users/...) on Windows.
func bashPath(goos, p string) string {
	if goos == "windows" {
		p = strings.ReplaceAll(p, `\`, "/")
		if len(p) > 1 && p[1] == ':' {
			p = path.Join("/", strings.ToLower(p[:1]), p[2:])
		}
	}
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(p)
}

// hint replaces the install line of a failed java check when a JDK was found,
// and adds what the search could not read.
func (r jdkResult) hint(major int, install string) string {
	lines := []string{install}
	if r.home != "" {
		lines = append([]string{r.found(major) + " Use it instead of installing one; in bash (Git Bash on Windows):"}, r.exportLines()...)
	}
	return strings.Join(append(lines, r.problems...), "\n    ")
}
