package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeVersion(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), versionFileName)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readVersion(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBumpVersionFile(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		major bool
		want  string
	}{
		{"minor", "1.6.110\n", false, "1.7.0\n"},
		{"major", "1.6.110\n", true, "2.0.0\n"},
		{"minor without newline", "0.9.3", false, "0.10.0\n"},
		{"major from zero", "0.0.1\n", true, "1.0.0\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeVersion(t, tc.in)
			if _, _, err := bumpVersionFile(path, tc.major); err != nil {
				t.Fatal(err)
			}
			if got := readVersion(t, path); got != tc.want {
				t.Errorf("VERSION = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBumpVersionFile_InvalidOrMissing(t *testing.T) {
	path := writeVersion(t, "v1.2\n")
	if _, _, err := bumpVersionFile(path, false); err == nil || !strings.Contains(err.Error(), "invalid version") {
		t.Errorf("want invalid version error, got %v", err)
	}
	if got := readVersion(t, path); got != "v1.2\n" {
		t.Errorf("an invalid VERSION must be left unchanged, got %q", got)
	}
	missing := filepath.Join(t.TempDir(), versionFileName)
	if _, _, err := bumpVersionFile(missing, false); err == nil || !strings.Contains(err.Error(), "no VERSION file") {
		t.Errorf("want missing file error, got %v", err)
	}
}

func TestSetVersionFile(t *testing.T) {
	path := writeVersion(t, "1.6.110\n")
	if _, err := setVersionFile(path, "3.0.4"); err != nil {
		t.Fatal(err)
	}
	if got := readVersion(t, path); got != "3.0.4\n" {
		t.Errorf("VERSION = %q, want 3.0.4", got)
	}
	for _, bad := range []string{"", "1.2", "v1.2.3", "1.2.3-rc.1", "01.2.3", "1.2.3.4", "a.b.c"} {
		if _, err := setVersionFile(path, bad); err == nil || !strings.Contains(err.Error(), "invalid version") {
			t.Errorf("set %q: want invalid version error, got %v", bad, err)
		}
	}
	if got := readVersion(t, path); got != "3.0.4\n" {
		t.Errorf("invalid input must leave VERSION unchanged, got %q", got)
	}
}

// runVersionCmd runs `version <args>` in dir (a fresh dir outside any git
// repo, so VERSION resolves to dir itself).
func runVersionCmd(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	t.Chdir(dir)
	cmd := newVersionCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestVersionCmd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, versionFileName)
	if err := os.WriteFile(path, []byte("1.6.110\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runVersionCmd(t, dir, "bump", "--minor"); err != nil || !strings.Contains(out, "1.6.110 -> 1.7.0") {
		t.Fatalf("bump --minor: %v, %q", err, out)
	}
	if _, err := runVersionCmd(t, dir, "bump", "--major"); err != nil || readVersion(t, path) != "2.0.0\n" {
		t.Fatalf("bump --major: %v, VERSION %q", err, readVersion(t, path))
	}
	if _, err := runVersionCmd(t, dir, "set", "2.1.0"); err != nil || readVersion(t, path) != "2.1.0\n" {
		t.Fatalf("set: %v, VERSION %q", err, readVersion(t, path))
	}
	for _, args := range [][]string{
		{"bump"},
		{"bump", "--minor", "--major"},
		{"bump", "--patch"},
		{"set", "2.2"},
		{"set"},
	} {
		if _, err := runVersionCmd(t, dir, args...); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
	if got := readVersion(t, path); got != "2.1.0\n" {
		t.Errorf("failed commands must leave VERSION unchanged, got %q", got)
	}
}

// The write goes through a temp file renamed over VERSION: no temp file is
// left behind and the mode is 0644.
func TestWriteVersionFileAtomic(t *testing.T) {
	path := writeVersion(t, "1.0.0\n")
	if err := writeVersionFile(path, semver{1, 1, 0}); err != nil {
		t.Fatal(err)
	}
	if got := readVersion(t, path); got != "1.1.0\n" {
		t.Errorf("VERSION = %q", got)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != versionFileName {
		t.Errorf("dir holds %v, want only VERSION", entries)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o644) {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
}
