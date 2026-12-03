// Package files provides file manipulation helpers: replace, rename, walk.
package files

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// binaryExts lists file extensions that should never be treated as text.
var binaryExts = map[string]bool{
	// Images
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".ico": true,
	".svg": true, ".webp": true, ".bmp": true, ".tiff": true,
	// Fonts
	".woff": true, ".woff2": true, ".ttf": true, ".eot": true, ".otf": true,
	// Archives / compiled
	".zip": true, ".tar": true, ".gz": true, ".jar": true, ".war": true,
	".dll": true, ".exe": true, ".so": true, ".dylib": true, ".class": true,
	".wasm": true, ".pyc": true, ".pdb": true,
	// Media
	".mp3": true, ".mp4": true, ".wav": true, ".avi": true, ".mov": true,
	// Lock files / generated
	".lock": true,
	// Documents
	".pdf": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true,
}

// IsBinaryFile returns true if the file has a known binary extension.
func IsBinaryFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return binaryExts[ext]
}

// IsGitDir returns true if the path contains a .git component.
func IsGitDir(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

// ReplaceInFile replaces all occurrences of old with replacement in a file.
func ReplaceInFile(path, old, replacement string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	content := string(data)
	if !strings.Contains(content, old) {
		return false
	}
	result := strings.ReplaceAll(content, old, replacement)
	os.WriteFile(path, []byte(result), 0644)
	return true
}

// ReplaceInTree replaces in files under root filtered by extension.
// If extensions is nil, it replaces in all non-binary text files.
func ReplaceInTree(root, old, replacement string, extensions []string) int {
	count := 0
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || IsGitDir(path) {
			return nil
		}
		if !shouldProcessForExts(info.Name(), extensions) {
			return nil
		}
		if ReplaceInFile(path, old, replacement) {
			count++
		}
		return nil
	})
	return count
}

// shouldProcessForExts reports whether a file should be processed by ReplaceInTree
// given its extension filter. A nil filter accepts any non-binary text file.
func shouldProcessForExts(name string, extensions []string) bool {
	if extensions == nil {
		return !IsBinaryFile(name)
	}
	for _, ext := range extensions {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

// FindInTree returns paths of non-binary text files under root that contain the given string.
func FindInTree(root, needle string) []string {
	var matches []string
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || IsGitDir(path) || IsBinaryFile(info.Name()) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if strings.Contains(string(data), needle) {
			rel, _ := filepath.Rel(root, path)
			matches = append(matches, rel)
		}
		return nil
	})
	return matches
}

// ReplaceInDockerfiles replaces in all Dockerfile files under root.
func ReplaceInDockerfiles(root, old, replacement string) int {
	count := 0
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if IsGitDir(path) {
			return nil
		}
		if info.Name() == "Dockerfile" {
			if ReplaceInFile(path, old, replacement) {
				count++
			}
		}
		return nil
	})
	return count
}

// RenameFilesInTree renames files containing old in their name to replacement.
func RenameFilesInTree(root, old, replacement string) int {
	count := 0
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || IsGitDir(path) {
			return nil
		}
		if strings.Contains(info.Name(), old) {
			newName := strings.ReplaceAll(info.Name(), old, replacement)
			newPath := filepath.Join(filepath.Dir(path), newName)
			os.Rename(path, newPath)
			count++
		}
		return nil
	})
	return count
}

// RenameDirsInTree renames directories containing old in their name to replacement.
// Walks bottom-up to avoid renaming parent before child. Returns an error
// naming the source and destination on any rename failure (e.g. a
// destination-already-exists collision) instead of silently skipping it.
func RenameDirsInTree(root, old, replacement string) (int, error) {
	return renameDirs(root, old, replacement, nil)
}

// RenameDirsInSubtree is like RenameDirsInTree but only renames directories
// whose path contains subtreeMarker (e.g. filepath.Join("system-test", "typescript")).
// Used to apply language-specific casing rules to domain folders.
func RenameDirsInSubtree(root, subtreeMarker, old, replacement string) (int, error) {
	return renameDirs(root, old, replacement, &subtreeMarker)
}

func renameDirs(root, old, replacement string, subtreeMarker *string) (int, error) {
	var dirs []string
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || !info.IsDir() || IsGitDir(path) {
			return nil
		}
		if subtreeMarker != nil && !strings.Contains(path, *subtreeMarker) {
			return nil
		}
		if strings.Contains(info.Name(), old) {
			dirs = append(dirs, path)
		}
		return nil
	})
	count := 0
	for i := len(dirs) - 1; i >= 0; i-- {
		dir := dirs[i]
		newName := strings.ReplaceAll(filepath.Base(dir), old, replacement)
		newPath := filepath.Join(filepath.Dir(dir), newName)
		if err := os.Rename(dir, newPath); err != nil {
			return count, fmt.Errorf("rename %s -> %s: %w", dir, newPath, err)
		}
		count++
	}
	return count, nil
}

// alwaysSkipDirs are never copied: repository metadata and dependency caches.
//
// Note: `.claude/` is NOT skipped — `gh optivem init` writes managed
// agents/commands directly into the consumer's `.claude/`, and any
// student-authored `.claude/` content the source happens to include is
// preserved by passing through verbatim.
var alwaysSkipDirs = map[string]bool{
	"node_modules": true,
	".git":         true,
}

// buildOutputDirs are folder names that usually hold build output. Inside a
// git work tree such a folder is skipped only when git ignores it, so a
// tracked folder of the same name (e.g. vendored assets under
// wwwroot/lib/bootstrap/dist/) is copied. Outside git they are copied: a
// source that is not a checkout (e.g. a downloaded archive) holds no build
// output.
var buildOutputDirs = map[string]bool{
	"dist":   true,
	"build":  true,
	"target": true,
	"bin":    true,
	"obj":    true,
}

// CopyDir recursively copies a directory tree, skipping alwaysSkipDirs and
// git-ignored buildOutputDirs.
func CopyDir(src, dst string) error {
	ignored, err := gitIgnoredDirs(src)
	if err != nil {
		return err
	}
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		rel, _ := filepath.Rel(src, path)
		if info.IsDir() && (alwaysSkipDirs[info.Name()] ||
			(buildOutputDirs[info.Name()] && ignored[filepath.ToSlash(rel)])) {
			return filepath.SkipDir
		}

		target := filepath.Join(dst, rel)

		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	})
}

// gitIgnoredDirs returns the git-ignored directories under src, as
// slash-separated paths relative to src. It returns an empty set when src is
// not inside a git work tree, and an error when git itself fails.
func gitIgnoredDirs(src string) (map[string]bool, error) {
	ignored := map[string]bool{}
	inside, err := exec.Command("git", "-C", src, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return ignored, nil // not a git work tree
		}
		return nil, fmt.Errorf("git rev-parse in %s: %w", src, err)
	}
	if strings.TrimSpace(string(inside)) != "true" {
		return ignored, nil // e.g. inside a .git directory
	}
	out, err := exec.Command("git", "-C", src, "ls-files",
		"--others", "--ignored", "--exclude-standard", "--directory").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files (ignored) in %s: %w", src, err)
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		if dir, ok := strings.CutSuffix(strings.TrimSpace(line), "/"); ok {
			ignored[dir] = true
		}
	}
	return ignored, nil
}

// CopyFile copies a single file.
func CopyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}
