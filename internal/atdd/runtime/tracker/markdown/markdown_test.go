package markdown

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// ---------------------------------------------------------------------------
// Compile-time interface assertion
// ---------------------------------------------------------------------------

var _ tracker.Tracker = (*Tracker)(nil)

// ---------------------------------------------------------------------------
// Fake GitRunner
// ---------------------------------------------------------------------------

// fakeGit records each invocation. For `mv` it performs the rename on
// the real filesystem so subsequent stats/reads see the moved file —
// the rest of the adapter's logic depends on the file actually being
// where it is supposed to be after the move. Tests that need to
// simulate failure can swap in a `failGit`.
type fakeGit struct {
	t        *testing.T
	boardDir string
	calls    [][]string
}

func newFakeGit(t *testing.T, boardDir string) *fakeGit {
	return &fakeGit{t: t, boardDir: boardDir}
}

func (g *fakeGit) Run(_ context.Context, args ...string) ([]byte, error) {
	g.calls = append(g.calls, append([]string(nil), args...))
	if len(args) >= 1 && args[0] == "mv" && len(args) == 3 {
		src := filepath.Join(g.boardDir, args[1])
		dst := filepath.Join(g.boardDir, args[2])
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := os.Rename(src, dst); err != nil {
			return nil, err
		}
		return nil, nil
	}
	// add / commit / anything else: just record.
	return nil, nil
}

// failGit returns an error for every Run call. Used to exercise the
// error path of SetStatus.
type failGit struct{}

func (failGit) Run(_ context.Context, args ...string) ([]byte, error) {
	return nil, fmt.Errorf("git %s: simulated failure", strings.Join(args, " "))
}

// ---------------------------------------------------------------------------
// Board fixture
// ---------------------------------------------------------------------------

// newBoard builds a board directory tree under t.TempDir() with every
// canonical status subdir and the files declared in items.
// items maps relative paths (under boardDir) to file contents.
func newBoard(t *testing.T, items map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range StatusDirs() {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for rel, body := range items {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	return root
}

// ---------------------------------------------------------------------------
// New
// ---------------------------------------------------------------------------

func TestNew_RejectsEmptyDir(t *testing.T) {
	if _, err := New("", nil); err == nil {
		t.Fatalf("expected error for empty boardDir")
	}
}

func TestNew_RejectsMissingDir(t *testing.T) {
	if _, err := New(filepath.Join(t.TempDir(), "nope"), nil); err == nil {
		t.Fatalf("expected error for missing boardDir")
	}
}

func TestNew_MigratesLegacyStatusDirs(t *testing.T) {
	root := t.TempDir()
	var out strings.Builder
	prev := migrateOut
	migrateOut = &out
	t.Cleanup(func() { migrateOut = prev })

	write := func(rel string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("todo/001-a.md")                // canonical dir absent: renamed
	write("in-progress/002-b.md")         // renamed
	write("in-review-tests/003-c.md")     // renamed
	write("in-review-code/004-d.md")      // canonical dir exists: items moved
	write("development-done/005-e.md")
	write("done/006-f.md") // untouched

	if _, err := New(root, newFakeGit(t, root)); err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, want := range []string{
		"ready/001-a.md", "tests-in-progress/002-b.md", "tests-in-review/003-c.md",
		"development-done/004-d.md", "development-done/005-e.md", "done/006-f.md",
	} {
		if _, err := os.Stat(filepath.Join(root, want)); err != nil {
			t.Errorf("after migration %s: %v", want, err)
		}
	}
	for _, gone := range []string{"todo", "in-progress", "in-review-tests", "in-review-code"} {
		if _, err := os.Stat(filepath.Join(root, gone)); err == nil {
			t.Errorf("legacy directory %s/ still exists", gone)
		}
	}
	if msg := out.String(); !strings.Contains(msg, "todo/ to ready/") || !strings.Contains(msg, "in-review-code/ into development-done/") {
		t.Errorf("migration message missing:\n%s", msg)
	}

	// Second construction is a no-op: nothing left to move, nothing said.
	out.Reset()
	if _, err := New(root, newFakeGit(t, root)); err != nil {
		t.Fatalf("second New: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("second New must be silent, got %q", out.String())
	}
}

func TestNew_MigrationRefusesNameClash(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"in-review-code/a.md", "development-done/a.md"} {
		full := filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte("x"), 0o644)
	}
	prev := migrateOut
	migrateOut = &strings.Builder{}
	t.Cleanup(func() { migrateOut = prev })
	if _, err := New(root, newFakeGit(t, root)); err == nil || !strings.Contains(err.Error(), "exists in both") {
		t.Fatalf("want a name-clash error, got %v", err)
	}
}

func TestNew_RejectsFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "not-a-dir.md")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := New(f, nil); err == nil {
		t.Fatalf("expected error for file path")
	}
}

