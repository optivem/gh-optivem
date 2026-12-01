// Package releasetrack picks the release gate for a set of changed paths: the
// fast track (commit stage + deterministic ATDD fixture checks, no
// cross-language matrix, previous shop pin kept) or the full track (the
// cross-language acceptance matrix).
//
// gh-optivem ships two products in one binary. ATDD changes cannot change what
// `init` scaffolds, so they do not need the scaffolding matrix; scaffolding
// and shared-core changes do. A path no rule names takes the full track, so a
// new directory is gated by the matrix until someone classifies it.
package releasetrack

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Category is the classification of one changed path.
type Category string

const (
	// Neutral paths change on every release cycle without changing behaviour
	// (the post-release VERSION bump). They never pick a track.
	Neutral Category = "neutral"
	// ATDD paths only affect the ATDD product (and docs/plans).
	ATDD Category = "atdd"
	// Scaffolding paths affect what `init` produces.
	Scaffolding Category = "scaffolding"
	// Shared paths are used by both products (config, kernel, build, CI).
	Shared Category = "shared"
	// Unlisted paths match no rule; they take the full track (fail safe).
	Unlisted Category = "unlisted"
)

// Track is the release gate a change set needs.
type Track string

const (
	// Fast skips the cross-language matrix and keeps the previous shop pin.
	Fast Track = "fast"
	// Full runs the cross-language matrix.
	Full Track = "full"
	// None means nothing releasable changed since the last release.
	None Track = "none"
)

type rule struct {
	prefix   string // directory prefix ending in "/", or an exact file path
	category Category
}

// rules are matched in order; the first match wins. Directory prefixes end
// in "/" so "internal/atdd/" does not match "internal/atddx/".
var rules = []rule{
	{"VERSION", Neutral},

	{"internal/atdd/", ATDD},
	{"internal/claude/", ATDD},
	{"implement_commands.go", ATDD},
	{"implement_commands_test.go", ATDD},
	{"characterize_commands.go", ATDD},
	{"characterize_commands_test.go", ATDD},
	{"testdata/", ATDD}, // ATDD fixture projects (fixture A shop shape, fixture B EP shape)
	{"docs/", ATDD},
	{"plans/", ATDD},
	{"reports/", ATDD},
	{".claude/", ATDD},

	{"internal/scaffolding/", Scaffolding},

	{"internal/config/", Shared},
	{"internal/kernel/", Shared},
	{"internal/spec/", Shared},
	{"internal/engine/", Shared},
	{"internal/build/", Shared},
	{".github/", Shared},
	{"go.mod", Shared},
	{"go.sum", Shared},
	{"main.go", Shared},
	{".goreleaser.yml", Shared},
}

// Classify returns the category of one repo-relative path (forward or back
// slashes accepted).
func Classify(p string) Category {
	p = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "./")
	for _, r := range rules {
		if strings.HasSuffix(r.prefix, "/") {
			if strings.HasPrefix(p, r.prefix) {
				return r.category
			}
			continue
		}
		if p == r.prefix {
			return r.category
		}
	}
	// Root-level Markdown (README.md, BACKLOG.md, ...) is documentation only.
	if !strings.Contains(p, "/") && path.Ext(p) == ".md" {
		return ATDD
	}
	return Unlisted
}

// Decision is the result of classifying a change set.
type Decision struct {
	Track Track
	// CoreChanged is true when any path is scaffolding, shared or unlisted:
	// the change set needs the full matrix.
	CoreChanged bool
	// ByCategory lists the changed paths per category, sorted.
	ByCategory map[Category][]string
}

// Decide classifies every changed path and picks the track: Full when any
// path is scaffolding, shared or unlisted; Fast when every non-neutral path is
// ATDD; None when nothing but neutral paths changed. Blank lines are ignored.
func Decide(paths []string) Decision {
	d := Decision{ByCategory: map[Category][]string{}}
	seen := map[string]bool{}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		c := Classify(p)
		d.ByCategory[c] = append(d.ByCategory[c], p)
		if c == Scaffolding || c == Shared || c == Unlisted {
			d.CoreChanged = true
		}
	}
	for _, ps := range d.ByCategory {
		sort.Strings(ps)
	}
	switch {
	case d.CoreChanged:
		d.Track = Full
	case len(d.ByCategory[ATDD]) > 0:
		d.Track = Fast
	default:
		d.Track = None
	}
	return d
}

// Report renders the decision as Markdown for a job summary.
func (d Decision) Report() string {
	var b strings.Builder
	fmt.Fprintf(&b, "| Track | `%s` |\n|---|---|\n", d.Track)
	for _, c := range []Category{Scaffolding, Shared, Unlisted, ATDD, Neutral} {
		ps := d.ByCategory[c]
		if len(ps) == 0 {
			continue
		}
		fmt.Fprintf(&b, "| %s (%d) | ", c, len(ps))
		const limit = 20
		shown := ps
		if len(shown) > limit {
			shown = shown[:limit]
		}
		for i, p := range shown {
			if i > 0 {
				b.WriteString("<br>")
			}
			fmt.Fprintf(&b, "`%s`", p)
		}
		if len(ps) > limit {
			fmt.Fprintf(&b, "<br>... and %d more", len(ps)-limit)
		}
		b.WriteString(" |\n")
	}
	return b.String()
}
