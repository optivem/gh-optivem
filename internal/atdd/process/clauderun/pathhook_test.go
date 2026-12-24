package clauderun

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hookPayload builds a PreToolUse stdin payload for tool with tool_input.
func hookPayload(t *testing.T, cwd, tool string, input map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id":      "s",
		"hook_event_name": "PreToolUse",
		"cwd":             cwd,
		"tool_name":       tool,
		"tool_input":      input,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testPolicy(t *testing.T) PathPolicy {
	t.Helper()
	root := t.TempDir()
	return PathPolicy{
		Root:      root,
		Write:     []string{"system-test/at", "system-test/dsl/*/core"},
		DenyRead:  []string{"system", "db/migrations"},
		AllowRead: []string{"system/src/api/routes", "system/src/ui/pages/*.tsx"},
	}
}

func runHook(t *testing.T, p PathPolicy, payload []byte) (int, string) {
	t.Helper()
	var errw bytes.Buffer
	code := RunPreToolUseHook(bytes.NewReader(payload), &errw, p)
	return code, errw.String()
}

func TestPathHook_AllowsEditInsideWritePaths(t *testing.T) {
	p := testPolicy(t)
	for _, f := range []string{"system-test/at/OrderTest.java", "system-test/dsl/shop/core/Dsl.java"} {
		code, msg := runHook(t, p, hookPayload(t, p.Root, "Edit", map[string]any{"file_path": filepath.Join(p.Root, f)}))
		if code != 0 {
			t.Errorf("Edit %s: exit %d (%s), want 0", f, code, msg)
		}
	}
	code, _ := runHook(t, p, hookPayload(t, p.Root, "Write", map[string]any{"file_path": "system-test/at/New.java"}))
	if code != 0 {
		t.Errorf("relative Write inside write paths: exit %d, want 0", code)
	}
}

func TestPathHook_RefusesEditOutsideWritePathsNamingAllowedPaths(t *testing.T) {
	p := testPolicy(t)
	for _, tool := range []string{"Edit", "Write", "MultiEdit"} {
		code, msg := runHook(t, p, hookPayload(t, p.Root, tool, map[string]any{"file_path": filepath.Join(p.Root, "system/src/Order.java")}))
		if code != 2 {
			t.Fatalf("%s outside write paths: exit %d, want 2", tool, code)
		}
		if !strings.Contains(msg, "system-test/at") || !strings.Contains(msg, "system-test/dsl/*/core") {
			t.Errorf("%s refusal should name the allowed paths, got %q", tool, msg)
		}
	}
	code, _ := runHook(t, p, hookPayload(t, p.Root, "NotebookEdit", map[string]any{"notebook_path": filepath.Join(p.Root, "x.ipynb")}))
	if code != 2 {
		t.Errorf("NotebookEdit outside write paths: exit %d, want 2", code)
	}
}

func TestPathHook_RefusesWriteEscapingTheRepo(t *testing.T) {
	p := testPolicy(t)
	p.WriteAny = true
	code, msg := runHook(t, p, hookPayload(t, p.Root, "Write", map[string]any{"file_path": filepath.Join(p.Root, "..", "elsewhere.txt")}))
	if code != 2 || !strings.Contains(msg, "outside the repository") {
		t.Errorf("escaping write: exit %d (%q), want 2 naming the repository", code, msg)
	}
	code, _ = runHook(t, p, hookPayload(t, p.Root, "Write", map[string]any{"file_path": filepath.Join(p.Root, "anything", "a.txt")}))
	if code != 0 {
		t.Errorf("write-any inside the repo: exit %d, want 0", code)
	}
}

// The git folder is never written, whatever the write scope: a hook written
// there would run on the session's next git command.
func TestPathHook_RefusesWritesInTheGitFolder(t *testing.T) {
	p := testPolicy(t)
	p.WriteAny = true
	for _, f := range []string{".git/hooks/pre-push", ".git/config"} {
		code, msg := runHook(t, p, hookPayload(t, p.Root, "Write", map[string]any{"file_path": filepath.Join(p.Root, filepath.FromSlash(f))}))
		if code != 2 || !strings.Contains(msg, "git folder") {
			t.Errorf("Write %s: exit %d (%q), want 2", f, code, msg)
		}
	}
	code, _ := runHook(t, p, hookPayload(t, p.Root, "Write", map[string]any{"file_path": filepath.Join(p.Root, ".github", "x.yml")}))
	if code != 0 {
		t.Errorf("a folder only starting with .git: exit %d, want 0", code)
	}
}

func TestPathHook_EmptyWriteListRefusesEveryEdit(t *testing.T) {
	p := PathPolicy{Root: t.TempDir()}
	code, msg := runHook(t, p, hookPayload(t, p.Root, "Edit", map[string]any{"file_path": filepath.Join(p.Root, "a.go")}))
	if code != 2 || !strings.Contains(msg, "(none") {
		t.Errorf("read-only step edit: exit %d (%q), want 2 naming no paths", code, msg)
	}
}

func TestPathHook_RefusesReadInsideSystemImplementation(t *testing.T) {
	p := testPolicy(t)
	for _, f := range []string{"system/src/Order.java", "db/migrations/V1__init.sql"} {
		code, msg := runHook(t, p, hookPayload(t, p.Root, "Read", map[string]any{"file_path": filepath.Join(p.Root, f)}))
		if code != 2 {
			t.Fatalf("Read %s: exit %d, want 2", f, code)
		}
		if !strings.Contains(msg, "system's implementation") || !strings.Contains(msg, "system/src/api/routes") {
			t.Errorf("Read refusal should say why and name the surface, got %q", msg)
		}
	}
}

func TestPathHook_AllowsReadOutsideSystemPaths(t *testing.T) {
	p := testPolicy(t)
	for _, f := range []string{"system-test/at/OrderTest.java", "README.md", "systemd/x"} {
		code, msg := runHook(t, p, hookPayload(t, p.Root, "Read", map[string]any{"file_path": filepath.Join(p.Root, f)}))
		if code != 0 {
			t.Errorf("Read %s: exit %d (%s), want 0", f, code, msg)
		}
	}
	// Outside the repo (e.g. the reference --add-dir) is not the system.
	code, _ := runHook(t, p, hookPayload(t, p.Root, "Read", map[string]any{"file_path": filepath.Join(filepath.Dir(p.Root), "ref", "a.go")}))
	if code != 0 {
		t.Errorf("Read outside repo: exit %d, want 0", code)
	}
}

func TestPathHook_AllowsSurfaceReadInsideSystem(t *testing.T) {
	p := testPolicy(t)
	for _, f := range []string{"system/src/api/routes/orders.ts", "system/src/ui/pages/Checkout.tsx"} {
		code, msg := runHook(t, p, hookPayload(t, p.Root, "Read", map[string]any{"file_path": filepath.Join(p.Root, f)}))
		if code != 0 {
			t.Errorf("surface Read %s: exit %d (%s), want 0", f, code, msg)
		}
	}
	code, _ := runHook(t, p, hookPayload(t, p.Root, "Grep", map[string]any{"pattern": "x", "path": filepath.Join(p.Root, "system/src/api/routes")}))
	if code != 0 {
		t.Errorf("surface Grep: exit %d, want 0", code)
	}
	code, _ = runHook(t, p, hookPayload(t, p.Root, "Read", map[string]any{"file_path": filepath.Join(p.Root, "system/src/ui/pages/helpers/x.ts")}))
	if code != 2 {
		t.Errorf("non-surface read next to the surface: exit %d, want 2", code)
	}
}

func TestPathHook_SearchReachingSystemIsRefused(t *testing.T) {
	p := testPolicy(t)
	cases := []struct {
		tool  string
		input map[string]any
		want  int
	}{
		{"Grep", map[string]any{"pattern": "x"}, 2}, // cwd = root, an ancestor of system
		{"Glob", map[string]any{"pattern": "**/*.java", "path": filepath.Join(p.Root, "system")}, 2},
		{"Glob", map[string]any{"pattern": filepath.ToSlash(filepath.Join(p.Root, "system")) + "/**"}, 2},
		{"Grep", map[string]any{"pattern": "x", "path": filepath.Join(p.Root, "system-test")}, 0},
		{"Glob", map[string]any{"pattern": "**/*", "path": filepath.Join(p.Root, "system-test", "at")}, 0},
	}
	for _, c := range cases {
		code, msg := runHook(t, p, hookPayload(t, p.Root, c.tool, c.input))
		if code != c.want {
			t.Errorf("%s %v: exit %d (%s), want %d", c.tool, c.input, code, msg, c.want)
		}
	}
}

func TestPathHook_NoDenyListAllowsEveryRead(t *testing.T) {
	p := PathPolicy{Root: t.TempDir(), Write: []string{"system"}}
	code, _ := runHook(t, p, hookPayload(t, p.Root, "Grep", map[string]any{"pattern": "x"}))
	if code != 0 {
		t.Errorf("system-side Grep: exit %d, want 0", code)
	}
}

func TestPathHook_FailsClosed(t *testing.T) {
	p := testPolicy(t)
	for name, payload := range map[string][]byte{
		"not json":     []byte("garbage"),
		"no file_path": hookPayload(t, p.Root, "Edit", map[string]any{}),
		"read no path": hookPayload(t, p.Root, "Read", map[string]any{}),
	} {
		code, msg := runHook(t, p, payload)
		if code != 2 || msg == "" {
			t.Errorf("%s: exit %d (%q), want 2 with a reason", name, code, msg)
		}
	}
	code, _ := runHook(t, PathPolicy{}, hookPayload(t, "/", "Read", map[string]any{"file_path": "/a"}))
	if code != 2 {
		t.Errorf("no root: exit %d, want 2", code)
	}
	code, _ = runHook(t, p, hookPayload(t, p.Root, "Bash", map[string]any{"command": "ls"}))
	if code != 0 {
		t.Errorf("non-file tool: exit %d, want 0", code)
	}
}

func TestHookSettingsJSON_InstallsPreToolUseHook(t *testing.T) {
	p := PathPolicy{Root: "/repo", Write: []string{"system-test/at"}, DenyRead: []string{"system"}, AllowRead: []string{"system/api"}}
	got, err := HookSettingsJSON("/usr/bin/gh-optivem", p)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct{ Type, Command string }
			}
		}
	}
	if err := json.Unmarshal([]byte(got), &s); err != nil {
		t.Fatalf("settings JSON: %v", err)
	}
	if len(s.Hooks.PreToolUse) != 1 || len(s.Hooks.PreToolUse[0].Hooks) != 1 {
		t.Fatalf("want one PreToolUse hook, got %s", got)
	}
	m := s.Hooks.PreToolUse[0]
	for _, tool := range []string{"Edit", "Write", "MultiEdit", "NotebookEdit", "Read", "Glob", "Grep"} {
		if !strings.Contains(m.Matcher, tool) {
			t.Errorf("matcher %q misses %s", m.Matcher, tool)
		}
	}
	want := `"/usr/bin/gh-optivem" agent-hook pretooluse --root "/repo" --write "system-test/at" --deny-read "system" --allow-read "system/api"`
	if m.Hooks[0].Command != want {
		t.Errorf("command:\n got %s\nwant %s", m.Hooks[0].Command, want)
	}
	if _, err := HookSettingsJSON("/bin/x", PathPolicy{Root: "/a$b"}); err == nil {
		t.Error("a shell metacharacter in a path must be refused")
	}
}