func TestNew_AcceptsRelativePath(t *testing.T) {
	root := t.TempDir()
	cwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	tr, err := New(".", newFakeGit(t, root))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !filepath.IsAbs(tr.boardDir) {
		t.Errorf("boardDir not absolute: %q", tr.boardDir)
	}
}

// ---------------------------------------------------------------------------
// FindIssue
// ---------------------------------------------------------------------------

func TestFindIssue_ByID(t *testing.T) {
	root := newBoard(t, map[string]string{
		"tests-in-progress/SHOP-7.md": "# Shop seven\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	got, err := tr.FindIssue(context.Background(), "SHOP-7")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if got.ID != "SHOP-7" || got.Title != "Shop seven" {
		t.Errorf("got (%q, %q), want (SHOP-7, Shop seven)", got.ID, got.Title)
	}
}

func TestFindIssue_ByRelPath(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/001-x.md": "# X\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	got, err := tr.FindIssue(context.Background(), filepath.Join("ready", "001-x.md"))
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if got.ID != "001-x" {
		t.Errorf("ID = %q, want 001-x", got.ID)
	}
}

func TestFindIssue_ByAbsolutePath(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/abc.md": "# Abc\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	abs := filepath.Join(root, "ready", "abc.md")
	got, err := tr.FindIssue(context.Background(), abs)
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if got.ID != "abc" {
		t.Errorf("ID = %q", got.ID)
	}
}

func TestFindIssue_NotFound(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/exists.md": "# x\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	if _, err := tr.FindIssue(context.Background(), "nope"); err == nil {
		t.Fatalf("expected error for missing ID")
	}
}

func TestFindIssue_RejectsEmptyInput(t *testing.T) {
	root := newBoard(t, nil)
	tr, _ := New(root, newFakeGit(t, root))
	if _, err := tr.FindIssue(context.Background(), ""); err == nil {
		t.Fatalf("expected error for empty input")
	}
}

// ---------------------------------------------------------------------------
// SetStatus
// ---------------------------------------------------------------------------

func TestSetStatus_GitMvBetweenStatusDirs(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/123.md": "# story\n",
	})
	gg := newFakeGit(t, root)
	tr, _ := New(root, gg)

	src := filepath.Join(root, "ready", "123.md")
	if err := tr.SetStatus(context.Background(), src, tracker.StatusTestsInProgress); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	if len(gg.calls) != 1 {
		t.Fatalf("expected 1 git call, got %d: %v", len(gg.calls), gg.calls)
	}
	wantArgs := []string{"mv",
		filepath.Join("ready", "123.md"),
		filepath.Join("tests-in-progress", "123.md"),
	}
	if strings.Join(gg.calls[0], "\x00") != strings.Join(wantArgs, "\x00") {
		t.Errorf("git argv = %v\nwant %v", gg.calls[0], wantArgs)
	}
	// Side-effect: the file ended up where we asked.
	if _, err := os.Stat(filepath.Join(root, "tests-in-progress", "123.md")); err != nil {
		t.Errorf("file not at destination: %v", err)
	}
}

func TestSetStatus_CreatesStatusDirOnDemand(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ready"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ready", "x.md"), []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gg := newFakeGit(t, root)
	tr, _ := New(root, gg)
	src := filepath.Join(root, "ready", "x.md")
	if err := tr.SetStatus(context.Background(), src, tracker.StatusTestsInReview); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	dst := filepath.Join(root, "tests-in-review", "x.md")
	if _, err := os.Stat(dst); err != nil {
		t.Errorf("expected file at %s: %v", dst, err)
	}
}

