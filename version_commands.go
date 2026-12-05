// version_commands.go wires `gh optivem version`, which edits the root VERSION
// file of the current repository for minor and major releases. Patch bumps
// stay with the release workflow (bump-patch-version.yml). The command only
// rewrites VERSION: committing and pushing it is a separate step
// (`gh optivem commit`).
//
// `gh optivem --version` (the root flag) still prints the version of
// gh-optivem itself; the `version` noun operates on the project's VERSION
// file, so the two don't overlap.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// versionFileName is the file the version commands rewrite, at the root of
// the current git repository.
const versionFileName = "VERSION"

// semverPattern is a plain X.Y.Z version: three non-negative integers without
// leading zeros, no "v" prefix and no pre-release or build suffix, the shape
// the release workflow reads from VERSION.
var semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type semver struct{ major, minor, patch int }

func (v semver) String() string { return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch) }

// parseSemver parses a plain X.Y.Z version (surrounding whitespace allowed).
func parseSemver(s string) (semver, error) {
	m := semverPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return semver{}, fmt.Errorf("invalid version %q: want X.Y.Z, e.g. 1.2.0 (digits only, no \"v\" prefix or suffix)", strings.TrimSpace(s))
	}
	var parts [3]int
	for i := range parts {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return semver{}, fmt.Errorf("invalid version %q: %w", strings.TrimSpace(s), err)
		}
		parts[i] = n
	}
	return semver{parts[0], parts[1], parts[2]}, nil
}

// bumpSemver returns the next minor (X.Y+1.0) or major (X+1.0.0) version.
func bumpSemver(v semver, major bool) semver {
	if major {
		return semver{major: v.major + 1}
	}
	return semver{major: v.major, minor: v.minor + 1}
}

// versionFilePath returns the VERSION file at the root of the git repository
// containing dir, or in dir itself when dir is not inside a git repository.
func versionFilePath(dir string) string {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	if out, err := cmd.Output(); err == nil {
		if root := strings.TrimSpace(string(out)); root != "" {
			return filepath.Join(root, versionFileName)
		}
	}
	return filepath.Join(dir, versionFileName)
}

// readVersionFile reads and parses the VERSION file at path.
func readVersionFile(path string) (semver, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return semver{}, fmt.Errorf("no %s file at %s", versionFileName, path)
	}
	if err != nil {
		return semver{}, err
	}
	v, err := parseSemver(string(data))
	if err != nil {
		return semver{}, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// writeVersionFile writes v to path with a trailing newline, atomically: it
// writes a temp file in the same directory and renames it over path, so an
// interrupted write never leaves a truncated VERSION.
func writeVersionFile(path string, v semver) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+versionFileName+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	if _, err := tmp.WriteString(v.String() + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// bumpVersionFile bumps the version in the VERSION file at path and returns
// the old and new versions.
func bumpVersionFile(path string, major bool) (semver, semver, error) {
	old, err := readVersionFile(path)
	if err != nil {
		return semver{}, semver{}, err
	}
	next := bumpSemver(old, major)
	if err := writeVersionFile(path, next); err != nil {
		return semver{}, semver{}, err
	}
	return old, next, nil
}

// setVersionFile writes the given version to the VERSION file at path. The
// file need not exist yet.
func setVersionFile(path, version string) (semver, error) {
	v, err := parseSemver(version)
	if err != nil {
		return semver{}, err
	}
	return v, writeVersionFile(path, v)
}

func newVersionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Set or bump the project's VERSION file (minor/major releases)",
		Long: `Edit the VERSION file at the root of the current git repository.

Patch bumps stay with the release workflow; use these commands to move to a
new minor or major version line. They only rewrite VERSION: commit and push
it yourself (e.g. with 'gh optivem commit').

To print the version of gh-optivem itself, use 'gh optivem --version'.`,
	}
	cmd.AddCommand(newVersionBumpCmd(), newVersionSetCmd())
	return cmd
}

func newVersionBumpCmd() *cobra.Command {
	var minor, major bool
	cmd := &cobra.Command{
		Use:   "bump --minor|--major",
		Short: "Bump VERSION to the next minor (X.Y+1.0) or major (X+1.0.0) version",
		Example: `  gh optivem version bump --minor   # 1.6.110 -> 1.7.0
  gh optivem version bump --major   # 1.6.110 -> 2.0.0`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if minor == major {
				return errors.New("pass exactly one of --minor or --major (patch bumps are done by the release workflow)")
			}
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			path := versionFilePath(wd)
			old, next, err := bumpVersionFile(path, major)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s -> %s\n", path, old, next)
			return nil
		},
	}
	cmd.Flags().BoolVar(&minor, "minor", false, "Bump the minor version: X.Y.Z -> X.Y+1.0")
	cmd.Flags().BoolVar(&major, "major", false, "Bump the major version: X.Y.Z -> X+1.0.0")
	cmd.MarkFlagsMutuallyExclusive("minor", "major")
	return cmd
}

func newVersionSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "set X.Y.Z",
		Short:   "Write the given X.Y.Z version to VERSION",
		Example: `  gh optivem version set 1.7.0`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			path := versionFilePath(wd)
			v, err := setVersionFile(path, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", path, v)
			return nil
		},
	}
}
