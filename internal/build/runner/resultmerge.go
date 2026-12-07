package runner

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// resultSnapshot holds the JUnit XML result files (spec.yaml `results`) as they
// were before a filtered run, so the run's narrower results can be merged into
// them afterwards instead of replacing them.
type resultSnapshot map[string]snapshotFile

type snapshotFile struct {
	data    []byte
	modTime time.Time
}

// snapshotResults reads every listed result file. Unreadable files are skipped:
// the snapshot is best-effort history, not a gate.
func snapshotResults(paths []string) resultSnapshot {
	snap := resultSnapshot{}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		snap[p] = snapshotFile{data: data, modTime: info.ModTime()}
	}
	return snap
}

// mergeInto merges the snapshot into the result files after a filtered run, by
// test case (classname + name), the newer result winning. sourceRoot is the
// tests tree, used to tell a file the run itself would have produced from a
// stale one:
//
//   - a file the run did not touch stays as it is;
//   - a file the run deleted (e.g. the runner cleaned its results dir) is
//     restored, since the filtered run did not re-run those tests, unless none
//     of its test classes exists in sourceRoot any more (a renamed or deleted
//     test class: its result file is stale and stays gone);
//   - a file the run rewrote keeps every new test case and gets back the
//     earlier test cases the run did not produce.
//
// Only files that existed before the run are considered, so results of suites
// the run did not touch are never rewritten. Returns the number of files
// restored or merged.
func (s resultSnapshot) mergeInto(sourceRoot string) (int, error) {
	paths := make([]string, 0, len(s))
	for p := range s {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	changed := 0
	var errs []error
	for _, p := range paths {
		old := s[p]
		info, err := os.Stat(p)
		if os.IsNotExist(err) {
			if !s.stillProduced(p, sourceRoot) {
				fmt.Fprintf(os.Stderr, "Filtered run: not restoring stale result file %s (its test classes no longer exist)\n", p)
				continue
			}
			if err := os.WriteFile(p, old.data, 0o644); err != nil {
				errs = append(errs, err)
				continue
			}
			changed++
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		cur, err := os.ReadFile(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if info.ModTime().Equal(old.modTime) && bytes.Equal(cur, old.data) {
			continue
		}
		merged, ok, err := mergeJUnit(old.data, cur)
		if err != nil {
			errs = append(errs, fmt.Errorf("merge %s: %w", p, err))
			continue
		}
		if !ok {
			continue
		}
		if err := os.WriteFile(p, merged, 0o644); err != nil {
			errs = append(errs, err)
			continue
		}
		changed++
	}
	return changed, errors.Join(errs...)
}

// sourceExts are the test-source file extensions a class can live in. A
// `.spec.ts` / `.test.ts` file is matched by its stem without those parts.
var sourceExts = []string{".spec.ts", ".test.ts", ".spec.js", ".test.js", ".spec.tsx", ".test.tsx", ".spec.jsx", ".test.jsx",
	".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs", ".java", ".kt", ".kts", ".groovy", ".scala", ".cs", ".fs", ".vb", ".py", ".go"}

func sourceStem(name string) (string, bool) {
	for _, ext := range sourceExts {
		if strings.HasSuffix(name, ext) {
			return strings.TrimSuffix(name, ext), true
		}
	}
	return "", false
}

// stillProduced reports whether a deleted result file belongs to tests that
// still exist. Doubt means restore: only when the tests tree has sources and
// NONE of the file's classes can be found in them (by file stem or by name in
// a source file's text) is the file treated as stale.
func (s resultSnapshot) stillProduced(path, sourceRoot string) bool {
	if sourceRoot == "" {
		return true
	}
	cases, err := junitCases(s[path].data)
	if err != nil {
		return true
	}
	classes := map[string]bool{}
	for _, c := range cases {
		if c.classname == "" {
			return true
		}
		stem, ok := classStem(c.classname)
		if !ok {
			return true
		}
		classes[stem] = true
	}
	if len(classes) == 0 {
		return true
	}
	idx := indexSources(sourceRoot)
	if len(idx.stems) == 0 {
		return true
	}
	for cn := range classes {
		if idx.stems[cn] || idx.mentions(cn) {
			return true
		}
	}
	return false
}

// classStem reduces a JUnit classname to the name of the class/file defining
// it: `com.shop.PlaceOrderTest` -> `PlaceOrderTest`, a Playwright file path
// `tests/place.spec.ts` -> `place`, `Shop.Tests.Orders+Inner` -> `Orders`.
// ok is false when the classname is a path with an unsupported extension.
func classStem(classname string) (string, bool) {
	cn := strings.ReplaceAll(classname, "\\", "/")
	if i := strings.LastIndexByte(cn, '/'); i >= 0 {
		cn = cn[i+1:]
		stem, ok := sourceStem(cn)
		return stem, ok
	}
	if stem, ok := sourceStem(cn); ok {
		return stem, true
	}
	cn = strings.SplitN(cn, "+", 2)[0]
	cn = strings.SplitN(cn, "$", 2)[0]
	if i := strings.LastIndexByte(cn, '.'); i >= 0 {
		cn = cn[i+1:]
	}
	return cn, cn != ""
}

type sourceIndex struct {
	stems map[string]bool
	files []string
}

// mentions reports whether a source file's text contains the class name (a
// class need not live in a file of the same name, e.g. in Kotlin or C#).
func (x sourceIndex) mentions(name string) bool {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	for _, f := range x.files {
		info, err := os.Stat(f)
		if err != nil || info.Size() > 2<<20 {
			continue
		}
		if data, err := os.ReadFile(f); err == nil && re.Match(data) {
			return true
		}
	}
	return false
}

// indexSources lists the source files under root. node_modules and .git are
// skipped anywhere; the usual build-output directories only directly under the
// root, so a source under a package folder named `out` or `build` still counts.
func indexSources(root string) sourceIndex {
	idx := sourceIndex{stems: map[string]bool{}}
	topSkip := map[string]bool{"build": true, "bin": true, "obj": true, "target": true, "out": true, "dist": true, "test-results": true, "playwright-report": true}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p == root {
				return nil
			}
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			if topSkip[d.Name()] && filepath.Dir(p) == filepath.Clean(root) {
				return filepath.SkipDir
			}
			return nil
		}
		if stem, ok := sourceStem(d.Name()); ok {
			idx.stems[stem] = true
			idx.files = append(idx.files, p)
		}
		return nil
	})
	return idx
}

