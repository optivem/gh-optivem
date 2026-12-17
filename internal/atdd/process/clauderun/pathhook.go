package clauderun

// Per-dispatch path enforcement through a Claude Code PreToolUse hook
// (optivem/gh-optivem#285). The step's read:/write: scope used to be prompt
// text only, checked by a diff after the run. Every dispatch now runs with a
// hook, passed through `claude --settings <temp file>` (nothing is written to
// the user's clone), whose command is this binary's hidden
// `agent-hook pretooluse` subcommand. The hook:
//
//   - refuses Edit / Write / MultiEdit / NotebookEdit outside the step's
//     write: paths (and anywhere outside the repository), naming the allowed
//     paths;
//   - for test-side dispatches, refuses Read / Glob / Grep inside the system's
//     implementation paths (system-path, system-db-migration-path), except an
//     explicit allow-list of outside-surface paths (API routes, UI pages).
//
// The post-run diff check stays: the hook cannot see edits made through Bash.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd"
)

// HookCommandName / HookSubcommandName name the hidden CLI entry point the
// PreToolUse hook runs: `<binary> agent-hook pretooluse --root ... ...`.
const (
	HookCommandName    = "agent-hook"
	HookSubcommandName = "pretooluse"
)

// hookToolMatcher is the PreToolUse matcher: the file tools the hook judges.
const hookToolMatcher = "Edit|Write|MultiEdit|NotebookEdit|Read|Glob|Grep"

// caseInsensitivePaths folds case when matching paths (Windows file
// systems). A var so tests can exercise the Windows behaviour on Linux.
var caseInsensitivePaths = runtime.GOOS == "windows"

// hookExecutable is a seam over os.Executable so tests can pin the binary
// path written into the hook command.
var hookExecutable = os.Executable

// PathPolicy is what the PreToolUse hook enforces for one dispatch. Every
// path list holds repo-relative paths (a directory covers everything under
// it) or globs, resolved against Root. A glob segment matches like path.Match
// (`*` stays inside one segment), except a `**` segment, which matches any
// number of segments, none included (`system/**/controller` covers
// `system/controller` and `system/a/b/controller`). A glob covers what it
// matches and everything under it.
type PathPolicy struct {
	// Root is the absolute repository root the relative paths resolve from.
	Root string
	// Write lists the paths the step may modify. Empty with WriteAny false
	// means the step may modify nothing (a read-only reviewer).
	Write []string
	// WriteAny lifts the write: restriction (a dispatch that declares no
	// scope). Writes outside Root are refused regardless.
	WriteAny bool
	// DenyRead lists the paths Read / Glob / Grep may not look into (the
	// system's implementation, for test-side dispatches).
	DenyRead []string
	// AllowRead lists the paths inside DenyRead that may still be read (the
	// system's outside surface: API routes, UI pages).
	AllowRead []string
	// SurfaceNotFound marks a step that may read the system's outside
	// surface for which none was found: its refusals tell the person to set
	// system.surface-paths.
	SurfaceNotFound bool
}

// hookInput is the subset of Claude Code's PreToolUse hook stdin payload the
// hook needs.
type hookInput struct {
	HookEventName string         `json:"hook_event_name"`
	ToolName      string         `json:"tool_name"`
	Cwd           string         `json:"cwd"`
	ToolInput     map[string]any `json:"tool_input"`
}

// RunPreToolUseHook reads one PreToolUse payload from in and answers per the
// Claude Code hook contract: exit 0 lets the call proceed (through the normal
// permission flow), exit 2 blocks it and the reason written to errw is fed
// back to the agent.
func RunPreToolUseHook(in io.Reader, errw io.Writer, p PathPolicy) int {
	raw, err := io.ReadAll(in)
	if err != nil {
		fmt.Fprintf(errw, "gh-optivem path hook: could not read the hook input (%v); refusing the tool call (fail closed).\n", err)
		return 2
	}
	allow, reason := p.Decide(raw)
	if allow {
		return 0
	}
	fmt.Fprintln(errw, reason)
	return 2
}

