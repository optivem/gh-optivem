// workspace_commands.go wires `gh optivem workspace add|remove`: the verbs
// that edit the workspace itself, i.e. the folders[] list of the root
// *.code-workspace file. The file is found the same way as a bare
// --workspace (workspace.Locate: --workspace <dir>, $GH_OPTIVEM_WORKSPACE,
// or a walk-up from CWD). Edits are textual, so the file's comments and
// formatting are kept.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"
)

// workspaceRemote is the GitHub / git side of `workspace add`, injectable so
// tests never clone over the network.
type workspaceRemote interface {
	// RepoExists reports whether owner/name exists on GitHub. An error means
	// the lookup itself failed (not "absent").
	RepoExists(nwo string) (bool, error)
	// Clone clones owner/name into dir.
	Clone(nwo, dir string) error
	// OriginNWO returns the owner/name of dir's origin remote.
	OriginNWO(dir string) (string, error)
}

// ghCommand and gitCommand resolve the binary with exec.LookPath first, so the
// command runs a path that was looked up explicitly rather than one the OS
// resolves implicitly through PATH. When the lookup fails the bare name is
// kept, so the run reports the usual "executable not found" error.
func ghCommand(args ...string) *exec.Cmd { return lookedUpCommand("gh", args...) }

func gitCommand(args ...string) *exec.Cmd { return lookedUpCommand("git", args...) }

func lookedUpCommand(name string, args ...string) *exec.Cmd {
	path, err := exec.LookPath(name)
	if err != nil {
		path = name
	}
	return exec.Command(path, args...)
}

// ghWorkspaceRemote is the production workspaceRemote, backed by gh and git.
type ghWorkspaceRemote struct{}

func (ghWorkspaceRemote) RepoExists(nwo string) (bool, error) {
	var stderr bytes.Buffer
	cmd := ghCommand("repo", "view", nwo, "--json", "name")
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if strings.Contains(msg, "Could not resolve to a Repository") || strings.Contains(msg, "HTTP 404") {
			return false, nil
		}
		return false, fmt.Errorf("gh repo view %s: %v: %s", nwo, err, strings.TrimSpace(msg))
	}
	return true, nil
}

func (ghWorkspaceRemote) Clone(nwo, dir string) error {
	cmd := ghCommand("repo", "clone", nwo, dir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh repo clone %s %s: %w", nwo, dir, err)
	}
	return nil
}

func (ghWorkspaceRemote) OriginNWO(dir string) (string, error) {
	out, err := gitCommand("-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", err
	}
	return nwoFromRemoteURL(strings.TrimSpace(string(out)))
}

// githubRemoteRe matches the host of a remote URL, not a path that merely holds
// "github.com": github.com itself, www. and ssh. (SSH over port 443), with or
// without a port. An ssh config host alias is not followed.
var githubRemoteRe = regexp.MustCompile(`(?i)^(?:[a-z+]+://)?(?:[^/]*@)?(?:(?:www|ssh)\.)?github\.com(?::\d+/|[:/])([^/]+)/([^/]+?)(?:\.git)?/?$`)

// nwoFromRemoteURL extracts owner/name from a GitHub https or ssh remote URL.
func nwoFromRemoteURL(url string) (string, error) {
	m := githubRemoteRe.FindStringSubmatch(url)
	if m == nil {
		return "", fmt.Errorf("not a GitHub remote: %s", url)
	}
	return m[1] + "/" + m[2], nil
}

func newWorkspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Add or remove a repo in the workspace's *.code-workspace folders",
		Long: `Edit the folders list of the workspace's *.code-workspace file.

The file is found the same way as a bare --workspace: --workspace <dir>,
then $` + workspace.EnvVar + `, then a walk-up from the current directory. More than
one *.code-workspace file in that directory is an error. Comments and
formatting in the file are kept.

When one of the workspace root's git folders holds a scope.json (the home
repo), add and remove also update its "repos" list; without one, only the
workspace file changes.`,
	}
	cmd.AddCommand(newWorkspaceAddCmd(), newWorkspaceRemoveCmd())
	return cmd
}

func newWorkspaceAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <owner/repo|name>",
		Short: "Clone a repo into the workspace root and add it to folders",
		Long: `Clone a repo into the workspace root (when it isn't cloned there yet) and
append { "name": <name>, "path": <name> } at the end of the workspace file's
folders list. The existing order is kept.

A bare <name> takes its owner from the origin remote of the workspace's
existing folders. Fails when the repo is not on GitHub or the entry is
already in folders.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			wsFile, err := workspace.Locate(workspaceFlagValue)
			if err != nil {
				return err
			}
			return runWorkspaceAdd(wsFile, args[0], ghWorkspaceRemote{}, cmd.OutOrStdout())
		},
	}
}

func newWorkspaceRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a repo from folders, keeping its local clone",
		Long: `Remove the entry named <name> from the workspace file's folders list.
The local clone is kept (it may hold uncommitted work) and its path is
printed. Fails when no entry has that name.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			wsFile, err := workspace.Locate(workspaceFlagValue)
			if err != nil {
				return err
			}
			return runWorkspaceRemove(wsFile, args[0], cmd.OutOrStdout())
		},
	}
}

var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// parseRepoArg splits <owner/repo|name> into owner (maybe "") and name.
func parseRepoArg(arg string) (owner, name string, err error) {
	parts := strings.Split(strings.TrimSpace(arg), "/")
	switch len(parts) {
	case 1:
		name = parts[0]
	case 2:
		owner, name = parts[0], parts[1]
		if !repoNameRe.MatchString(owner) {
			return "", "", fmt.Errorf("invalid owner in %q", arg)
		}
	default:
		return "", "", fmt.Errorf("invalid repo %q: want <owner/repo> or <name>", arg)
	}
	if !repoNameRe.MatchString(name) || name == "." || name == ".." {
		return "", "", fmt.Errorf("invalid repo name in %q", arg)
	}
	return owner, name, nil
}

func runWorkspaceAdd(wsFile, arg string, remote workspaceRemote, out io.Writer) error {
	owner, name, err := parseRepoArg(arg)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(wsFile)
	if err != nil {
		return fmt.Errorf("workspace: read %s: %w", wsFile, err)
	}
	src := string(data)
	layout, err := parseFoldersLayout(src)
	if err != nil {
		return fmt.Errorf("workspace: %s: %w", wsFile, err)
	}
	if layout.find(name) >= 0 {
		return fmt.Errorf("workspace: %s is already in the folders of %s", name, wsFile)
	}

	root := filepath.Dir(wsFile)
	dir := filepath.Join(root, name)
	if info, statErr := os.Stat(dir); statErr == nil {
		if !info.IsDir() {
			return fmt.Errorf("workspace: %s exists and is not a directory", dir)
		}
		if _, gitErr := os.Stat(filepath.Join(dir, ".git")); gitErr != nil {
			return fmt.Errorf("workspace: %s exists but is not a git clone; move it away or clone it by hand", dir)
		}
		fmt.Fprintf(out, "Already cloned: %s\n", dir)
	} else {
		if owner == "" {
			owner, err = inferWorkspaceOwner(layout, root, remote)
			if err != nil {
				return err
			}
		}
		nwo := owner + "/" + name
		exists, err := remote.RepoExists(nwo)
		if err != nil {
			return fmt.Errorf("workspace: could not look up %s on GitHub: %w", nwo, err)
		}
		if !exists {
			return fmt.Errorf("workspace: repo %s not found on GitHub", nwo)
		}
		if err := remote.Clone(nwo, dir); err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
		fmt.Fprintf(out, "Cloned %s into %s\n", nwo, dir)
	}

	updated := layout.appendEntry(src, name)
	if err := os.WriteFile(wsFile, []byte(updated), 0o644); err != nil {
		return fmt.Errorf("workspace: write %s: %w", wsFile, err)
	}
	fmt.Fprintf(out, "Added %s to %s\n", name, wsFile)
	return updateScope(root, name, true, out)
}

// inferWorkspaceOwner returns the GitHub owner of the first workspace folder
// with a GitHub origin remote.
func inferWorkspaceOwner(layout foldersLayout, root string, remote workspaceRemote) (string, error) {
	for _, e := range layout.entries {
		if e.Path == "" {
			continue
		}
		dir := e.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		nwo, err := remote.OriginNWO(dir)
		if err != nil {
			continue
		}
		if i := strings.Index(nwo, "/"); i > 0 {
			return nwo[:i], nil
		}
	}
	return "", errors.New("workspace: could not infer the owner from the workspace's folders; pass <owner/repo>")
}

