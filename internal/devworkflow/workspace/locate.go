package workspace

import (
	"fmt"
	"os"
	"path/filepath"
)

// Locate returns the absolute path of the *.code-workspace file a command
// that edits the workspace itself (e.g. `gh optivem workspace add`) works on.
// It uses the same lookup as a bare --workspace:
//
//   - flagValue == <dir> (--workspace <dir>): the workspace file in that dir.
//   - otherwise $GH_OPTIVEM_WORKSPACE, then a walk-up from CWD.
//
// Unlike the walk-up inside Resolve, more than one *.code-workspace file in
// the found directory is an error: an edit must never pick a file by
// lexical order.
func Locate(flagValue string) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("workspace: getwd: %w", err)
	}
	return locateFile(flagValue, os.Getenv(EnvVar), cwd)
}

// locateFile is the testable core of Locate.
func locateFile(flagValue, envValue, cwd string) (string, error) {
	var dir string
	switch {
	case flagValue != "" && flagValue != FlagAll:
		dir = flagValue
	case envValue != "":
		dir = envValue
	default:
		found, err := walkUpForWorkspace(cwd)
		if err != nil || found == "" {
			return "", fmt.Errorf("workspace: no *.code-workspace file found by walking up from %s; set $%s to its directory or pass --workspace <dir>", cwd, EnvVar)
		}
		dir = filepath.Dir(found)
	}
	wsFile, err := findWorkspaceFile(dir)
	if err != nil {
		return "", fmt.Errorf("workspace: %s: %w", dir, err)
	}
	return wsFile, nil
}