// Decide judges one raw PreToolUse payload. It fails closed: input it cannot
// parse, or a file tool call without its path, is refused.
func (p PathPolicy) Decide(raw []byte) (bool, string) {
	if strings.TrimSpace(p.Root) == "" {
		return false, "gh-optivem path hook: no repository root configured; refusing the tool call (fail closed)."
	}
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return false, fmt.Sprintf("gh-optivem path hook: could not parse the hook input (%v); refusing the tool call (fail closed).", err)
	}
	switch in.ToolName {
	case "Edit", "Write", "MultiEdit":
		return p.decideWrite(in, "file_path")
	case "NotebookEdit":
		return p.decideWrite(in, "notebook_path")
	case "Read":
		target, ok := p.toolPath(in, "file_path", false)
		if !ok {
			return false, fmt.Sprintf("gh-optivem path hook: %s call has no file_path; refusing (fail closed).", in.ToolName)
		}
		return p.decideRead(target)
	case "Glob", "Grep":
		target, _ := p.toolPath(in, "path", true)
		if ok, reason := p.decideSearch(in.ToolName, target); !ok {
			return false, reason
		}
		// A Glob pattern's literal prefix can move the search root: an
		// absolute pattern names its own, and a relative one (e.g.
		// `../system/**`) resolves against the search root.
		if pat, _ := in.ToolInput["pattern"].(string); in.ToolName == "Glob" && strings.TrimSpace(pat) != "" {
			prefix := filepath.FromSlash(literalPrefix(pat))
			if !filepath.IsAbs(prefix) {
				prefix = filepath.Join(target, prefix)
			}
			return p.decideSearch(in.ToolName, filepath.Clean(prefix))
		}
		return true, ""
	default:
		return true, ""
	}
}

// toolPath returns the absolute path in tool_input[key]. A relative path
// resolves against the payload's cwd (else Root); a missing one is the cwd
// when defaultCwd, else not ok.
func (p PathPolicy) toolPath(in hookInput, key string, defaultCwd bool) (string, bool) {
	base := in.Cwd
	if base == "" {
		base = p.Root
	}
	v, _ := in.ToolInput[key].(string)
	if strings.TrimSpace(v) == "" {
		if defaultCwd {
			return filepath.Clean(base), true
		}
		return "", false
	}
	if !filepath.IsAbs(v) {
		v = filepath.Join(base, v)
	}
	return filepath.Clean(v), true
}

func (p PathPolicy) decideWrite(in hookInput, key string) (bool, string) {
	target, ok := p.toolPath(in, key, false)
	if !ok {
		return false, fmt.Sprintf("gh-optivem path hook: %s call has no %s; refusing (fail closed).", in.ToolName, key)
	}
	rel, inside := p.relToRoot(target)
	if !inside {
		return false, fmt.Sprintf("gh-optivem path hook: %s refused for %s: it is outside the repository (%s). This step may modify only: %s.",
			in.ToolName, target, p.Root, p.writeList())
	}
	if gitDir(rel) {
		return false, fmt.Sprintf("gh-optivem path hook: %s refused for %s: the git folder (its hooks and config) is never written by an agent.", in.ToolName, rel)
	}
	if p.WriteAny || matchAny(rel, p.Write) {
		return true, ""
	}
	return false, fmt.Sprintf("gh-optivem path hook: %s refused for %s: it is outside this step's write: paths. This step may modify only: %s. Reading or writing outside this set requires a `scope_exception` block.",
		in.ToolName, rel, p.writeList())
}

func (p PathPolicy) decideRead(target string) (bool, string) {
	if len(p.DenyRead) == 0 {
		return true, ""
	}
	rel, inside := p.relToRoot(target)
	if !inside || !matchAny(rel, p.DenyRead) || matchAny(rel, p.AllowRead) {
		return true, ""
	}
	return false, fmt.Sprintf("gh-optivem path hook: Read refused for %s: it is inside the system's implementation (%s), which this test-side step may not read.%s",
		rel, strings.Join(p.DenyRead, ", "), p.surfaceNote())
}