func runWorkspaceRemove(wsFile, name string, out io.Writer) error {
	data, err := os.ReadFile(wsFile)
	if err != nil {
		return fmt.Errorf("workspace: read %s: %w", wsFile, err)
	}
	src := string(data)
	layout, err := parseFoldersLayout(src)
	if err != nil {
		return fmt.Errorf("workspace: %s: %w", wsFile, err)
	}
	k := layout.find(name)
	if k < 0 {
		return fmt.Errorf("workspace: %s is not in the folders of %s", name, wsFile)
	}
	clone := layout.entries[k].Path
	if clone == "" {
		clone = name
	}
	if !filepath.IsAbs(clone) {
		clone = filepath.Join(filepath.Dir(wsFile), clone)
	}
	updated := layout.removeEntry(src, k)
	if err := os.WriteFile(wsFile, []byte(updated), 0o644); err != nil {
		return fmt.Errorf("workspace: write %s: %w", wsFile, err)
	}
	fmt.Fprintf(out, "Removed %s from %s\n", name, wsFile)
	fmt.Fprintf(out, "Local clone kept: %s\n", filepath.Clean(clone))
	return updateScope(filepath.Dir(wsFile), name, false, out)
}

// scopeFileName is the home repo's file listing the repos a default-scope run
// of the optivem plugin works: {"repos": ["home", "shop", ...]}.
const scopeFileName = "scope.json"

// findScopeFile returns the scope.json in the direct git subfolders of the
// workspace root, or "" when there is none. Two files are an error.
func findScopeFile(root string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("workspace: read %s: %w", root, err)
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		f := filepath.Join(dir, scopeFileName)
		if info, err := os.Stat(f); err == nil && !info.IsDir() {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("workspace: more than one %s under %s: %s", scopeFileName, root, strings.Join(found, ", "))
}

// updateScope appends name to (add) or removes it from (!add) the repos list
// of the home repo's scope.json. Without a scope.json it does nothing.
func updateScope(root, name string, add bool, out io.Writer) error {
	f, err := findScopeFile(root)
	if err != nil || f == "" {
		return err
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return fmt.Errorf("workspace: read %s: %w", f, err)
	}
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("workspace: %s: %w", f, err)
	}
	var repos []string
	if raw, ok := doc["repos"]; ok {
		if err := json.Unmarshal(raw, &repos); err != nil {
			return fmt.Errorf("workspace: %s: repos is not a list of names: %w", f, err)
		}
	}
	idx := -1
	for i, r := range repos {
		if r == name {
			idx = i
			break
		}
	}
	switch {
	case add && idx < 0:
		repos = append(repos, name)
	case !add && idx >= 0:
		repos = append(repos[:idx], repos[idx+1:]...)
	default:
		return nil
	}
	if repos == nil {
		repos = []string{}
	}
	doc["repos"], _ = json.Marshal(repos)
	body, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("workspace: %s: %w", f, err)
	}
	if err := os.WriteFile(f, append(body, '\n'), 0o644); err != nil {
		return fmt.Errorf("workspace: write %s: %w", f, err)
	}
	verb := "Removed"
	prep := "from"
	if add {
		verb, prep = "Added", "to"
	}
	fmt.Fprintf(out, "%s %s %s %s\n", verb, name, prep, f)
	return nil
}

// folderEntry is one decoded element of folders[].
type folderEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// foldersLayout records where folders[] and each of its elements sit in the
// file's text, so edits touch only those bytes.
type foldersLayout struct {
	open, close int // byte offsets of '[' and ']'
	spans       [][2]int
	entries     []folderEntry
}

// find returns the index of the entry whose name or path equals name, or -1.
func (l foldersLayout) find(name string) int {
	for i, e := range l.entries {
		p := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(e.Path)), "/")
		if e.Name == name || (e.Path != "" && p == name) {
			return i
		}
	}
	return -1
}

