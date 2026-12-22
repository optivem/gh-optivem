package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
)

// ScopeFile lists the repos of a workspace, {"repos": [<name>, ...]}, at the
// root of one of its clones.
const ScopeFile = "scope.json"

// Repo is one repo the page covers.
type Repo struct {
	Slug string // owner/name
	Dir  string // its clone
}

// Scope is the repos the page covers.
type Scope struct {
	Text    string
	Repos   []Repo
	Missing []string // listed in the scope file, no clone found
}

var githubOriginRe = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([^/]+/[^/]+)$`)

// RepoAt is the repo cloned at dir, named by its origin.
func RepoAt(dir string) (Repo, error) {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return Repo{}, fmt.Errorf("%s has no origin remote", dir)
	}
	url := strings.TrimSuffix(strings.TrimSpace(string(out)), ".git")
	m := githubOriginRe.FindStringSubmatch(url)
	if m == nil {
		return Repo{}, fmt.Errorf("%s: its origin is not a GitHub URL", dir)
	}
	return Repo{Slug: m[1], Dir: dir}, nil
}

func reposAt(dirs []string) ([]Repo, error) {
	repos := make([]Repo, 0, len(dirs))
	for _, d := range dirs {
		r, err := RepoAt(d)
		if err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	return repos, nil
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// workspaceRoot is the folder the clones sit in: the workspaceRoot setting,
// else the parent of the clone at top.
func workspaceRoot(top string, settings pluginsettings.Settings) (string, error) {
	root := settings.String("workspaceRoot", "")
	if root == "" {
		return filepath.Dir(top), nil
	}
	if rest, ok := strings.CutPrefix(root, "~"); ok && (rest == "" || rest[0] == '/') {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, rest)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return "", fmt.Errorf("the workspaceRoot setting %q is not a folder", root)
	}
	return root, nil
}

func isClone(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// WorkspaceScope covers the workspace's folders.
func WorkspaceScope(dirs []string) (Scope, error) {
	repos, err := reposAt(dirs)
	return Scope{Text: plural(len(dirs), "repo") + " of the workspace", Repos: repos}, err
}

// NamedScope covers the named repos: each is a clone's path, or the name or
// owner/name of a clone in the workspace root.
func NamedScope(top string, settings pluginsettings.Settings, names []string) (Scope, error) {
	root, err := workspaceRoot(top, settings)
	if err != nil {
		return Scope{}, err
	}
	var repos []Repo
	for _, name := range names {
		if isClone(name) {
			dir, err := filepath.Abs(name)
			if err != nil {
				return Scope{}, err
			}
			r, err := RepoAt(dir)
			if err != nil {
				return Scope{}, err
			}
			repos = append(repos, r)
			continue
		}
		base := name[strings.LastIndex(name, "/")+1:]
		dir := filepath.Join(root, base)
		if base == "" || !isClone(dir) {
			return Scope{}, fmt.Errorf("no repo %q in %s", name, root)
		}
		r, err := RepoAt(dir)
		if err != nil {
			return Scope{}, err
		}
		if strings.Contains(name, "/") && !strings.EqualFold(r.Slug, name) {
			return Scope{}, fmt.Errorf("no repo %q in %s: the clone %s is %s", name, root, base, r.Slug)
		}
		repos = append(repos, r)
	}
	return Scope{Text: plural(len(repos), "repo") + " by --repo", Repos: repos}, nil
}

// DefaultScope covers the repos of the scope file: the one of the clone at
// top, else the only one among the workspace's clones, else top alone.
func DefaultScope(top string, settings pluginsettings.Settings) (Scope, error) {
	root, err := workspaceRoot(top, settings)
	if err != nil {
		return Scope{}, err
	}
	file, err := findScopeFile(top, root)
	if err != nil {
		return Scope{}, err
	}
	if file == "" {
		r, err := RepoAt(top)
		return Scope{Text: "the current repo", Repos: []Repo{r}}, err
	}
	names, err := readScopeFile(file)
	if err != nil {
		return Scope{}, err
	}
	s := Scope{Text: plural(len(names), "repo") + " from " + ScopeFile}
	for _, n := range names {
		dir := filepath.Join(root, n[strings.LastIndex(n, "/")+1:])
		if !isClone(dir) {
			s.Missing = append(s.Missing, n)
			continue
		}
		r, err := RepoAt(dir)
		if err != nil {
			return Scope{}, err
		}
		s.Repos = append(s.Repos, r)
	}
	if len(names) == 0 {
		return Scope{}, fmt.Errorf("%s lists no repo", file)
	}
	return s, nil
}

func findScopeFile(top, root string) (string, error) {
	own := filepath.Join(top, ScopeFile)
	if _, err := os.Stat(own); err == nil {
		return own, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		f := filepath.Join(dir, ScopeFile)
		if _, err := os.Stat(f); err == nil && isClone(dir) {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("more than one %s in %s (%s); keep one", ScopeFile, root, strings.Join(found, ", "))
}

func readScopeFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var body struct {
		Repos []string `json:"repos"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("%s is not a repos file: %w", path, err)
	}
	return body.Repos, nil
}

// notFound reports a missing file.
func notFound(err error) bool { return errors.Is(err, fs.ErrNotExist) }