// decideSearch refuses a Glob/Grep whose search root is inside a denied path,
// or is an ancestor of one (the search would reach the implementation).
func (p PathPolicy) decideSearch(tool, target string) (bool, string) {
	if len(p.DenyRead) == 0 {
		return true, ""
	}
	rel, inside := p.relToRoot(target)
	if !inside {
		return true, ""
	}
	if matchAny(rel, p.DenyRead) {
		if matchAny(rel, p.AllowRead) {
			return true, ""
		}
		return false, fmt.Sprintf("gh-optivem path hook: %s refused in %s: it is inside the system's implementation (%s), which this test-side step may not read.%s",
			tool, rel, strings.Join(p.DenyRead, ", "), p.surfaceNote())
	}
	for _, d := range p.DenyRead {
		if isAncestor(rel, literalPrefix(normalizeEntry(d))) {
			return false, fmt.Sprintf("gh-optivem path hook: %s refused in %s: the search would reach the system's implementation (%s), which this test-side step may not read. Pass a `path` outside those paths.%s",
				tool, rel, strings.Join(p.DenyRead, ", "), p.surfaceNote())
		}
	}
	return true, ""
}

func (p PathPolicy) writeList() string {
	if p.WriteAny {
		return "anywhere inside the repository"
	}
	if len(p.Write) == 0 {
		return "(none - change no files)"
	}
	return strings.Join(p.Write, ", ")
}

func (p PathPolicy) surfaceNote() string {
	if len(p.AllowRead) == 0 {
		if p.SurfaceNotFound {
			return " This step may read the system's outside surface (API routes, UI pages), but none was found: set system.surface-paths in gh-optivem.yaml to the system's API route and UI page paths."
		}
		return ""
	}
	return " Of the system you may read only its outside surface: " + strings.Join(p.AllowRead, ", ") + "."
}

// relToRoot returns target relative to Root in slash form, and whether it is
// inside Root. Symlinks are resolved best-effort on both sides (macOS
// /tmp -> /private/tmp) and the comparison is case-insensitive on Windows.
func (p PathPolicy) relToRoot(target string) (string, bool) {
	root := evalExisting(filepath.Clean(p.Root))
	t := evalExisting(filepath.Clean(target))
	if caseInsensitivePaths {
		root, t = strings.ToLower(root), strings.ToLower(t)
	}
	rel, err := filepath.Rel(root, t)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return rel, false
	}
	return rel, true
}

// gitDir reports whether the repo-relative rel is the git folder or under
// it (.git/hooks, .git/config): a hook written there runs on the next git
// command, so no write scope covers it.
func gitDir(rel string) bool {
	return rel == ".git" || strings.HasPrefix(rel, ".git/")
}

// evalExisting resolves symlinks in the longest existing prefix of p (a Write
// target may not exist yet) and re-appends the rest.
func evalExisting(p string) string {
	rest := ""
	cur := p
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			if rest == "" {
				return resolved
			}
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		if rest == "" {
			rest = filepath.Base(cur)
		} else {
			rest = filepath.Join(filepath.Base(cur), rest)
		}
		cur = parent
	}
}

// normalizeEntry turns a configured path into the slash-form, cleaned,
// repo-relative shape matching works on.
func normalizeEntry(e string) string {
	e = filepath.ToSlash(strings.TrimSpace(e))
	e = path.Clean(e)
	if caseInsensitivePaths {
		// Same folding relToRoot applies to root and target, so a
		// configured "System/Monolith" matches on Windows.
		e = strings.ToLower(e)
	}
	return strings.TrimPrefix(e, "./")
}

func hasGlobMeta(s string) bool { return strings.ContainsAny(s, "*?[") }

// matchEntry reports whether rel lies at or under entry. A glob entry matches
// rel or any ancestor of rel (so `src/*/api` covers `src/x/api/a.go`).
func matchEntry(rel, entry string) bool {
	entry = normalizeEntry(entry)
	if entry == "" {
		return false
	}
	if entry == "." {
		return true
	}
	if !hasGlobMeta(entry) {
		return rel == entry || strings.HasPrefix(rel, entry+"/")
	}
	for cur := rel; cur != "." && cur != "/" && cur != ""; cur = path.Dir(cur) {
		if globMatch(entry, cur) {
			return true
		}
	}
	return false
}

