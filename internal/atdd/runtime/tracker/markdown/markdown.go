// Package markdown implements tracker.Tracker against a local board
// laid out as a tree of `<board>/<status>/<id>.md` files. It is the
// escape hatch for operators who can't reach GitHub — air-gapped
// workshops, GitHub outages, or just exercising the pipeline offline.
//
// Layout:
//
//	<boardDir>/
//	  backlog/
//	  in-refinement/
//	  ready/
//	  tests-in-progress/
//	  tests-in-review/
//	  tests-approved/
//	  code-in-progress/
//	  development-done/
//	  in-acceptance/
//	  done/
//
// The directories are the canonical tracker statuses (the same
// vocabulary as the GitHub tracker), lowercased with hyphens.
// Directories named after the retired vocabulary are moved once, with a
// message, when the tracker is constructed (see migrateLegacyDirs).
//
// The status column an item sits in is determined by its directory.
// SetStatus performs a `git mv` between status dirs; reorderings
// happen in the user's editor by renaming files. Verify checks the
// canonical dirs exist; other dirs are created on demand.
//
// Issue.ID is the filename without `.md`. Issue.Title is the file's
// first `# H1` heading with a filename fallback. Issue.URL is "" —
// markdown items aren't URL-addressable from the public web; the
// adapter routes everything through file paths. Issue.Handle is the
// absolute file path the item was found at; it stays valid after a status
// move, which only changes the folder (see current).
//
// All git mutations go through a GitRunner — the default shells out to
// the real `git` CLI; tests inject a fake.
package markdown

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/internal/parse"
)

// ---------------------------------------------------------------------------
// Public types
// ---------------------------------------------------------------------------

// Tracker is the markdown adapter's implementation of tracker.Tracker.
// Constructed via New with a board root directory and an optional
// GitRunner. The board root may be a relative path; it is resolved to
// an absolute path during New so subsequent calls don't depend on the
// process's working directory.
type Tracker struct {
	boardDir string
	git      GitRunner
}