func TestBuildPathPolicy(t *testing.T) {
	placeholders := map[string]string{
		"at-test":                  "system-test/at",
		"system-path":              "system",
		"system-db-migration-path": "db/migrations",
	}
	test := Options{RepoPath: "/repo", ScopeRead: []string{"at-test"}, ScopeWrite: []string{"at-test"}, Placeholders: placeholders, SurfaceReadPaths: []string{"system/api"}}
	p, err := buildPathPolicy(test)
	if err != nil {
		t.Fatal(err)
	}
	if p.WriteAny || strings.Join(p.Write, ",") != "system-test/at" {
		t.Errorf("test-side write: %+v", p)
	}
	if strings.Join(p.DenyRead, ",") != "system,db/migrations" || strings.Join(p.AllowRead, ",") != "system/api" {
		t.Errorf("test-side reads: deny %v allow %v", p.DenyRead, p.AllowRead)
	}

	sys := Options{RepoPath: "/repo", ScopeRead: []string{"at-test", "system-path"}, ScopeWrite: []string{"system-path"}, Placeholders: map[string]string{"at-test": "t", "system-path": ""}, SystemSurfacePaths: []string{"backend", "frontend"}}
	p, _ = buildPathPolicy(sys)
	if len(p.DenyRead) != 0 || strings.Join(p.Write, ",") != "backend,frontend" {
		t.Errorf("system-side policy: %+v", p)
	}

	none, _ := buildPathPolicy(Options{RepoPath: "/repo"})
	if !none.WriteAny || len(none.DenyRead) != 0 {
		t.Errorf("no-scope policy: %+v", none)
	}
}