// rawCase is one <testcase> element kept verbatim (its exact bytes, so
// namespace prefixes and inner XML survive) with its identifying attributes.
type rawCase struct {
	classname, name string
	raw             string
	failure, errors int
	skipped         int
}

func (c rawCase) key() string { return c.classname + "\x00" + c.name }

func (c rawCase) attr(name string) string {
	switch name {
	case "classname":
		return c.classname
	case "name":
		return c.name
	}
	return ""
}

// junitSuite is one <testsuite> element of a result file: where its open tag
// and close tag sit in the bytes, and the cases directly inside it.
type junitSuite struct {
	name               string
	openStart, openEnd int
	closeStart         int // start of the close tag; -1 for a self-closing suite
	qname              string
	cases              []rawCase
}

type junitDoc struct {
	suites    []junitSuite
	rootClose int // start of </testsuites>, -1 when the root is a <testsuite>
}

// parseJUnit scans a JUnit XML document and records the byte ranges of every
// <testsuite> and the verbatim bytes of every <testcase> directly inside one.
func parseJUnit(data []byte) (junitDoc, error) {
	doc := junitDoc{rootClose: -1}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []int // indexes into doc.suites of the open suites
	for {
		start := int(dec.InputOffset())
		tok, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return doc, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			end := int(dec.InputOffset())
			switch t.Name.Local {
			case "testsuite":
				su := junitSuite{openStart: start, openEnd: end, closeStart: -1}
				raw := string(data[start:end])
				if m := regexp.MustCompile(`^<([^\s/>]+)`).FindStringSubmatch(raw); m != nil {
					su.qname = m[1]
				}
				for _, a := range t.Attr {
					if a.Name.Local == "name" {
						su.name = a.Value
					}
				}
				doc.suites = append(doc.suites, su)
				stack = append(stack, len(doc.suites)-1)
			case "testcase":
				// Count outcome child elements (not text inside system-out).
				var skip struct {
					Failure []struct{} `xml:"failure"`
					Error   []struct{} `xml:"error"`
					Skipped []struct{} `xml:"skipped"`
				}
				if err := dec.DecodeElement(&skip, &t); err != nil {
					return doc, err
				}
				c := rawCase{raw: string(data[start:int(dec.InputOffset())])}
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "classname":
						c.classname = a.Value
					case "name":
						c.name = a.Value
					}
				}
				if len(skip.Failure) > 0 {
					c.failure = 1
				}
				if len(skip.Error) > 0 {
					c.errors = 1
				}
				if len(skip.Skipped) > 0 {
					c.skipped = 1
				}
				if len(stack) > 0 {
					su := &doc.suites[stack[len(stack)-1]]
					su.cases = append(su.cases, c)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "testsuite":
				idx := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if !strings.HasSuffix(string(data[doc.suites[idx].openStart:doc.suites[idx].openEnd]), "/>") {
					doc.suites[idx].closeStart = start
				}
			case "testsuites":
				doc.rootClose = start
			}
		}
	}
	return doc, nil
}

// junitCases returns the <testcase> elements of a JUnit XML document, wrapped
// in <testsuites> or a bare <testsuite>.
func junitCases(data []byte) ([]rawCase, error) {
	doc, err := parseJUnit(data)
	if err != nil {
		return nil, err
	}
	var out []rawCase
	for _, s := range doc.suites {
		out = append(out, s.cases...)
	}
	return out, nil
}