// GitRunner runs `git` against the board directory. The default
// implementation is execGit, which shells out to the real `git` CLI
// with the board directory as -C. Tests inject fakes to avoid
// requiring git to be installed and to assert argv.
type GitRunner interface {
	// Run executes `git <args...>` with the working directory set to
	// the board root. Output is returned verbatim on success; on
	// failure, the returned error includes the trimmed stderr so
	// callers see "fatal: …" or "error: …" directly.
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

// ErrBoardDirMissing is returned by Verify when one of the canonical
// status subdirectories (see StatusDirs) is absent. Surfaced by preflight so the operator sees "create the
// board dirs first" rather than a downstream "no such file" deep in
// the pipeline.
var ErrBoardDirMissing = errors.New("markdown: board directory missing required subdir")

// ---------------------------------------------------------------------------
// Canonical statuses
// ---------------------------------------------------------------------------

// StatusDirs returns the board's status directories, one per canonical
// tracker status in flow order (optivem/gh-optivem#389): "backlog",
// "selection-in-review", "selected", ..., "done". Verify requires those of
// RequiredStatusDirs to exist.
func StatusDirs() []string {
	dirs := make([]string, len(tracker.Statuses))
	for i, s := range tracker.Statuses {
		dirs[i] = statusDirName(s)
	}
	return dirs
}

// RequiredStatusDirs are the status directories a board must have: every one but
// those of the optional design review (tracker.DesignStatuses), so a board made
// before it still works. A missing one is an empty column until SetStatus
// creates it.
func RequiredStatusDirs() []string {
	var dirs []string
	for _, s := range tracker.Statuses {
		if !slices.Contains(tracker.DesignStatuses, s) {
			dirs = append(dirs, statusDirName(s))
		}
	}
	return dirs
}

// statusDir is the directory of a canonical tracker status (matched
// case-insensitively); anything else, the retired names included, is
// tracker.ErrUnknownStatus naming the canonical ones.
func statusDir(status string) (string, error) {
	c, err := tracker.Canonical(status)
	if err != nil {
		return "", fmt.Errorf("markdown: %w", err)
	}
	return statusDirName(c), nil
}

// statusDirName turns a canonical status name into its directory form:
// lowercase, spaces to hyphens ("Tests In Review" is "tests-in-review").
func statusDirName(status string) string {
	return tracker.Slug(status)
}

// ---------------------------------------------------------------------------
// Constructor
// ---------------------------------------------------------------------------

// New constructs a markdown.Tracker bound to the given board root.
// boardDir must point at a directory that exists; the canonical
// status subdirectories underneath it are checked separately by
// Verify (or auto-created by SetStatus on first use). git==nil falls
// back to the real `git` CLI via execGit.
func New(boardDir string, git GitRunner) (*Tracker, error) {
	if boardDir == "" {
		return nil, fmt.Errorf("markdown: boardDir is required")
	}
	abs, err := filepath.Abs(boardDir)
	if err != nil {
		return nil, fmt.Errorf("markdown: resolve boardDir: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("markdown: boardDir %q: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("markdown: boardDir %q is not a directory", abs)
	}
	if git == nil {
		git = execGit{dir: abs}
	}
	return &Tracker{boardDir: abs, git: git}, nil
}

// legacyStatusDirs maps the retired status directory names to the
// canonical directory their items move to: the first board layout's names,
// then the statuses renamed for the story flow (tracker.RenamedStatuses,
// optivem/gh-optivem#468).
var legacyStatusDirs = func() []struct{ legacy, canonical string } {
	dirs := []struct{ legacy, canonical string }{
		{"todo", statusDirName(tracker.StatusAcceptanceCriteriaApproved)},
		{"in-progress", statusDirName(tracker.StatusAcceptanceTestsInProgress)},
		{"in-review-tests", statusDirName(tracker.StatusAcceptanceTestsInReview)},
		{"in-review-code", statusDirName(tracker.StatusDevelopmentDone)},
	}
	for _, r := range tracker.RenamedStatuses {
		dirs = append(dirs, struct{ legacy, canonical string }{statusDirName(r.Old), statusDirName(r.New)})
	}
	return dirs
}()

// MigrateStatuses moves the items of the board at boardDir out of every
// retired status directory (legacyStatusDirs: Ready, Tests In Review, ...)
// into its canonical one, announces each move on out and returns how many
// items moved. Only this writing command moves files, never New, so a
// read-only command (Verify, doctor, preflight) leaves the board alone and
// Verify reports the legacy folders instead. Inside a git work tree each move
// is staged, so a later SetStatus (`git mv`) on a migrated item succeeds. A
// second run moves nothing. An item whose name already exists in the
// canonical directory is an error (nothing is overwritten).
func MigrateStatuses(boardDir string, out io.Writer) (int, error) {
	return migrateBoard(boardDir, out)
}

// migrateBoard moves the retired status directories into their canonical
// ones, then creates every canonical status directory still missing (each
// with a .gitkeep so git keeps it), so an old board passes Verify.
func migrateBoard(boardDir string, out io.Writer) (int, error) {
	moved, err := migrateLegacyDirs(boardDir, out)
	if err != nil {
		return moved, err
	}
	return moved, ensureStatusDirs(boardDir, out)
}

// stageMove records the move of a legacy status directory into its canonical
// one in git's index (the new path added, the old path removed), so the moved
// items count as tracked and a later `git mv` of one of them works. It does
// nothing outside a git work tree, and for paths git never tracked.
func stageMove(boardDir, legacy, canonical string) error {
	g := execGit{dir: boardDir}
	ctx := context.Background()
	if out, err := g.Run(ctx, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(string(out)) != "true" {
		return nil
	}
	if _, err := g.Run(ctx, "add", "-A", "--", canonical); err != nil {
		return fmt.Errorf("markdown: stage %s/: %w", canonical, err)
	}
	if _, err := g.Run(ctx, "rm", "-r", "-q", "--cached", "--ignore-unmatch", "--", legacy); err != nil {
		return fmt.Errorf("markdown: stage removal of %s/: %w", legacy, err)
	}
	return nil
}

// ensureStatusDirs creates each canonical status directory (StatusDirs) that
// is absent, with a .gitkeep placeholder, and announces it on out. A board
// that already has them all is left untouched.
func ensureStatusDirs(boardDir string, out io.Writer) error {
	for _, d := range StatusDirs() {
		p := filepath.Join(boardDir, d)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			continue
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			return fmt.Errorf("markdown: create status directory %s/: %w", d, err)
		}
		if err := os.WriteFile(filepath.Join(p, ".gitkeep"), nil, 0o644); err != nil {
			return fmt.Errorf("markdown: create %s/.gitkeep: %w", d, err)
		}
		fmt.Fprintf(out, "markdown board: created status directory %s/\n", d)
	}
	return nil
}

// migrateLegacyDirs moves the items of each retired status directory
// into its canonical directory, once, and removes the emptied legacy
// directory. Each move is announced on out and the moved items counted. An
// item whose name already exists in the canonical directory is an error
// (nothing is overwritten).
func migrateLegacyDirs(boardDir string, out io.Writer) (int, error) {
	moved := 0
	for _, m := range legacyStatusDirs {
		src := filepath.Join(boardDir, m.legacy)
		if info, err := os.Stat(src); err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return moved, fmt.Errorf("markdown: migrate %s/: %w", m.legacy, err)
		}
		dst := filepath.Join(boardDir, m.canonical)
		if _, err := os.Stat(dst); err != nil {
			if err := os.Rename(src, dst); err != nil {
				return moved, fmt.Errorf("markdown: migrate %s/ to %s/: %w", m.legacy, m.canonical, err)
			}
			moved += len(entries)
			if err := stageMove(boardDir, m.legacy, m.canonical); err != nil {
				return moved, err
			}
			fmt.Fprintf(out, "markdown board: renamed status directory %s/ to %s/ (canonical status names)\n", m.legacy, m.canonical)
			continue
		}
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(dst, e.Name())); err == nil {
				return moved, fmt.Errorf("markdown: migrate %s/ to %s/: %s exists in both; move it by hand", m.legacy, m.canonical, e.Name())
			}
		}
		for _, e := range entries {
			if err := os.Rename(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return moved, fmt.Errorf("markdown: migrate %s/%s: %w", m.legacy, e.Name(), err)
			}
			moved++
		}
		if err := os.Remove(src); err != nil {
			return moved, fmt.Errorf("markdown: remove emptied %s/: %w", m.legacy, err)
		}
		if err := stageMove(boardDir, m.legacy, m.canonical); err != nil {
			return moved, err
		}
		fmt.Fprintf(out, "markdown board: moved %d item(s) from status directory %s/ into %s/ (canonical status names)\n", len(entries), m.legacy, m.canonical)
	}
	return moved, nil
}