func TestDispatch_PassesHookSettings(t *testing.T) {
	orig := hookExecutable
	hookExecutable = func() (string, error) { return "/bin/gh-optivem", nil }
	t.Cleanup(func() { hookExecutable = orig })

	claudeFake := &fakeClaude{}
	opts := newOpts()
	if _, err := Dispatch(context.Background(), Deps{Claude: claudeFake, Git: &fakeGit{out: [][]byte{[]byte("aaaa\n"), []byte("aaaa\n")}}}, opts); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	got := claudeFake.calls[0].HookSettings
	if !strings.Contains(got, "PreToolUse") || !strings.Contains(got, "agent-hook pretooluse") {
		t.Errorf("HookSettings missing the path hook: %s", got)
	}
}

func TestMaterializeSettings_TempFileOutsideCloneRemovedAfter(t *testing.T) {
	path, cleanup, err := materializeSettings(`{"hooks":{}}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, os.TempDir()) {
		t.Errorf("settings file %s not under the temp dir", path)
	}
	if args := claudeTuningArgs(RunOpts{settingsPath: path}); strings.Join(args, " ") != "--settings "+path {
		t.Errorf("tuning args: %v", args)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("settings file not removed: %v", err)
	}
	if p, _, _ := materializeSettings(""); p != "" {
		t.Errorf("empty settings should write no file, got %s", p)
	}
}

func TestPathHook_CaseInsensitiveMatchesMixedCaseEntries(t *testing.T) {
	orig := caseInsensitivePaths
	caseInsensitivePaths = true
	t.Cleanup(func() { caseInsensitivePaths = orig })

	p := PathPolicy{Root: t.TempDir(), Write: []string{"System-Test/AT"}, DenyRead: []string{"System/Monolith"}}
	code, msg := runHook(t, p, hookPayload(t, p.Root, "Read", map[string]any{"file_path": filepath.Join(p.Root, "System", "Monolith", "Order.java")}))
	if code != 2 {
		t.Errorf("mixed-case denied read: exit %d (%s), want 2", code, msg)
	}
	code, msg = runHook(t, p, hookPayload(t, p.Root, "Edit", map[string]any{"file_path": filepath.Join(p.Root, "System-Test", "AT", "A.java")}))
	if code != 0 {
		t.Errorf("mixed-case allowed edit: exit %d (%s), want 0", code, msg)
	}
}

func TestPathHook_RelativeGlobPatternEscapingIntoSystemIsRefused(t *testing.T) {
	p := testPolicy(t)
	code, msg := runHook(t, p, hookPayload(t, p.Root, "Glob", map[string]any{"pattern": "../system/**/*.java", "path": filepath.Join(p.Root, "tests")}))
	if code != 2 {
		t.Errorf("relative ../system glob: exit %d (%s), want 2", code, msg)
	}
	code, _ = runHook(t, p, hookPayload(t, p.Root, "Glob", map[string]any{"pattern": "../system-test/**/*.java", "path": filepath.Join(p.Root, "tests")}))
	if code != 0 {
		t.Errorf("relative glob outside system: exit %d, want 0", code)
	}
}

func TestHookSettingsJSON_BackslashNeverBreaksQuoting(t *testing.T) {
	got, err := HookSettingsJSON("/bin/x", PathPolicy{Root: `C:\`})
	if err == nil {
		// Windows: slash form, so no backslash can escape the closing quote.
		if strings.Contains(got, `\\"`) || !strings.Contains(got, `C:/`) {
			t.Errorf("trailing backslash not made safe: %s", got)
		}
		return
	}
	if !strings.Contains(err.Error(), "metacharacter") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestBuildPathPolicy_TestSideWithEmptySystemPathFailsLoudly(t *testing.T) {
	opts := Options{RepoPath: "/repo", ScopeRead: []string{"at-test"}, ScopeWrite: []string{"at-test"},
		Placeholders: map[string]string{"at-test": "system-test/at", "system-path": "", "system-db-migration-path": "db"}}
	if _, err := buildPathPolicy(opts); err == nil || !strings.Contains(err.Error(), "system-path") {
		t.Errorf("want a loud error naming system-path, got %v", err)
	}
	opts.SystemSurfacePaths = []string{"backend"}
	p, err := buildPathPolicy(opts)
	if err != nil || strings.Join(p.DenyRead, ",") != "backend,db" {
		t.Errorf("multitier surface: %+v, %v", p, err)
	}
}