// TestSetStatus_EveryStatus moves a ticket through every canonical status,
// each into its own folder (optivem/gh-optivem#389).
func TestSetStatus_EveryStatus(t *testing.T) {
	root := newBoard(t, map[string]string{"backlog/x.md": "# x\n"})
	tr, _ := New(root, newFakeGit(t, root))
	cur := filepath.Join(root, "backlog", "x.md")
	for _, status := range tracker.Statuses {
		if err := tr.SetStatus(context.Background(), cur, status); err != nil {
			t.Fatalf("SetStatus(%q): %v", status, err)
		}
		cur = filepath.Join(root, statusDirName(status), "x.md")
		if _, err := os.Stat(cur); err != nil {
			t.Fatalf("%s: file not in its folder: %v", status, err)
		}
		got, err := tr.ListByStatus(context.Background(), status)
		if err != nil || len(got) != 1 || got[0].Handle != cur {
			t.Fatalf("ListByStatus(%q) = %v, %v; want the moved ticket", status, got, err)
		}
	}
}

// TestSetStatus_RejectsRetiredNames: the old names are an error naming the
// canonical statuses, and nothing moves.
func TestSetStatus_RejectsRetiredNames(t *testing.T) {
	root := newBoard(t, map[string]string{"ready/x.md": "# x\n"})
	gg := newFakeGit(t, root)
	tr, _ := New(root, gg)
	for _, old := range []string{"Todo", "In progress", "In review", "In review (tests)", "In review (code)", "Shipped"} {
		err := tr.SetStatus(context.Background(), filepath.Join(root, "ready", "x.md"), old)
		if !errors.Is(err, tracker.ErrUnknownStatus) || !strings.Contains(err.Error(), `"Tests In Review"`) {
			t.Errorf("SetStatus(%q): want ErrUnknownStatus naming the new statuses, got %v", old, err)
		}
		if _, err := tr.ListByStatus(context.Background(), old); !errors.Is(err, tracker.ErrUnknownStatus) {
			t.Errorf("ListByStatus(%q): want ErrUnknownStatus, got %v", old, err)
		}
	}
	if len(gg.calls) != 0 {
		t.Errorf("git calls = %v, want none", gg.calls)
	}
}

func TestSetStatus_NoopWhenAlreadyInTargetStatus(t *testing.T) {
	root := newBoard(t, map[string]string{
		"code-in-progress/y.md": "# y\n",
	})
	gg := newFakeGit(t, root)
	tr, _ := New(root, gg)
	src := filepath.Join(root, "code-in-progress", "y.md")
	if err := tr.SetStatus(context.Background(), src, "code in progress"); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	if len(gg.calls) != 0 {
		t.Errorf("expected 0 git calls when src==dst, got %d: %v", len(gg.calls), gg.calls)
	}
}

func TestSetStatus_RejectsEmptyInputs(t *testing.T) {
	root := newBoard(t, map[string]string{"ready/x.md": "# x\n"})
	tr, _ := New(root, newFakeGit(t, root))
	if err := tr.SetStatus(context.Background(), "", tracker.StatusReady); err == nil {
		t.Errorf("expected error for empty handle")
	}
	if err := tr.SetStatus(context.Background(), filepath.Join(root, "ready", "x.md"), ""); err == nil {
		t.Errorf("expected error for empty status")
	}
}