// ---------------------------------------------------------------------------
// Tracker interface — workflow
// ---------------------------------------------------------------------------

// FindIssue accepts either an ID (filename sans `.md`, e.g.
// "001-add-cart") or a file path (absolute or relative to the board
// root). When an ID is supplied, every status directory is walked
// looking for a matching file. Returns an error wrapping the input
// when no file matches.
func (t *Tracker) FindIssue(_ context.Context, idOrPath string) (tracker.Issue, error) {
	if idOrPath == "" {
		return tracker.Issue{}, fmt.Errorf("markdown: FindIssue requires an ID or path")
	}
	// Path form: contains a separator or ends in .md.
	if strings.ContainsAny(idOrPath, `/\`) || strings.HasSuffix(idOrPath, ".md") {
		abs := idOrPath
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(t.boardDir, idOrPath)
		}
		abs = filepath.Clean(abs)
		if _, err := os.Stat(abs); err != nil {
			return tracker.Issue{}, fmt.Errorf("markdown: file %q: %w", idOrPath, err)
		}
		return t.issueFromFile(abs)
	}
	// ID form: walk the board for a matching filename.
	target := idOrPath + ".md"
	entries, err := os.ReadDir(t.boardDir)
	if err != nil {
		return tracker.Issue{}, fmt.Errorf("markdown: read board dir: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := filepath.Join(t.boardDir, e.Name(), target)
		if _, err := os.Stat(candidate); err == nil {
			return t.issueFromFile(candidate)
		}
	}
	return tracker.Issue{}, fmt.Errorf("markdown: issue %q not found under %s", idOrPath, t.boardDir)
}

// SetStatus moves the file identified by handle into the directory
// matching the requested status. The destination directory is created
// on demand. The move uses `git mv` so the rename is recorded as a
// rename (preserving history) and lands in the staged tree; the
// operator commits at their cadence.
func (t *Tracker) SetStatus(ctx context.Context, handle, status string) error {
	if handle == "" {
		return fmt.Errorf("markdown: handle is required")
	}
	dir, err := statusDir(status)
	if err != nil {
		return err
	}
	src, err := filepath.Abs(t.current(handle))
	if err != nil {
		return fmt.Errorf("markdown: resolve handle: %w", err)
	}
	dstDir := filepath.Join(t.boardDir, dir)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return fmt.Errorf("markdown: mkdir %s: %w", dstDir, err)
	}
	dst := filepath.Join(dstDir, filepath.Base(src))
	if src == dst {
		return nil
	}
	srcRel, err := filepath.Rel(t.boardDir, src)
	if err != nil {
		return fmt.Errorf("markdown: relpath src: %w", err)
	}
	dstRel, err := filepath.Rel(t.boardDir, dst)
	if err != nil {
		return fmt.Errorf("markdown: relpath dst: %w", err)
	}
	if _, err := t.git.Run(ctx, "mv", srcRel, dstRel); err != nil {
		return fmt.Errorf("markdown: git mv %s %s: %w", srcRel, dstRel, err)
	}
	return nil
}

// OpenRegressions reports the open regression bugs of a markdown board: none,
// definitively. A regression bug is filed only by `gh optivem tickets
// acceptance fail`, which works on GitHub issues alone
// (optivem/gh-optivem#394), so a markdown board never holds one; reporting
// none keeps new story work open on markdown boards (optivem/gh-optivem#395).
func (t *Tracker) OpenRegressions(_ context.Context) ([]tracker.Issue, error) {
	return nil, nil
}

// Claim moves the file identified by handle from the from folder to the to
// folder, only if it is still in the from folder (optivem/gh-optivem#390): the
// claim is a `git mv` out of from. A file no longer there (another run moved
// it) is not moved and the call fails with tracker.ClaimLostError naming the
// folder it is in now; after the move the file must be in the to folder.
func (t *Tracker) Claim(ctx context.Context, handle, from, to string) error {
	if handle == "" {
		return fmt.Errorf("markdown: handle is required")
	}
	fromC, err := tracker.Canonical(from)
	if err != nil {
		return fmt.Errorf("markdown: claim from: %w", err)
	}
	toC, err := tracker.Canonical(to)
	if err != nil {
		return fmt.Errorf("markdown: claim to: %w", err)
	}
	abs, err := filepath.Abs(handle)
	if err != nil {
		return fmt.Errorf("markdown: resolve handle: %w", err)
	}
	name := filepath.Base(abs)
	ticket := strings.TrimSuffix(name, ".md")
	src := filepath.Join(t.boardDir, statusDirName(fromC), name)
	if _, err := os.Stat(src); err != nil {
		return tracker.ClaimLostError(ticket, t.statusOfFile(name), fromC)
	}
	if err := t.SetStatus(ctx, src, toC); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(t.boardDir, statusDirName(toC), name)); err != nil {
		return tracker.ClaimLostError(ticket, t.statusOfFile(name), toC)
	}
	return nil
}

// statusOfFile is the canonical status whose folder holds the file name, or
// "not on the board" when no status folder does.
func (t *Tracker) statusOfFile(name string) string {
	for _, s := range tracker.Statuses {
		if _, err := os.Stat(filepath.Join(t.boardDir, statusDirName(s), name)); err == nil {
			return s
		}
	}
	return "not on the board"
}

// BoardDir is the absolute board root.
func (t *Tracker) BoardDir() string { return t.boardDir }

// Verify checks that the board root contains a directory for every
// required status (RequiredStatusDirs) and no retired status folder, which it
// reports (it never moves anything). Each missing dir is reported with its full
// path so the operator can mkdir the exact thing the adapter wants.
func (t *Tracker) Verify(_ context.Context) error {
	var legacy []string
	for _, m := range legacyStatusDirs {
		if info, err := os.Stat(filepath.Join(t.boardDir, m.legacy)); err == nil && info.IsDir() {
			legacy = append(legacy, m.legacy+"/ (now "+m.canonical+"/)")
		}
	}
	if len(legacy) > 0 {
		return fmt.Errorf("%w: legacy status folders %s under %s; run `gh optivem migrate statuses` to move them",
			ErrBoardDirMissing, strings.Join(legacy, ", "), t.boardDir)
	}
	var missing []string
	for _, d := range RequiredStatusDirs() {
		p := filepath.Join(t.boardDir, d)
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			missing = append(missing, d)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s (under %s)",
			ErrBoardDirMissing,
			strings.Join(missing, ", "),
			t.boardDir,
		)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Tracker interface — inspection / mutation
// ---------------------------------------------------------------------------

// Classify reads the file at i.Handle and returns its declared ticket
// kind. Source of truth is a YAML-ish frontmatter `type: <value>`
// field at the top of the file; the lowercased value is returned with
// confident=true. When no frontmatter type is present, a filename
// heuristic checks the prefix before the first `-` against a known
// set (feature, bug, story, task, techdebt) — matches return
// (kind, false); non-matches return ("", false).
func (t *Tracker) Classify(_ context.Context, i tracker.Issue) (string, bool, error) {
	body, err := os.ReadFile(t.current(i.Handle))
	if err != nil {
		return "", false, fmt.Errorf("markdown: read %q: %w", i.Handle, err)
	}
	if k := frontmatterType(string(body)); k != "" {
		return strings.ToLower(k), true, nil
	}
	if k := filenameKindHeuristic(i.Handle); k != "" {
		return k, false, nil
	}
	return "", false, nil
}

// Subtypes reads the YAML frontmatter `subtype:` field at the top of
// the file and returns its value as a single-element slice (or empty
// when no frontmatter or no `subtype:` line). Markdown files declare
// at most one subtype, so the slice never has 2+ elements — the
// returned shape matches the github adapter's contract anyway so
// callers don't branch on backend.
func (t *Tracker) Subtypes(_ context.Context, i tracker.Issue) ([]string, error) {
	body, err := os.ReadFile(t.current(i.Handle))
	if err != nil {
		return nil, fmt.Errorf("markdown: read %q: %w", i.Handle, err)
	}
	v := frontmatterSubtype(string(body))
	if v == "" {
		return nil, nil
	}
	return []string{v}, nil
}

// ReadBody returns the ticket file's raw contents verbatim — the source
// intake.Parse needs to enforce the closed-section whitelist. The file's
// leading H1 title is part of the body; intake.Parse tolerates a depth-1
// heading outside the canonical sections, so the title does not read as stray.
func (t *Tracker) ReadBody(_ context.Context, i tracker.Issue) (string, error) {
	body, err := os.ReadFile(t.current(i.Handle))
	if err != nil {
		return "", fmt.Errorf("markdown: read %q: %w", i.Handle, err)
	}
	return string(body), nil
}

// WriteBody rewrites the item's file with body, keeping the file's mode.
// The body is the whole file (ReadBody's counterpart), so the H1 title and
// any frontmatter the caller read back are preserved.
func (t *Tracker) WriteBody(_ context.Context, i tracker.Issue, body string) error {
	path := t.current(i.Handle)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("markdown: write %q: %w", i.Handle, err)
	}
	if err := os.WriteFile(path, []byte(body), info.Mode().Perm()); err != nil {
		return fmt.Errorf("markdown: write %q: %w", i.Handle, err)
	}
	return nil
}

// CreateIssue files n as a new file in the board's backlog/ directory (the
// status a filed ticket starts in), named `<NNN>-<slug>.md` with NNN one past
// the highest numeric prefix on the board, and stages it with `git add` so a
// later SetStatus can `git mv` it. The file carries frontmatter `type:` and
// `subtype:`, the title as its H1, then n.Body. near is unused: a markdown
// tracker has one board. With n.Key set, an open file (any directory but
// done/) of the same subtype whose title or body names the key is returned
// instead.
func (t *Tracker) CreateIssue(ctx context.Context, _ string, n tracker.NewIssue) (tracker.Issue, bool, error) {
	if strings.TrimSpace(n.Title) == "" {
		return tracker.Issue{}, false, fmt.Errorf("markdown: CreateIssue requires a title")
	}
	files, err := t.boardFiles()
	if err != nil {
		return tracker.Issue{}, false, err
	}
	if n.Key != "" {
		mentions := tracker.MentionRE(n.Key)
		for _, f := range files {
			if filepath.Base(filepath.Dir(f)) == statusDirName(tracker.StatusDone) {
				continue
			}
			body, err := os.ReadFile(f)
			if err != nil {
				return tracker.Issue{}, false, fmt.Errorf("markdown: read %q: %w", f, err)
			}
			if !strings.EqualFold(frontmatterSubtype(string(body)), n.Subtype) || !mentions.Match(body) {
				continue
			}
			i, err := t.issueFromFile(f)
			return i, false, err
		}
	}
	next := 1
	for _, f := range files {
		if m := numericPrefix.FindStringSubmatch(filepath.Base(f)); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v >= next {
				next = v + 1
			}
		}
	}
	dir := filepath.Join(t.boardDir, statusDirName(tracker.StatusBacklog))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return tracker.Issue{}, false, fmt.Errorf("markdown: mkdir %s: %w", dir, err)
	}
	name := fmt.Sprintf("%03d", next)
	if slug := slugify(n.Title); slug != "" {
		name += "-" + slug
	}
	abs := filepath.Join(dir, name+".md")
	var b strings.Builder
	if n.Kind != "" || n.Subtype != "" {
		b.WriteString("---\n")
		if n.Kind != "" {
			b.WriteString("type: " + strings.ToLower(n.Kind) + "\n")
		}
		if n.Subtype != "" {
			b.WriteString("subtype: " + n.Subtype + "\n")
		}
		b.WriteString("---\n")
	}
	b.WriteString("# " + strings.TrimSpace(n.Title) + "\n\n" + n.Body)
	if err := os.WriteFile(abs, []byte(b.String()), 0o644); err != nil {
		return tracker.Issue{}, false, fmt.Errorf("markdown: write %q: %w", abs, err)
	}
	rel, err := filepath.Rel(t.boardDir, abs)
	if err != nil {
		return tracker.Issue{}, false, fmt.Errorf("markdown: relpath %s: %w", abs, err)
	}
	if _, err := t.git.Run(ctx, "add", rel); err != nil {
		return tracker.Issue{}, false, fmt.Errorf("markdown: git add %s: %w", rel, err)
	}
	i, err := t.issueFromFile(abs)
	return i, true, err
}