// newline returns the line ending the file uses.
func newline(src string) string {
	if strings.Contains(src, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// lineIndent returns the whitespace that starts the line holding pos.
func lineIndent(src string, pos int) string {
	start := strings.LastIndex(src[:pos], "\n") + 1
	end := start
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	return src[start:end]
}

// appendEntry returns src with { "name": name, "path": name } appended at the
// end of folders[], indented like the existing elements.
func (l foldersLayout) appendEntry(src, name string) string {
	nl := newline(src)
	q, _ := json.Marshal(name)
	unit := "\t"
	var ind string
	if n := len(l.spans); n > 0 {
		last := l.spans[n-1]
		ind = lineIndent(src, last[0])
		// The inner indent: the first line inside the last element.
		text := src[last[0]:last[1]]
		if i := strings.Index(text, "\n"); i >= 0 {
			inner := lineIndent(text, i+1)
			if strings.HasPrefix(inner, ind) && len(inner) > len(ind) {
				unit = inner[len(ind):]
			}
		}
	} else {
		ind = lineIndent(src, l.open) + unit
	}
	obj := "{" + nl + ind + unit + `"name": ` + string(q) + "," + nl +
		ind + unit + `"path": ` + string(q) + nl + ind + "}"

	if len(l.spans) == 0 {
		return src[:l.open+1] + nl + ind + obj + nl + lineIndent(src, l.open) + src[l.close:]
	}
	lastEnd := l.spans[len(l.spans)-1][1]
	after := skipJSONCSpace(src, lastEnd)
	if after < len(src) && src[after] == ',' {
		// Trailing comma style: keep it.
		return src[:after+1] + nl + ind + obj + "," + src[after+1:]
	}
	return src[:lastEnd] + "," + nl + ind + obj + src[lastEnd:]
}

// removeEntry returns src without element k of folders[], its separating
// comma and the line it sat on.
func (l foldersLayout) removeEntry(src string, k int) string {
	span := l.spans[k]
	start := span[0]
	if ls := strings.LastIndex(src[:start], "\n") + 1; strings.TrimLeft(src[ls:start], " \t") == "" {
		start = ls
	}
	end := span[1]
	hadComma := false
	if after := skipJSONCSpace(src, end); after < len(src) && src[after] == ',' {
		end = after + 1
		hadComma = true
	}
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	if strings.HasPrefix(src[end:], "\r\n") {
		end += 2
	} else if strings.HasPrefix(src[end:], "\n") {
		end++
	}
	out := src[:start] + src[end:]
	if !hadComma && k > 0 {
		// The removed element was the last one: drop the comma before it.
		prevEnd := l.spans[k-1][1]
		if c := skipJSONCSpace(src, prevEnd); c < start && src[c] == ',' {
			out = out[:c] + out[c+1:]
		}
	}
	return out
}

// parseFoldersLayout scans a JSONC workspace file and records the
// top-level folders[] array and its elements.
func parseFoldersLayout(src string) (foldersLayout, error) {
	var l foldersLayout
	i := skipJSONCSpace(src, 0)
	if i >= len(src) || src[i] != '{' {
		return l, errors.New("not a JSON object")
	}
	i++
	found := false
	for {
		i = skipJSONCSpace(src, i)
		if i >= len(src) {
			return l, errors.New("unexpected end of file")
		}
		if src[i] == '}' {
			break
		}
		key, valueStart, err := scanJSONCKey(src, i)
		if err != nil {
			return l, err
		}
		isFolders := key == "folders"
		if i, err = l.scanMemberValue(src, valueStart, isFolders); err != nil {
			return l, err
		}
		found = found || isFolders
		i = skipJSONCComma(src, i)
	}
	if !found {
		return l, errors.New("no folders[] array")
	}
	return l, nil
}

// scanJSONCKey decodes the object key starting at src[i] and returns it with
// the offset of its value (past the ':').
func scanJSONCKey(src string, i int) (string, int, error) {
	if src[i] != '"' {
		return "", i, fmt.Errorf("expected a key at offset %d", i)
	}
	keyEnd, err := scanJSONCString(src, i)
	if err != nil {
		return "", i, err
	}
	var key string
	if err := json.Unmarshal([]byte(src[i:keyEnd]), &key); err != nil {
		return "", i, fmt.Errorf("bad key at offset %d: %w", i, err)
	}
	j := skipJSONCSpace(src, keyEnd)
	if j >= len(src) || src[j] != ':' {
		return "", j, fmt.Errorf("expected ':' at offset %d", j)
	}
	return key, skipJSONCSpace(src, j+1), nil
}

// scanMemberValue scans the object member value starting at src[i] and
// returns the offset just past it; the folders value is recorded.
func (l *foldersLayout) scanMemberValue(src string, i int, folders bool) (int, error) {
	if !folders {
		return scanJSONCValue(src, i)
	}
	if i >= len(src) || src[i] != '[' {
		return i, errors.New("folders is not an array")
	}
	return l.scanFolders(src, i)
}

// skipJSONCComma skips whitespace and comments after a value and one ','
// separator, if there is one.
func skipJSONCComma(src string, i int) int {
	i = skipJSONCSpace(src, i)
	if i < len(src) && src[i] == ',' {
		i++
	}
	return i
}

// scanFolders records the elements of the array opening at src[open] and
// returns the offset just past its ']'.
func (l *foldersLayout) scanFolders(src string, open int) (int, error) {
	l.open = open
	i := open + 1
	for {
		i = skipJSONCSpace(src, i)
		if i >= len(src) {
			return i, errors.New("unterminated folders[] array")
		}
		if src[i] == ']' {
			l.close = i
			return i + 1, nil
		}
		end, err := scanJSONCValue(src, i)
		if err != nil {
			return i, err
		}
		var e folderEntry
		if err := json.Unmarshal([]byte(stripJSONC(src[i:end])), &e); err != nil {
			return i, fmt.Errorf("bad folders[] entry at offset %d: %w", i, err)
		}
		l.spans = append(l.spans, [2]int{i, end})
		l.entries = append(l.entries, e)
		i = skipJSONCComma(src, end)
	}
}

// skipJSONCSpace returns the first offset at or after i that is not
// whitespace or a comment.
func skipJSONCSpace(src string, i int) int {
	for i < len(src) {
		switch {
		case src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			nl := strings.IndexByte(src[i:], '\n')
			if nl < 0 {
				return len(src)
			}
			i += nl + 1
		case strings.HasPrefix(src[i:], "/*"):
			endC := strings.Index(src[i+2:], "*/")
			if endC < 0 {
				return len(src)
			}
			i += 2 + endC + 2
		default:
			return i
		}
	}
	return i
}

// scanJSONCString returns the offset just past the string starting at src[i].
func scanJSONCString(src string, i int) (int, error) {
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case '"':
			return j + 1, nil
		}
	}
	return 0, fmt.Errorf("unterminated string at offset %d", i)
}

