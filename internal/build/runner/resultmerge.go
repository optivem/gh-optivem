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

// stillProduced reports whether a deleted result file belongs to tests that
// still exist: some case's class (the last dotted segment of its classname, or
// the base name of a spec file path) matches a source file stem under
// sourceRoot. A file whose classes cannot be told (no classname, unparseable,
// no sourceRoot) counts as still produced, so nothing is dropped on doubt.
func (s resultSnapshot) stillProduced(path, sourceRoot string) bool {
	if sourceRoot == "" {
		return true
	}
	cases, err := junitCases(s[path].data)
	if err != nil {
		return true
	}
	var classes []string
	for _, c := range cases {
		if c.classname != "" {
			classes = append(classes, c.classname)
		}
	}
	if len(classes) == 0 {
		return true
	}
	stems := sourceStems(sourceRoot)
	for _, cn := range classes {
		if stems[classStem(cn)] {
			return true
		}
	}
	return false
}

// classStem reduces a JUnit classname to the stem of the source file defining
// it: `com.shop.PlaceOrderTest` -> `PlaceOrderTest`, `tests/place.spec.ts` ->
// `place`, `Shop.Tests.Orders+Inner` -> `Orders`.
func classStem(classname string) string {
	cn := strings.ReplaceAll(classname, "\\", "/")
	if i := strings.LastIndexByte(cn, '/'); i >= 0 {
		cn = cn[i+1:]
	}
	cn = strings.SplitN(cn, "+", 2)[0]
	cn = strings.SplitN(cn, "$", 2)[0]
	for _, ext := range []string{".spec.ts", ".test.ts", ".spec.js", ".test.js", ".ts", ".js", ".java", ".cs"} {
		if strings.HasSuffix(cn, ext) {
			return strings.TrimSuffix(cn, ext)
		}
	}
	if i := strings.LastIndexByte(cn, '.'); i >= 0 {
		cn = cn[i+1:]
	}
	return cn
}

// sourceStems lists the stems of the source files under root (skipping
// dependency and build output), `place.spec.ts` counting as `place`.
func sourceStems(root string) map[string]bool {
	stems := map[string]bool{}
	skip := map[string]bool{"node_modules": true, ".git": true, "build": true, "bin": true, "obj": true, "target": true, "out": true, "dist": true}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		for _, ext := range []string{".spec.ts", ".test.ts", ".spec.js", ".test.js", ".ts", ".js", ".java", ".cs"} {
			if strings.HasSuffix(name, ext) {
				stems[strings.TrimSuffix(name, ext)] = true
				break
			}
		}
		return nil
	})
	return stems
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

var caseOutcomeRE = regexp.MustCompile(`<(?:[\w.-]+:)?(failure|error|skipped)\b`)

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
	depth := 0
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
				var skip struct {
					X string `xml:",innerxml"`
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
				for _, m := range caseOutcomeRE.FindAllStringSubmatch(skip.X, -1) {
					switch m[1] {
					case "failure":
						c.failure++
					case "error":
						c.errors++
					case "skipped":
						c.skipped++
					}
				}
				if len(stack) > 0 {
					su := &doc.suites[stack[len(stack)-1]]
					su.cases = append(su.cases, c)
				}
			}
			depth++
		case xml.EndElement:
			depth--
			switch t.Name.Local {
			case "testsuite":
				idx := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if !strings.HasSuffix(string(data[doc.suites[idx].openStart:doc.suites[idx].openEnd]), "/>") {
					doc.suites[idx].closeStart = start
				}
			case "testsuites":
				if depth == 0 {
					doc.rootClose = start
				}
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
			re = regexp.MustCompile(`(\s` + attr + `\s*=\s*")(\d+)(")`)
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
		// An unparseable earlier file has nothing to contribute.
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
