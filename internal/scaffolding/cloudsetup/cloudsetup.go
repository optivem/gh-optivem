// Package cloudsetup names shop's GCP setup files that gh-optivem shares, in
// one list (files.txt), embeds the copy of them bundled at build time
// (bundle/, filled by scripts/bundle-cloud-setup.sh from optivem/shop), and
// runs them for `gh optivem cloud` (run.go).
package cloudsetup

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed files.txt
var filesList string

//go:embed all:bundle
var bundleFS embed.FS

// bundleReadme is the only committed file of bundle/.
const bundleReadme = "README.md"

// archMultitier is the qualifier that limits an entry to multitier scaffolds.
const archMultitier = "multitier"

// Entry is one shared cloud setup path.
type Entry struct {
	// Path is relative to the shop repo root, slash-separated, without a
	// trailing "/".
	Path string
	// Dir is true for a directory, copied whole.
	Dir bool
	// MultitierOnly limits the entry to multitier scaffolds.
	MultitierOnly bool
}

// Files returns every entry of files.txt in order.
func Files() []Entry {
	return parse(filesList)
}

// FilesFor returns the entries a scaffold of arch gets.
func FilesFor(arch string) []Entry {
	var out []Entry
	for _, e := range Files() {
		if !e.MultitierOnly || arch == archMultitier {
			out = append(out, e)
		}
	}
	return out
}

// Scripts returns the paths of the file entries, the scripts setup runs.
func Scripts() []string {
	var out []string
	for _, e := range Files() {
		if !e.Dir {
			out = append(out, e.Path)
		}
	}
	return out
}

// Bundle returns the files bundled at build time, rooted at the shop repo
// root, and whether the build bundled any (a plain go build bundles none).
func Bundle() (fs.FS, bool) {
	sub, err := fs.Sub(bundleFS, "bundle")
	if err != nil {
		return nil, false
	}
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		if e.Name() != bundleReadme {
			return sub, true
		}
	}
	return sub, false
}

func parse(text string) []Entry {
	var out []Entry
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		e := Entry{Path: strings.TrimSuffix(fields[0], "/"), Dir: strings.HasSuffix(fields[0], "/")}
		for _, q := range fields[1:] {
			if q == archMultitier {
				e.MultitierOnly = true
			}
		}
		out = append(out, e)
	}
	return out
}