// globMatch reports whether the slash-form path name matches pattern
// segment by segment: a `**` segment matches zero or more segments, any other
// segment matches one segment per path.Match.
func globMatch(pattern, name string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegments(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			// Collapse a run of `**` segments, then try every split.
			for len(pat) > 0 && pat[0] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 0 {
				return true
			}
			for i := 0; i <= len(name); i++ {
				if matchSegments(pat, name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], name[0]); !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}

func matchAny(rel string, entries []string) bool {
	for _, e := range entries {
		if matchEntry(rel, e) {
			return true
		}
	}
	return false
}

// literalPrefix returns the leading path segments of p before the first
// segment holding a glob meta character.
func literalPrefix(p string) string {
	slashed := filepath.ToSlash(p)
	var keep []string
	for _, s := range strings.Split(slashed, "/") {
		if hasGlobMeta(s) {
			break
		}
		keep = append(keep, s)
	}
	out := strings.Join(keep, "/")
	if out == "" && strings.HasPrefix(slashed, "/") {
		return "/"
	}
	if out == "" {
		return "."
	}
	return out
}

// isAncestor reports whether dir (repo-relative, slash form) is the repo root
// or a strict ancestor of target.
func isAncestor(dir, target string) bool {
	if dir == "." || dir == "" {
		return true
	}
	return strings.HasPrefix(target, dir+"/")
}

// HookSettingsJSON renders the `claude --settings` JSON that installs the
// PreToolUse path hook for p, with exe as the hook binary.
func HookSettingsJSON(exe string, p PathPolicy) (string, error) {
	cmd, err := hookCommand(exe, p)
	if err != nil {
		return "", err
	}
	type hookEntry struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type matcherEntry struct {
		Matcher string      `json:"matcher"`
		Hooks   []hookEntry `json:"hooks"`
	}
	settings := map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []matcherEntry{{
				Matcher: hookToolMatcher,
				Hooks:   []hookEntry{{Type: "command", Command: cmd}},
			}},
		},
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// hookCommand builds the hook's shell command line. Every value is double
// quoted, which reads the same in sh, bash and cmd.exe; a value holding a
// character those shells would still interpret is refused rather than
// silently mangled.
func hookCommand(exe string, p PathPolicy) (string, error) {
	var parts []string
	add := func(flag, v string) error {
		q, err := shellQuote(v)
		if err != nil {
			return err
		}
		if flag != "" {
			parts = append(parts, flag)
		}
		parts = append(parts, q)
		return nil
	}
	if err := add("", filepath.ToSlash(exe)); err != nil {
		return "", err
	}
	parts = append(parts, HookCommandName, HookSubcommandName)
	if err := add("--root", p.Root); err != nil {
		return "", err
	}
	if p.WriteAny {
		parts = append(parts, "--write-any")
	}
	if p.SurfaceNotFound {
		parts = append(parts, "--surface-not-found")
	}
	for _, list := range []struct {
		flag  string
		paths []string
	}{{"--write", p.Write}, {"--deny-read", p.DenyRead}, {"--allow-read", p.AllowRead}} {
		for _, v := range list.paths {
			if err := add(list.flag, v); err != nil {
				return "", err
			}
		}
	}
	return strings.Join(parts, " "), nil
}

func shellQuote(v string) (string, error) {
	// Slash form first (a Windows "C:\" becomes "C:/"): inside double quotes
	// bash reads a backslash before `"` or `\` as an escape, which would
	// break the quoting and leave the hook unparsable (exit 1, non-blocking).
	v = filepath.ToSlash(v)
	if strings.ContainsAny(v, "\"$`%\\\r\n") {
		return "", fmt.Errorf("path hook: cannot pass %q to the hook command safely (it holds a shell metacharacter)", v)
	}
	return `"` + v + `"`, nil
}

// buildPathPolicy derives the dispatch's PathPolicy from its scope:
//   - no declared scope (both lists empty): writes anywhere inside the repo;
//   - otherwise writes only under the resolved write: keys;
//   - a test-side dispatch (its read:/write: names neither system
//     implementation key) is also denied reads of the system's
//     implementation, except opts.SurfaceReadPaths. The ban covers every
//     tier (opts.SystemImplementationPaths), not only the dispatch
//     channel's: an api test-side agent must not read the frontend either.
func buildPathPolicy(opts Options) (PathPolicy, error) {
	root := opts.RepoPath
	if root == "" {
		root = "."
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return PathPolicy{}, fmt.Errorf("path hook: resolve repository root %q: %w", root, err)
	}
	p := PathPolicy{Root: abs}
	if len(opts.ScopeRead) == 0 && len(opts.ScopeWrite) == 0 {
		p.WriteAny = true
		return p, nil
	}
	for _, k := range filterApplicableScopeKeys(opts.ScopeWrite, opts.Placeholders, opts.HasExternalSystems) {
		p.Write = append(p.Write, scopeKeyPaths(k, opts.Placeholders, opts.SystemSurfacePaths)...)
	}
	if isTestSide(opts.ScopeRead, opts.ScopeWrite) {
		systemPaths := appendUnique(scopeKeyPaths("system-path", opts.Placeholders, opts.SystemSurfacePaths), opts.SystemImplementationPaths...)
		for _, k := range atdd.SystemImplementationPathKeys {
			if k == "system-path" {
				p.DenyRead = appendUnique(p.DenyRead, systemPaths...)
				continue
			}
			p.DenyRead = appendUnique(p.DenyRead, scopeKeyPaths(k, opts.Placeholders, opts.SystemSurfacePaths)...)
		}
		// The system path is mandatory for the read ban: an empty one must
		// not silently disable it. (system-db-migration-path is optional:
		// empty means the project has no migrations.)
		if len(systemPaths) == 0 {
			return PathPolicy{}, fmt.Errorf("path hook: test-side dispatch but system-path resolves to no path (no system.path and no tier surface), so the system implementation read ban cannot be enforced")
		}
		if len(p.DenyRead) > 0 {
			p.AllowRead = append(p.AllowRead, opts.SurfaceReadPaths...)
			p.SurfaceNotFound = opts.SurfaceNotFound && len(p.AllowRead) == 0
		}
	}
	return p, nil
}

// appendUnique appends each non-blank v not already in dst.
func appendUnique(dst []string, vs ...string) []string {
	for _, v := range vs {
		v = strings.TrimSpace(v)
		if v == "" || slices.Contains(dst, v) {
			continue
		}
		dst = append(dst, v)
	}
	return dst
}

// isTestSide reports whether a scoped dispatch names none of the system's
// implementation keys in its read: or write: lists.
func isTestSide(read, write []string) bool {
	for _, k := range append(append([]string{}, read...), write...) {
		for _, sys := range atdd.SystemImplementationPathKeys {
			if k == sys {
				return false
			}
		}
	}
	return true
}

// scopeKeyPaths resolves a scope key to its raw paths (a placeholder value
// may join several with ", "). Unresolvable keys yield nothing.
func scopeKeyPaths(key string, paths map[string]string, systemSurface []string) []string {
	var raw []string
	if v := paths[key]; strings.TrimSpace(v) != "" {
		raw = strings.Split(v, ",")
	} else if key == "system-path" {
		raw = systemSurface
	}
	var out []string
	for _, r := range raw {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// dispatchHookSettings renders the per-dispatch `--settings` JSON.
func dispatchHookSettings(opts Options) (string, error) {
	p, err := buildPathPolicy(opts)
	if err != nil {
		return "", err
	}
	exe, err := hookExecutable()
	if err != nil {
		return "", fmt.Errorf("path hook: locate the gh-optivem binary: %w", err)
	}
	return HookSettingsJSON(exe, p)
}

// WriteGuardHookSettings renders the `claude --settings` JSON for an agent run
// outside a ticket dispatch (the kickoff agents): the PreToolUse hook refuses
// Edit / Write outside write (repo-relative paths or globs under root, empty
// means change nothing) and anywhere outside root. Reads stay open.
func WriteGuardHookSettings(root string, write []string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("path hook: resolve repository root %q: %w", root, err)
	}
	exe, err := hookExecutable()
	if err != nil {
		return "", fmt.Errorf("path hook: locate the gh-optivem binary: %w", err)
	}
	return HookSettingsJSON(exe, PathPolicy{Root: abs, Write: append([]string(nil), write...)})
}

// materializeSettings writes settings JSON to a temp file outside the
// user's clone and returns its path and a cleanup func. Empty settings →
// no file, no-op cleanup.
func materializeSettings(settings string) (string, func(), error) {
	if settings == "" {
		return "", func() {}, nil
	}
	f, err := os.CreateTemp("", "gh-optivem-hook-*.json")
	if err != nil {
		return "", func() {}, fmt.Errorf("path hook: create settings file: %w", err)
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := f.WriteString(settings); err != nil {
		_ = f.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("path hook: write settings file: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("path hook: write settings file: %w", err)
	}
	return name, cleanup, nil
}