// scanJSONCValue returns the offset just past the value starting at src[i].
func scanJSONCValue(src string, i int) (int, error) {
	if i >= len(src) {
		return i, errors.New("unexpected end of file")
	}
	switch src[i] {
	case '"':
		return scanJSONCString(src, i)
	case '{', '[':
		return scanJSONCContainer(src, i)
	default:
		return scanJSONCLiteral(src, i)
	}
}

// scanJSONCContainer returns the offset just past the object or array
// starting at src[i].
func scanJSONCContainer(src string, i int) (int, error) {
	depth := 0
	for j := i; j < len(src); {
		j = skipJSONCSpace(src, j)
		if j >= len(src) {
			break
		}
		switch src[j] {
		case '"':
			end, err := scanJSONCString(src, j)
			if err != nil {
				return 0, err
			}
			j = end
			continue
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return j + 1, nil
			}
		}
		j++
	}
	return 0, fmt.Errorf("unterminated value at offset %d", i)
}

// scanJSONCLiteral returns the offset just past the number, true, false or
// null starting at src[i].
func scanJSONCLiteral(src string, i int) (int, error) {
	j := i
	for j < len(src) && !strings.ContainsRune(",]} \t\r\n/", rune(src[j])) {
		j++
	}
	if j == i {
		return 0, fmt.Errorf("unexpected %q at offset %d", src[i], i)
	}
	return j, nil
}

// stripJSONC returns src with comments and trailing commas removed, so
// encoding/json can decode it.
func stripJSONC(src string) string {
	var sb strings.Builder
	for i := 0; i < len(src); {
		switch {
		case src[i] == '"':
			end, err := scanJSONCString(src, i)
			if err != nil {
				sb.WriteString(src[i:])
				return sb.String()
			}
			sb.WriteString(src[i:end])
			i = end
		case strings.HasPrefix(src[i:], "//") || strings.HasPrefix(src[i:], "/*"):
			i = skipJSONCSpace(src, i)
		case src[i] == ',':
			if n := skipJSONCSpace(src, i+1); n < len(src) && (src[n] == '}' || src[n] == ']') {
				i++
				continue
			}
			sb.WriteByte(',')
			i++
		default:
			sb.WriteByte(src[i])
			i++
		}
	}
	return sb.String()
}