// optivem/gh-optivem#338: a `**` segment matches any number of segments
// (none included); `*` stays inside one segment.
func TestGlobMatch_DoubleStar(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"system/**/controller", "system/controller", true},
		{"system/**/controller", "system/a/b/controller", true},
		{"system/**/controller", "system/a/b/service", false},
		{"system/**", "system/a/b.go", true},
		{"**/pages", "frontend/src/pages", true},
		{"**/*.tsx", "a/b/c.tsx", true},
		{"system/*/controller", "system/a/b/controller", false},
		{"system/**/**/x", "system/x", true},
	}
	for _, c := range cases {
		if got := globMatch(c.pattern, c.name); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func TestPathHook_DoubleStarEntries(t *testing.T) {
	root := t.TempDir()
	p := PathPolicy{Root: root, Write: []string{"system-test/**/at"}, DenyRead: []string{"backend"}, AllowRead: []string{"backend/**/controller"}}
	if code, msg := runHook(t, p, hookPayload(t, root, "Read", map[string]any{"file_path": filepath.Join(root, "backend/src/main/shop/controller/OrderController.java")})); code != 0 {
		t.Errorf("surface read through a ** allow entry: exit %d (%s), want 0", code, msg)
	}
	if code, _ := runHook(t, p, hookPayload(t, root, "Read", map[string]any{"file_path": filepath.Join(root, "backend/src/main/shop/service/OrderService.java")})); code != 2 {
		t.Errorf("implementation read: exit %d, want 2", code)
	}
	if code, msg := runHook(t, p, hookPayload(t, root, "Edit", map[string]any{"file_path": filepath.Join(root, "system-test/java/x/at/OrderTest.java")})); code != 0 {
		t.Errorf("edit under a ** write entry: exit %d (%s), want 0", code, msg)
	}
	if code, _ := runHook(t, p, hookPayload(t, root, "Edit", map[string]any{"file_path": filepath.Join(root, "system-test/java/dsl/Order.java")})); code != 2 {
		t.Errorf("edit outside the ** write entry: exit %d, want 2", code)
	}
}

// optivem/gh-optivem#338: a test-side dispatch on the api channel of a
// multitier system is denied the frontend too, not only the backend its
// channel resolves system-path to.
func TestBuildPathPolicy_DeniesEveryTier(t *testing.T) {
	root := t.TempDir()
	opts := Options{RepoPath: root, ScopeRead: []string{"at-test"}, ScopeWrite: []string{"at-test"},
		Placeholders:              map[string]string{"at-test": "system-test/at", "system-path": ""},
		SystemSurfacePaths:        []string{"backend"},
		SystemImplementationPaths: []string{"backend", "frontend"}}
	p, err := buildPathPolicy(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.DenyRead, ","); got != "backend,frontend" {
		t.Errorf("deny-read %q, want backend,frontend", got)
	}
	for _, f := range []string{"backend/src/Service.java", "frontend/src/App.tsx"} {
		if code, _ := runHook(t, p, hookPayload(t, root, "Read", map[string]any{"file_path": filepath.Join(root, f)})); code != 2 {
			t.Errorf("Read %s: exit %d, want 2", f, code)
		}
	}
	// The tier paths alone keep the ban on when system-path resolves to nothing.
	opts.SystemSurfacePaths = nil
	if _, err := buildPathPolicy(opts); err != nil {
		t.Errorf("tier paths given, system-path empty: %v", err)
	}
}

func TestWriteGuardHookSettings(t *testing.T) {
	orig := hookExecutable
	hookExecutable = func() (string, error) { return "/bin/gh-optivem", nil }
	t.Cleanup(func() { hookExecutable = orig })
	root := t.TempDir()
	settings, err := WriteGuardHookSettings(root, []string{"prototype"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{HookCommandName + ` ` + HookSubcommandName, `--write \"prototype\"`, `--root \"` + filepath.ToSlash(root)} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings %s lack %q", settings, want)
		}
	}
	for _, unwanted := range []string{"--write-any", "--deny-read"} {
		if strings.Contains(settings, unwanted) {
			t.Errorf("settings %s carry %s", settings, unwanted)
		}
	}
}