func TestSetStatus_GitFailureWraps(t *testing.T) {
	root := newBoard(t, map[string]string{"ready/x.md": "# x\n"})
	tr, _ := New(root, failGit{})
	err := tr.SetStatus(context.Background(),
		filepath.Join(root, "ready", "x.md"), "Done")
	if err == nil {
		t.Fatalf("expected wrapped git error")
	}
	if !strings.Contains(err.Error(), "git mv") {
		t.Errorf("error did not wrap git mv: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Verify
// ---------------------------------------------------------------------------

func TestVerify_HappyPath(t *testing.T) {
	root := newBoard(t, nil) // newBoard creates every canonical dir
	tr, _ := New(root, newFakeGit(t, root))
	if err := tr.Verify(context.Background()); err != nil {
		t.Errorf("Verify: %v", err)
	}
}

func TestVerify_ReportsMissingDirs(t *testing.T) {
	// Bare empty dir — none of the canonical subdirs exist.
	root := t.TempDir()
	tr, _ := New(root, newFakeGit(t, root))
	err := tr.Verify(context.Background())
	if !errors.Is(err, ErrBoardDirMissing) {
		t.Fatalf("expected ErrBoardDirMissing, got %v", err)
	}
	for _, want := range []string{"backlog", "in-refinement", "ready", "tests-in-progress", "tests-in-review",
		"tests-approved", "code-in-progress", "development-done", "in-acceptance", "done"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error did not name %q: %v", want, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Classify
// ---------------------------------------------------------------------------

func TestClassify_FrontmatterTypeWins(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/x.md": "---\ntype: bug\nowner: alice\n---\n\n# Title\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	got, err := tr.FindIssue(context.Background(), "x")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	kind, ok, err := tr.Classify(context.Background(), got)
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if kind != "bug" || !ok {
		t.Errorf("got (%q, %v), want (bug, true)", kind, ok)
	}
}

func TestClassify_FilenameHeuristic(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/feature-add-cart.md": "# Add cart\n",
		"ready/bug-login.md":        "# Login\n",
		"ready/random-thing.md":     "# Random\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	cases := []struct {
		id     string
		wantK  string
		wantOK bool
	}{
		{"feature-add-cart", "feature", false},
		{"bug-login", "bug", false},
		{"random-thing", "", false}, // not in knownKinds
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			issue, err := tr.FindIssue(context.Background(), c.id)
			if err != nil {
				t.Fatalf("FindIssue: %v", err)
			}
			k, ok, err := tr.Classify(context.Background(), issue)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if k != c.wantK || ok != c.wantOK {
				t.Errorf("got (%q, %v), want (%q, %v)", k, ok, c.wantK, c.wantOK)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Subtypes
// ---------------------------------------------------------------------------

func TestSubtypes_FrontmatterPresent(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/x.md": "---\ntype: task\nsubtype: system-interface-redesign\n---\n\n# Title\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	issue, err := tr.FindIssue(context.Background(), "x")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	subs, err := tr.Subtypes(context.Background(), issue)
	if err != nil {
		t.Fatalf("Subtypes: %v", err)
	}
	if len(subs) != 1 || subs[0] != "system-interface-redesign" {
		t.Errorf("got %v, want [system-interface-redesign]", subs)
	}
}

func TestSubtypes_FrontmatterAbsent(t *testing.T) {
	root := newBoard(t, map[string]string{
		"ready/x.md": "---\ntype: task\n---\n\n# Title\n",
	})
	tr, _ := New(root, newFakeGit(t, root))
	issue, err := tr.FindIssue(context.Background(), "x")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	subs, err := tr.Subtypes(context.Background(), issue)
	if err != nil {
		t.Fatalf("Subtypes: %v", err)
	}
	if subs != nil {
		t.Errorf("got %v, want nil (no subtype declared)", subs)
	}
}

// ---------------------------------------------------------------------------
// ReadBody
// ---------------------------------------------------------------------------

func TestReadBody_ReturnsRawFileVerbatim(t *testing.T) {
	body := "# Title\n\n## Description\n\nthe description\n\n## Checklist\n\n- [ ] step\n"
	root := newBoard(t, map[string]string{"ready/x.md": body})
	tr, _ := New(root, newFakeGit(t, root))
	issue, err := tr.FindIssue(context.Background(), "x")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	got, err := tr.ReadBody(context.Background(), issue)
	if err != nil {
		t.Fatalf("ReadBody: %v", err)
	}
	if got != body {
		t.Errorf("ReadBody: got %q, want %q (verbatim, including H1 title)", got, body)
	}
}

// ---------------------------------------------------------------------------
// Lower-level helpers
// ---------------------------------------------------------------------------

func TestStatusDirName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Ready", "ready"},
		{"Tests In Progress", "tests-in-progress"},
		{"In Acceptance", "in-acceptance"},
		{"Done", "done"},
		{"  Mixed CASE Name  ", "mixed-case-name"},
	}
	for _, c := range cases {
		if got := statusDirName(c.in); got != c.want {
			t.Errorf("statusDirName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFrontmatterType(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"present", "---\ntype: feature\n---\n\nbody", "feature"},
		{"with other fields", "---\nowner: bob\ntype: bug\nweight: 3\n---\n", "bug"},
		{"no frontmatter", "# Title\ntype: bug\nbody\n", ""},
		{"frontmatter without type", "---\nowner: bob\n---\nbody\n", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := frontmatterType(c.in); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestWriteBody_RewritesFile(t *testing.T) {
	root := newBoard(t, map[string]string{"ready/x.md": "# Title\n\n## Description\n\nd\n"})
	tr, _ := New(root, newFakeGit(t, root))
	issue, err := tr.FindIssue(context.Background(), "x")
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	body := "# Title\n\n## Description\n\nd\n\n## Use Case Criteria\n\n- UC-001.1\n"
	if err := tr.WriteBody(context.Background(), issue, body); err != nil {
		t.Fatalf("WriteBody: %v", err)
	}
	got, err := tr.ReadBody(context.Background(), issue)
	if err != nil || got != body {
		t.Fatalf("ReadBody after WriteBody = %q, %v; want %q", got, err, body)
	}
}

func TestWriteBody_MissingFileFailsLoudly(t *testing.T) {
	root := newBoard(t, map[string]string{})
	tr, _ := New(root, newFakeGit(t, root))
	if err := tr.WriteBody(context.Background(), tracker.Issue{Handle: root + "/ready/missing.md"}, "x"); err == nil {
		t.Fatal("WriteBody on a missing file: want an error")
	}
}

// ---------------------------------------------------------------------------
// Claim (optivem/gh-optivem#390)
// ---------------------------------------------------------------------------

// A file in the from folder is `git mv`ed to the to folder.
func TestClaim_GitMvFromTheFromFolder(t *testing.T) {
	root := newBoard(t, map[string]string{"ready/142.md": "# story\n"})
	gg := newFakeGit(t, root)
	tr, _ := New(root, gg)
	if err := tr.Claim(context.Background(), filepath.Join(root, "ready", "142.md"), tracker.StatusReady, tracker.StatusTestsInProgress); err != nil {
		t.Fatal(err)
	}
	want := []string{"mv", filepath.Join("ready", "142.md"), filepath.Join("tests-in-progress", "142.md")}
	if len(gg.calls) != 1 || strings.Join(gg.calls[0], "\x00") != strings.Join(want, "\x00") {
		t.Errorf("git calls = %v, want %v", gg.calls, want)
	}
}

// A file no longer in the from folder is not moved: the error names the
// ticket, the folder it is in and the status expected.
func TestClaim_FileNotInFromFolderFails(t *testing.T) {
	root := newBoard(t, map[string]string{"tests-in-progress/142.md": "# story\n"})
	gg := newFakeGit(t, root)
	tr, _ := New(root, gg)
	// The handle still points where the run found the ticket.
	err := tr.Claim(context.Background(), filepath.Join(root, "ready", "142.md"), tracker.StatusReady, tracker.StatusTestsInProgress)
	if !errors.Is(err, tracker.ErrClaimLost) || !strings.Contains(err.Error(), "142 is Tests In Progress, expected Ready: another run may have claimed it") {
		t.Fatalf("err = %v, want the lost claim", err)
	}
	if len(gg.calls) != 0 {
		t.Errorf("git calls = %v, want none", gg.calls)
	}
}

// racingGit moves the file to another folder instead of the requested one, as
// if another run won the race between the check and the move.
type racingGit struct{ boardDir, elsewhere string }

func (g racingGit) Run(_ context.Context, args ...string) ([]byte, error) {
	src := filepath.Join(g.boardDir, args[1])
	return nil, os.Rename(src, filepath.Join(g.boardDir, g.elsewhere, filepath.Base(src)))
}

// After the move the file must be in the to folder; the re-read catches a
// race the check could not.
func TestClaim_RaceCaughtOnTheReRead(t *testing.T) {
	root := newBoard(t, map[string]string{"backlog/7.md": "# idea\n"})
	tr, _ := New(root, racingGit{boardDir: root, elsewhere: "ready"})
	err := tr.Claim(context.Background(), filepath.Join(root, "backlog", "7.md"), tracker.StatusBacklog, tracker.StatusInRefinement)
	if !errors.Is(err, tracker.ErrClaimLost) || !strings.Contains(err.Error(), "7 is Ready, expected In Refinement") {
		t.Fatalf("err = %v, want the race caught on the re-read", err)
	}
}

// A markdown board never holds a regression bug (they are filed on GitHub
// only), so it reports none and new story work stays open
// (optivem/gh-optivem#395).
func TestOpenRegressions_MarkdownHasNone(t *testing.T) {
	tr, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	open, err := tracker.OpenRegressions(context.Background(), tr)
	if err != nil || len(open) != 0 {
		t.Fatalf("OpenRegressions = %v, %v, want none", open, err)
	}
}