// LinkBlocker adds the blocker file's ID to the `blocked-by:` frontmatter
// field of the blocked file (a comma-separated list of IDs), adding the
// field, or a frontmatter block, when missing. An ID already listed is left
// alone.
//
// The field is write-only by design: a record for people. No tracker (markdown
// or GitHub) has a blocker lookup and no step needs one (YAGNI), so nothing
// reads it back.
func (t *Tracker) LinkBlocker(_ context.Context, blocked, blocker string) error {
	if blocked == "" || blocker == "" {
		return fmt.Errorf("markdown: LinkBlocker requires both handles")
	}
	blocked, blocker = t.current(blocked), t.current(blocker)
	if _, err := os.Stat(blocker); err != nil {
		return fmt.Errorf("markdown: blocker %q: %w", blocker, err)
	}
	id := strings.TrimSuffix(filepath.Base(blocker), ".md")
	info, err := os.Stat(blocked)
	if err != nil {
		return fmt.Errorf("markdown: read %q: %w", blocked, err)
	}
	raw, err := os.ReadFile(blocked)
	if err != nil {
		return fmt.Errorf("markdown: read %q: %w", blocked, err)
	}
	body := string(raw)
	var updated string
	if fm := frontmatterTypePattern.FindStringSubmatchIndex(body); fm != nil {
		block := body[fm[2]:fm[3]]
		if m := frontmatterBlockedByLine.FindStringSubmatchIndex(block); m != nil {
			var ids []string
			for _, v := range strings.Split(block[m[2]:m[3]], ",") {
				if v = strings.TrimSpace(v); v != "" {
					if v == id {
						return nil
					}
					ids = append(ids, v)
				}
			}
			ids = append(ids, id)
			block = block[:m[2]] + strings.Join(ids, ", ") + block[m[3]:]
		} else {
			block += "\nblocked-by: " + id
		}
		updated = body[:fm[2]] + block + body[fm[3]:]
	} else {
		updated = "---\nblocked-by: " + id + "\n---\n" + body
	}
	if err := os.WriteFile(blocked, []byte(updated), info.Mode().Perm()); err != nil {
		return fmt.Errorf("markdown: write %q: %w", blocked, err)
	}
	return nil
}

