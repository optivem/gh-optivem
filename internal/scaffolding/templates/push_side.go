package templates

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// PushSideWorkflowFile is the workflow `gh optivem init` writes into every
// scaffolded repo (optivem/gh-optivem#292, #397): on each push to trunk it
// fails a story's test-side push that changes files outside the test side
// (use cases aside), and its code-side push that changes a test-side file
// other than by deleting its story's disable annotation lines. It hard-codes
// no path: `gh optivem push check-side` reads them from the repo's
// gh-optivem.yaml.
const PushSideWorkflowFile = "push-side.yml"

//go:embed push-side.yml
var pushSideWorkflow []byte

// WritePushSideWorkflow writes the push side workflow into repoDir's
// .github/workflows, creating the folder when missing.
func WritePushSideWorkflow(repoDir string) error {
	dir := workflowDir(repoDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, PushSideWorkflowFile), pushSideWorkflow, 0o644)
}

// LegacyPRSideWorkflowFile is the workflow repos scaffolded before
// optivem/gh-optivem#397 carry: it calls the removed `gh optivem pr
// check-side`, so their PR checks go red. MigratePushSideWorkflow swaps it for
// PushSideWorkflowFile (optivem/gh-optivem#402).
const LegacyPRSideWorkflowFile = "pr-side.yml"

// HasLegacyPRSideWorkflow reports whether repoDir still carries the old
// pr-side.yml. A read error other than "not there" is returned, never read as
// "no".
func HasLegacyPRSideWorkflow(repoDir string) (bool, error) {
	_, err := os.Stat(filepath.Join(workflowDir(repoDir), LegacyPRSideWorkflowFile))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// PushSideMigration is what MigratePushSideWorkflow changed: Wrote is set
// when it wrote push-side.yml, Removed when it deleted pr-side.yml. Neither
// set means the repo was already migrated.
type PushSideMigration struct {
	Wrote   bool
	Removed bool
}

// MigratePushSideWorkflow moves repoDir from the old pr-side.yml to the
// push-side.yml the scaffolder writes today (optivem/gh-optivem#402): it
// writes push-side.yml when missing and deletes pr-side.yml. Run again, it
// changes nothing. A push-side.yml that differs from the template (line
// endings aside) is a local edit and is never overwritten: with pr-side.yml
// still there that is an error and nothing is changed; with pr-side.yml
// already gone the repo counts as migrated.
func MigratePushSideWorkflow(repoDir string) (PushSideMigration, error) {
	var res PushSideMigration
	dir := workflowDir(repoDir)
	oldPath := filepath.Join(dir, LegacyPRSideWorkflowFile)
	newPath := filepath.Join(dir, PushSideWorkflowFile)
	hasOld, err := HasLegacyPRSideWorkflow(repoDir)
	if err != nil {
		return res, err
	}
	cur, err := os.ReadFile(newPath)
	hasNew := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, err
	}
	if hasNew && !sameText(cur, pushSideWorkflow) {
		if hasOld {
			return res, fmt.Errorf("%s is edited locally (it differs from the template), so it is not overwritten and nothing was changed: delete %s yourself once your %s is right, or delete %s to get the template, then run this again", newPath, oldPath, PushSideWorkflowFile, PushSideWorkflowFile)
		}
		return res, nil
	}
	if !hasNew {
		if err := WritePushSideWorkflow(repoDir); err != nil {
			return res, err
		}
		res.Wrote = true
	}
	if hasOld {
		if err := os.Remove(oldPath); err != nil {
			return res, fmt.Errorf("remove %s: %w", oldPath, err)
		}
		res.Removed = true
	}
	return res, nil
}

// sameText compares two files' text, line endings aside (a Windows checkout
// with core.autocrlf writes CRLF).
func sameText(a, b []byte) bool {
	return bytes.Equal(bytes.ReplaceAll(a, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
}