var counterRE = map[string]*regexp.Regexp{}

// bumpCounters adds the deltas to the tests/failures/errors/skipped attributes
// the open tag already carries (an absent counter is left absent).
func bumpCounters(tag string, deltas map[string]int) string {
	for attr, d := range deltas {
		if d == 0 {
			continue
		}
		re, ok := counterRE[attr]
		if !ok {
			re = regexp.MustCompile(`(\s` + attr + `\s*=\s*["'])(\d+)(["'])`)
			counterRE[attr] = re
		}
		tag = re.ReplaceAllStringFunc(tag, func(m string) string {
			sub := re.FindStringSubmatch(m)
			n, _ := strconv.Atoi(sub[2])
			return sub[1] + strconv.Itoa(n+d) + sub[3]
		})
	}
	return tag
}

func caseDeltas(cases []rawCase) map[string]int {
	d := map[string]int{"tests": len(cases)}
	for _, c := range cases {
		if c.failure > 0 {
			d["failures"]++
		}
		if c.errors > 0 {
			d["errors"]++
		}
		if c.skipped > 0 {
			d["skipped"]++
		}
	}
	return d
}

type mergeEdit struct {
	pos, end int
	text     string
}

// mergeJUnit adds to cur every test case of old whose classname + name cur
// does not have. Each case goes into the <testsuite> of cur with the same name
// as the case's own suite in old (a suite cur lacks is added whole under
// <testsuites>; with a bare <testsuite> root the last suite takes it), and
// that suite's tests/failures/errors/skipped counters are updated to match.
// ok is false when there was nothing to add.
func mergeJUnit(old, cur []byte) ([]byte, bool, error) {
	oldDoc, err := parseJUnit(old)
	if err != nil {
		// An unparseable earlier file has nothing to contribute; say so.
		fmt.Fprintf(os.Stderr, "warning: earlier results not merged back, they do not parse: %v\n", err)
		return nil, false, nil
	}
	curDoc, err := parseJUnit(cur)
	if err != nil {
		return nil, false, fmt.Errorf("parse new results: %w", err)
	}
	if len(curDoc.suites) == 0 {
		return nil, false, errors.New("no <testsuite> element to merge into")
	}
	have := map[string]bool{}
	for _, su := range curDoc.suites {
		for _, c := range su.cases {
			have[c.key()] = true
		}
	}
	// Cases to add per target suite index of cur; wholly new suites separately.
	add := map[int][]rawCase{}
	var newSuites []string
	for _, osu := range oldDoc.suites {
		var fresh []rawCase
		for _, c := range osu.cases {
			if have[c.key()] {
				continue
			}
			have[c.key()] = true
			fresh = append(fresh, c)
		}
		if len(fresh) == 0 {
			continue
		}
		target := -1
		for i, su := range curDoc.suites {
			if su.name == osu.name {
				target = i
				break
			}
		}
		if target < 0 {
			if curDoc.rootClose >= 0 && osu.qname != "" {
				var b strings.Builder
				tag := string(old[osu.openStart:osu.openEnd])
				tag = strings.TrimSuffix(tag, "/>")
				tag = strings.TrimSuffix(strings.TrimSuffix(tag, ">"), "/")
				b.WriteString(tag + ">\n")
				for _, c := range fresh {
					b.WriteString(c.raw + "\n")
				}
				b.WriteString("</" + osu.qname + ">\n")
				newSuites = append(newSuites, b.String())
				continue
			}
			target = len(curDoc.suites) - 1
		}
		add[target] = append(add[target], fresh...)
	}
	if len(add) == 0 && len(newSuites) == 0 {
		return nil, false, nil
	}
	var edits []mergeEdit
	for i, cases := range add {
		su := curDoc.suites[i]
		var b strings.Builder
		for _, c := range cases {
			b.WriteString(c.raw + "\n")
		}
		open := bumpCounters(string(cur[su.openStart:su.openEnd]), caseDeltas(cases))
		if su.closeStart < 0 {
			open = strings.TrimSuffix(strings.TrimRight(strings.TrimSuffix(open, "/>"), " "), "/")
			edits = append(edits, mergeEdit{su.openStart, su.openEnd, open + ">\n" + b.String() + "</" + su.qname + ">"})
			continue
		}
		edits = append(edits, mergeEdit{su.openStart, su.openEnd, open})
		edits = append(edits, mergeEdit{su.closeStart, su.closeStart, b.String()})
	}
	if len(newSuites) > 0 {
		edits = append(edits, mergeEdit{curDoc.rootClose, curDoc.rootClose, strings.Join(newSuites, "")})
	}
	sort.Slice(edits, func(a, b int) bool { return edits[a].pos > edits[b].pos })
	out := append([]byte{}, cur...)
	for _, e := range edits {
		out = append(out[:e.pos], append([]byte(e.text), out[e.end:]...)...)
	}
	return out, true, nil
}