// blockedBy returns the IDs in the file's `blocked-by:` frontmatter field.
// Write-only in production (see LinkBlocker): kept for tests, no step reads it.
func blockedBy(body string) []string {
	var ids []string
	for _, v := range strings.Split(frontmatterField(body, frontmatterBlockedByLine), ",") {
		if v = strings.TrimSpace(v); v != "" {
			ids = append(ids, v)
		}
	}
	return ids
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// numericPrefix captures the leading number of an item file name (001-x.md).
var numericPrefix = regexp.MustCompile(`^(\d+)`)

// slugify turns a title into a lowercase, hyphen-separated file name part.
func slugify(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// boardFiles lists every item file (`<status>/<id>.md`) on the board.
func (t *Tracker) boardFiles() ([]string, error) {
	entries, err := os.ReadDir(t.boardDir)
	if err != nil {
		return nil, fmt.Errorf("markdown: read board dir: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		items, err := os.ReadDir(filepath.Join(t.boardDir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("markdown: read %s: %w", e.Name(), err)
		}
		for _, it := range items {
			if !it.IsDir() && strings.HasSuffix(it.Name(), ".md") {
				files = append(files, filepath.Join(t.boardDir, e.Name(), it.Name()))
			}
		}
	}
	return files, nil
}

// ListByStatus returns the tickets in status's directory, ordered by file
// name. A missing directory is an empty column; a status that is not
// canonical is tracker.ErrUnknownStatus.
func (t *Tracker) ListByStatus(_ context.Context, status string) ([]tracker.Issue, error) {
	dir, err := statusDir(status)
	if err != nil {
		return nil, err
	}
	dirs := []string{dir}
	var issues []tracker.Issue
	for _, d := range dirs {
		entries, err := os.ReadDir(filepath.Join(t.boardDir, d))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("markdown: read %s: %w", d, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			i, err := t.issueFromFile(filepath.Join(t.boardDir, d, e.Name()))
			if err != nil {
				return nil, err
			}
			issues = append(issues, i)
		}
	}
	return issues, nil
}

// issueFromFile builds a tracker.Issue from a file path. Title is the
// first H1 in the file; on absence (or read error) the filename sans
// .md is used so callers always see a non-empty title.
func (t *Tracker) issueFromFile(absPath string) (tracker.Issue, error) {
	id := strings.TrimSuffix(filepath.Base(absPath), ".md")
	title := id
	if body, err := os.ReadFile(absPath); err == nil {
		if h1 := parse.FirstH1(string(body)); h1 != "" {
			title = h1
		}
	}
	return tracker.Issue{
		ID:     id,
		Title:  title,
		URL:    "",
		Handle: absPath,
	}, nil
}

// frontmatterTypePattern matches a `type: <value>` line inside a
// `---`-fenced YAML frontmatter block at the top of the file. Only
// the first occurrence is consulted; the regex is intentionally
// strict (anchored to start of body) so a `type:` mention later in
// the document doesn't fool Classify.
var frontmatterTypePattern = regexp.MustCompile(`(?s)\A---\s*\n(.*?)\n---\s*\n`)
var frontmatterTypeLine = regexp.MustCompile(`(?m)^type:\s*(\S+)\s*$`)
var frontmatterSubtypeLine = regexp.MustCompile(`(?m)^subtype:\s*(\S+)\s*$`)
var frontmatterBlockedByLine = regexp.MustCompile(`(?m)^blocked-by:[ \t]*(.*?)[ \t]*$`)

// frontmatterType extracts the value of a `type:` field from a YAML
// frontmatter block at the top of body. Returns "" when no
// frontmatter block is present or no `type:` line is inside it.
func frontmatterType(body string) string {
	return frontmatterField(body, frontmatterTypeLine)
}

// frontmatterSubtype extracts the value of a `subtype:` field from a
// YAML frontmatter block at the top of body. Returns "" when no
// frontmatter block is present or no `subtype:` line is inside it.
func frontmatterSubtype(body string) string {
	return frontmatterField(body, frontmatterSubtypeLine)
}

// frontmatterField extracts a single field value from a YAML
// frontmatter block at the top of body, matching the given
// per-line pattern (which must capture the value in group 1).
func frontmatterField(body string, line *regexp.Regexp) string {
	fm := frontmatterTypePattern.FindStringSubmatch(body)
	if fm == nil {
		return ""
	}
	m := line.FindStringSubmatch(fm[1])
	if m == nil {
		return ""
	}
	return m[1]
}

// knownKinds is the closed set of ticket kinds the filename heuristic
// will accept. Keeping this closed prevents an arbitrary prefix
// ("notes-..", "wip-..") from masquerading as a recognised kind.
var knownKinds = map[string]struct{}{
	"feature":  {},
	"bug":      {},
	"story":    {},
	"task":     {},
	"techdebt": {},
}

// filenameKindHeuristic returns the prefix before the first `-` in
// the file's basename if it matches knownKinds, else "". Used by
// Classify as a fallback when no frontmatter type is set.
func filenameKindHeuristic(absPath string) string {
	base := strings.TrimSuffix(filepath.Base(absPath), ".md")
	idx := strings.Index(base, "-")
	if idx <= 0 {
		return ""
	}
	prefix := strings.ToLower(base[:idx])
	if _, ok := knownKinds[prefix]; ok {
		return prefix
	}
	return ""
}

// ---------------------------------------------------------------------------
// Default runner
// ---------------------------------------------------------------------------

type execGit struct {
	dir string
}

func (g execGit) Run(ctx context.Context, args ...string) ([]byte, error) {
	full := append([]string{"-C", g.dir}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// current is where the file of handle is now. A handle is the path the ticket
// was found at and a status move changes that path, so a caller that keeps its
// handle over a move (the human session, orchestrate) still names the ticket:
// the file name stays, only the status folder differs
// (optivem/gh-optivem#564). A handle whose file is in no status folder is
// returned as it is, so the caller's own error names it.
func (t *Tracker) current(handle string) string {
	if handle == "" {
		return ""
	}
	if _, err := os.Stat(handle); !errors.Is(err, os.ErrNotExist) {
		return handle
	}
	name := filepath.Base(handle)
	for _, s := range tracker.Statuses {
		p := filepath.Join(t.boardDir, statusDirName(s), name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return handle
}

// Status reads the canonical status of the file identified by handle: the
// status folder that holds it (tracker.StatusReader, optivem/gh-optivem#392).
// A file in no status folder is an error.
func (t *Tracker) Status(_ context.Context, handle string) (string, error) {
	if handle == "" {
		return "", fmt.Errorf("markdown: handle is required")
	}
	name := filepath.Base(handle)
	for _, s := range tracker.Statuses {
		if _, err := os.Stat(filepath.Join(t.boardDir, statusDirName(s), name)); err == nil {
			return s, nil
		}
	}
	return "", fmt.Errorf("markdown: %s is in no status folder of %s", strings.TrimSuffix(name, ".md"), t.boardDir)
}

// commentsDir holds one JSON file of comments per ticket
// (tracker.Commenter, optivem/gh-optivem#392), named after the ticket's file,
// so a status move keeps them. A dot folder: never read as a status folder.
const commentsDir = ".comments"

// fileComment is one comment as the markdown board stores it.
type fileComment struct {
	ID      string    `json:"id"`
	Body    string    `json:"body"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

func (t *Tracker) commentsPath(handle string) (string, error) {
	if handle == "" {
		return "", fmt.Errorf("markdown: handle is required")
	}
	return filepath.Join(t.boardDir, commentsDir, strings.TrimSuffix(filepath.Base(handle), ".md")+".json"), nil
}

func (t *Tracker) readComments(handle string) (string, []fileComment, error) {
	path, err := t.commentsPath(handle)
	if err != nil {
		return "", nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("markdown: read comments %s: %w", path, err)
	}
	var cs []fileComment
	if err := json.Unmarshal(data, &cs); err != nil {
		return "", nil, fmt.Errorf("markdown: parse comments %s: %w", path, err)
	}
	return path, cs, nil
}

func writeComments(path string, cs []fileComment) error {
	data, err := json.MarshalIndent(cs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("markdown: mkdir %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("markdown: write comments %s: %w", path, err)
	}
	return nil
}

func (c fileComment) comment() tracker.Comment {
	return tracker.Comment{ID: c.ID, Body: c.Body, Created: c.Created, Updated: c.Updated}
}

// Comments returns the ticket's comments, oldest first.
func (t *Tracker) Comments(_ context.Context, handle string) ([]tracker.Comment, error) {
	_, cs, err := t.readComments(handle)
	if err != nil {
		return nil, err
	}
	out := make([]tracker.Comment, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.comment())
	}
	return out, nil
}

// AddComment appends body to the ticket's comments.
func (t *Tracker) AddComment(_ context.Context, handle, body string) (tracker.Comment, error) {
	path, cs, err := t.readComments(handle)
	if err != nil {
		return tracker.Comment{}, err
	}
	now := time.Now().UTC()
	c := fileComment{ID: strconv.Itoa(len(cs) + 1), Body: body, Created: now, Updated: now}
	if err := writeComments(path, append(cs, c)); err != nil {
		return tracker.Comment{}, err
	}
	return c.comment(), nil
}

// EditComment replaces the body of the ticket's comment id.
func (t *Tracker) EditComment(_ context.Context, handle, id, body string) (tracker.Comment, error) {
	path, cs, err := t.readComments(handle)
	if err != nil {
		return tracker.Comment{}, err
	}
	for i := range cs {
		if cs[i].ID == id {
			cs[i].Body = body
			cs[i].Updated = time.Now().UTC()
			if err := writeComments(path, cs); err != nil {
				return tracker.Comment{}, err
			}
			return cs[i].comment(), nil
		}
	}
	return tracker.Comment{}, fmt.Errorf("markdown: %s has no comment %s", filepath.Base(path), id)
}
