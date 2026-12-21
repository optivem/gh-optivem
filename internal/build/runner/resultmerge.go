package runner

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// resultSnapshot holds the JUnit XML result files (the spec gate's results) as they
// were before a filtered run, so the run's narrower results can be merged into
// them afterwards instead of replacing them.
type resultSnapshot map[string]snapshotFile

type snapshotFile struct {
	data    []byte
	modTime time.Time
}

// snapshotResults reads every listed result file. The snapshot is best-effort
// history, not a gate: a file that is gone is skipped, and a file that cannot
// be read is skipped with a note on stderr (it will not be restored).
func snapshotResults(paths []string) resultSnapshot {
	return snapshotResultsTo(os.Stderr, paths)
}

func snapshotResultsTo(w io.Writer, paths []string) resultSnapshot {
	snap := resultSnapshot{}
	for _, p := range paths {
		info, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			fmt.Fprintf(w, "warning: earlier result %s not kept for the merge, it cannot be read: %v\n", p, err)
			continue
		}
		if info.IsDir() {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(w, "warning: earlier result %s not kept for the merge, it cannot be read: %v\n", p, err)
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
	var idx *sourceIndex
	index := func() *sourceIndex {
		if idx == nil {
			idx = indexSources(sourceRoot)
		}
		return idx
	}
	for _, p := range paths {
		old := s[p]
		info, err := os.Stat(p)
		if os.IsNotExist(err) {
			if sourceRoot != "" && !s.stillProduced(p, index) {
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
// still exist. Doubt means restore: the file is treated as stale only when the
// source index is complete and NONE of the file's classes is in it. A class
// from a dotted/namespace classname is found by a source file stem or a
// declaration (`class X`); a name derived from a Playwright file path only by
// a source file stem.
func (s resultSnapshot) stillProduced(path string, index func() *sourceIndex) bool {
	cases, err := junitCases(s[path].data)
	if err != nil {
		return true
	}
	classes, ok := caseClasses(cases)
	if !ok || len(classes) == 0 {
		return true
	}
	idx := index()
	if idx.doubt != "" {
		fmt.Fprintf(os.Stderr, "Filtered run: restoring %s, cannot tell whether its tests still exist: %s\n", path, idx.doubt)
		return true
	}
	if len(idx.stems) == 0 {
		return true
	}
	for _, c := range classes {
		if c.isIndexed(idx) {
			return true
		}
	}
	return false
}

type class struct {
	name        string
	pathDerived bool
}

// caseClasses maps each case to its class; ok is false when any case has no
// usable classname (doubt).
func caseClasses(cases []rawCase) ([]class, bool) {
	var classes []class
	for _, c := range cases {
		if c.classname == "" {
			return nil, false
		}
		stem, pathDerived, ok := classStem(c.classname)
		if !ok {
			return nil, false
		}
		classes = append(classes, class{stem, pathDerived})
	}
	return classes, true
}

func (c class) isIndexed(idx *sourceIndex) bool {
	if idx.stems[c.name] || (!c.pathDerived && idx.decls[c.name]) {
		return true
	}
	// Kotlin compiles the top-level declarations of Foo.kt into a `FooKt`
	// facade class that no source file or declaration names.
	base, ok := strings.CutSuffix(c.name, "Kt")
	return ok && base != "" && idx.stems[base]
}

// classStem reduces a JUnit classname to the name of the class/file defining
// it: `com.shop.PlaceOrderTest` -> `PlaceOrderTest`, a Playwright file path
// `tests/place.spec.ts` -> `place` (pathDerived), `Shop.Tests.Orders+Inner` ->
// `Orders`. ok is false when the classname is a path with an unsupported
// extension.
func classStem(classname string) (stem string, pathDerived, ok bool) {
	cn := strings.ReplaceAll(classname, "\\", "/")
	if i := strings.LastIndexByte(cn, '/'); i >= 0 {
		stem, ok = sourceStem(cn[i+1:])
		return stem, true, ok
	}
	if stem, ok = sourceStem(cn); ok {
		return stem, true, true
	}
	cn = strings.SplitN(cn, "+", 2)[0]
	cn = strings.SplitN(cn, "$", 2)[0]
	cn = strings.SplitN(cn, "`", 2)[0] // C# generic arity: Foo`1
	if i := strings.LastIndexByte(cn, '.'); i >= 0 {
		cn = cn[i+1:]
	}
	// Reporters such as jest-junit, Mocha or vitest write a describe title
	// ("Place order", "v1.2 orders") as the classname. That is no class name and
	// cannot be looked up: doubt, never a reason to drop the file.
	return cn, false, identRE.MatchString(cn)
}

var identRE = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// maxIndexedSources and maxSourceBytes bound the source index; exceeding
// either is doubt, never a reason to drop a result file.
const (
	maxIndexedSources = 20000
	maxSourceBytes    = 2 << 20
)

// sourceIndex is what the tests tree declares: source file stems and the names
// of declared types. doubt, when set, says why the index is incomplete.
type sourceIndex struct {
	stems map[string]bool
	decls map[string]bool
	doubt string
}

// declRE finds declared type names. Case-insensitive (VB writes `Class`), with
// `module`/`type` for F#, and an optional second keyword so `enum class Foo`,
// `record struct Foo` and `data class Foo` record Foo, not the keyword. Matching
// too much only restores more; it never drops a live result file.
var declRE = regexp.MustCompile(`(?i)\b(?:class|object|interface|record|struct|enum|trait|module|type)\s+(?:(?:class|struct)\s+)?([A-Za-z_$][A-Za-z0-9_$]*)`)

var skipDirs = map[string]bool{"node_modules": true, ".git": true, ".venv": true, "venv": true, "__pycache__": true, "vendor": true, ".gradle": true, ".idea": true}

// indexSources reads every source file under root once. Dependency and tool
// directories are skipped anywhere; the usual build-output directories only
// directly under the root, so a source under a package folder named `out` or
// `build` still counts.
func indexSources(root string) *sourceIndex {
	w := &sourceWalker{
		root: root,
		idx:  &sourceIndex{stems: map[string]bool{}, decls: map[string]bool{}},
	}
	_ = filepath.WalkDir(root, w.visit)
	return w.idx
}

// topSkipDirs are the build-output directories skipped only directly under the root.
var topSkipDirs = map[string]bool{"build": true, "bin": true, "obj": true, "target": true, "out": true, "dist": true, "test-results": true, "playwright-report": true}

// sourceWalker is the state of one indexSources walk.
type sourceWalker struct {
	root  string
	idx   *sourceIndex
	files int
}

func (w *sourceWalker) visit(p string, d fs.DirEntry, err error) error {
	if w.idx.doubt != "" {
		return filepath.SkipAll
	}
	if err != nil {
		return w.giveUp(fmt.Sprintf("cannot read %s: %v", p, err))
	}
	if d.IsDir() {
		return w.visitDir(p, d)
	}
	stem, ok := sourceStem(d.Name())
	if !ok {
		return nil
	}
	if w.files++; w.files > maxIndexedSources {
		return w.giveUp(fmt.Sprintf("more than %d source files under %s", maxIndexedSources, w.root))
	}
	info, err := d.Info()
	if err != nil || info.Size() > maxSourceBytes {
		return w.giveUp(fmt.Sprintf("cannot read %s (unreadable or over %d bytes)", p, maxSourceBytes))
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return w.giveUp(fmt.Sprintf("cannot read %s: %v", p, err))
	}
	w.idx.stems[stem] = true
	for _, m := range declRE.FindAllSubmatch(data, -1) {
		w.idx.decls[string(m[1])] = true
	}
	return nil
}

func (w *sourceWalker) visitDir(p string, d fs.DirEntry) error {
	if p == w.root {
		return nil
	}
	if skipDirs[d.Name()] || (topSkipDirs[d.Name()] && filepath.Dir(p) == filepath.Clean(w.root)) {
		return filepath.SkipDir
	}
	return nil
}

// giveUp records why the index is incomplete and ends the walk.
func (w *sourceWalker) giveUp(doubt string) error {
	w.idx.doubt = doubt
	return filepath.SkipAll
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
	rootClose int // start of </testsuites>, -1 when the root is a <testsuite> or self-closing
	// rootOpen is the open tag of a <testsuites> root; rootSelf is true when it
	// is self-closing (<testsuites/>), so it has no close tag to insert before.
	rootStart, rootEnd int
	rootQName          string
	rootSelf           bool
	hasRoot            bool
}

// parseJUnit scans a JUnit XML document and records the byte ranges of every
// <testsuite> and the verbatim bytes of every <testcase> directly inside one.
func parseJUnit(data []byte) (junitDoc, error) {
	sc := &junitScanner{
		doc:  junitDoc{rootClose: -1},
		data: data,
		dec:  xml.NewDecoder(bytes.NewReader(data)),
	}
	for {
		start := int(sc.dec.InputOffset())
		tok, err := sc.dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sc.doc, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := sc.startElement(t, start); err != nil {
				return sc.doc, err
			}
		case xml.EndElement:
			sc.endElement(t.Name.Local, start)
		}
	}
	return sc.doc, nil
}

// qnameRE captures the qualified element name of an open tag.
var qnameRE = regexp.MustCompile(`^<([^\s/>]+)`)

// junitScanner is the state of one parseJUnit pass.
type junitScanner struct {
	doc   junitDoc
	data  []byte
	dec   *xml.Decoder
	stack []int // indexes into doc.suites of the open suites
}

func (sc *junitScanner) startElement(t xml.StartElement, start int) error {
	end := int(sc.dec.InputOffset())
	switch t.Name.Local {
	case "testsuites":
		sc.openRoot(start, end)
	case "testsuite":
		sc.openSuite(t, start, end)
	case "testcase":
		return sc.testCase(t, start)
	}
	return nil
}

func (sc *junitScanner) openRoot(start, end int) {
	doc := &sc.doc
	doc.hasRoot = true
	doc.rootStart, doc.rootEnd = start, end
	raw := string(sc.data[start:end])
	doc.rootSelf = strings.HasSuffix(raw, "/>")
	if m := qnameRE.FindStringSubmatch(raw); m != nil {
		doc.rootQName = m[1]
	}
}

func (sc *junitScanner) openSuite(t xml.StartElement, start, end int) {
	su := junitSuite{openStart: start, openEnd: end, closeStart: -1}
	if m := qnameRE.FindStringSubmatch(string(sc.data[start:end])); m != nil {
		su.qname = m[1]
	}
	for _, a := range t.Attr {
		if a.Name.Local == "name" {
			su.name = a.Value
		}
	}
	sc.doc.suites = append(sc.doc.suites, su)
	sc.stack = append(sc.stack, len(sc.doc.suites)-1)
}

func (sc *junitScanner) testCase(t xml.StartElement, start int) error {
	// Count outcome child elements (not text inside system-out).
	var outcome struct {
		Failure []struct{} `xml:"failure"`
		Error   []struct{} `xml:"error"`
		Skipped []struct{} `xml:"skipped"`
	}
	if err := sc.dec.DecodeElement(&outcome, &t); err != nil {
		return err
	}
	c := rawCase{raw: string(sc.data[start:int(sc.dec.InputOffset())])}
	for _, a := range t.Attr {
		switch a.Name.Local {
		case "classname":
			c.classname = a.Value
		case "name":
			c.name = a.Value
		}
	}
	c.failure = boolToInt(len(outcome.Failure) > 0)
	c.errors = boolToInt(len(outcome.Error) > 0)
	c.skipped = boolToInt(len(outcome.Skipped) > 0)
	if len(sc.stack) > 0 {
		su := &sc.doc.suites[sc.stack[len(sc.stack)-1]]
		su.cases = append(su.cases, c)
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (sc *junitScanner) endElement(name string, start int) {
	doc := &sc.doc
	switch name {
	case "testsuite":
		idx := sc.stack[len(sc.stack)-1]
		sc.stack = sc.stack[:len(sc.stack)-1]
		if !strings.HasSuffix(string(sc.data[doc.suites[idx].openStart:doc.suites[idx].openEnd]), "/>") {
			doc.suites[idx].closeStart = start
		}
	case "testsuites":
		if !doc.rootSelf {
			doc.rootClose = start
		}
	}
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

// counterRE holds the counter-attribute patterns. Built once at init and only
// read afterwards, so concurrent merges cannot race on it.
var counterRE = func() map[string]*regexp.Regexp {
	m := map[string]*regexp.Regexp{}
	for _, attr := range []string{"tests", "failures", "errors", "skipped"} {
		m[attr] = regexp.MustCompile(`(\s` + attr + `\s*=\s*["'])(\d+)(["'])`)
	}
	return m
}()

// bumpCounters adds the deltas to the tests/failures/errors/skipped attributes
// the open tag already carries (an absent counter is left absent).
func bumpCounters(tag string, deltas map[string]int) string {
	for attr, d := range deltas {
		if d == 0 {
			continue
		}
		re, ok := counterRE[attr]
		if !ok {
			continue
		}
		tag = re.ReplaceAllStringFunc(tag, func(m string) string {
			sub := re.FindStringSubmatch(m)
			n, _ := strconv.Atoi(sub[2])
			return sub[1] + strconv.Itoa(n+d) + sub[3]
		})
	}
	return tag
}

// setCounters sets the tests/failures/errors/skipped attributes the open tag
// already carries to the given absolute values.
func setCounters(tag string, vals map[string]int) string {
	for _, attr := range []string{"tests", "failures", "errors", "skipped"} {
		re := regexp.MustCompile(`(\s` + attr + `\s*=\s*["'])\d+(["'])`)
		v := strconv.Itoa(vals[attr])
		tag = re.ReplaceAllString(tag, "${1}"+v+"${2}")
	}
	return tag
}

var (
	timeAttrRE       = regexp.MustCompile(`(\stime\s*=\s*["'])[^"']*(["'])`)
	timestampAttrRE  = regexp.MustCompile(`(\stimestamp\s*=\s*["'])[^"']*(["'])`)
	timestampValueRE = regexp.MustCompile(`\stimestamp\s*=\s*["']([^"']*)["']`)
	caseTimeRE       = regexp.MustCompile(`^<[^>]*\stime\s*=\s*["']([^"']*)["']`)
)

// firstTimestamp is the timestamp attribute of the first suite of cur ("" when
// it has none), the run time a suite added by the merge is stamped with.
func firstTimestamp(cur []byte, doc junitDoc) string {
	if len(doc.suites) == 0 {
		return ""
	}
	su := doc.suites[0]
	if m := timestampValueRE.FindSubmatch(cur[su.openStart:su.openEnd]); m != nil {
		return string(m[1])
	}
	return ""
}

// freshenTimes rewrites the time and timestamp of a suite added whole by the
// merge: time becomes the sum of the added cases' own times (the old suite's
// time also counted cases that were not added), and timestamp the new run's, so
// the suite no longer claims the earlier run's duration and moment. An absent
// attribute stays absent.
func freshenTimes(tag string, cases []rawCase, timestamp string) string {
	var total float64
	for _, c := range cases {
		if m := caseTimeRE.FindStringSubmatch(c.raw); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				total += v
			}
		}
	}
	tag = timeAttrRE.ReplaceAllString(tag, "${1}"+strconv.FormatFloat(total, 'f', -1, 64)+"${2}")
	if timestamp != "" {
		tag = timestampAttrRE.ReplaceAllString(tag, "${1}"+timestamp+"${2}")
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

// freshCases returns the cases of the old suite that are not yet in have,
// marking them as present.
func freshCases(osu junitSuite, have map[string]bool) []rawCase {
	var fresh []rawCase
	for _, c := range osu.cases {
		if have[c.key()] {
			continue
		}
		have[c.key()] = true
		fresh = append(fresh, c)
	}
	return fresh
}

// suiteIndex returns the index of the suite with the given name, or -1.
func suiteIndex(suites []junitSuite, name string) int {
	for i, su := range suites {
		if su.name == name {
			return i
		}
	}
	return -1
}

// wholeSuiteXML renders a suite of old that cur lacks, carrying only the fresh
// cases, with its counters and times set for them.
func wholeSuiteXML(old []byte, osu junitSuite, fresh []rawCase, curTimestamp string) string {
	var b strings.Builder
	tag := string(old[osu.openStart:osu.openEnd])
	tag = strings.TrimSuffix(tag, "/>")
	tag = strings.TrimSuffix(strings.TrimSuffix(tag, ">"), "/")
	tag = setCounters(tag, caseDeltas(fresh))
	tag = freshenTimes(tag, fresh, curTimestamp)
	b.WriteString(tag + ">\n")
	for _, c := range fresh {
		b.WriteString(c.raw + "\n")
	}
	b.WriteString("</" + osu.qname + ">\n")
	return b.String()
}

// mergeEdits lists the byte edits that add the cases and suites to cur.
func mergeEdits(cur []byte, curDoc junitDoc, add map[int][]rawCase, rootDeltas map[string]int, newSuites []string) []mergeEdit {
	var edits []mergeEdit
	for i, cases := range add {
		edits = append(edits, suiteEdits(cur, curDoc.suites[i], cases)...)
	}
	if curDoc.hasRoot && !(curDoc.rootSelf && len(newSuites) > 0) {
		// The <testsuites> totals follow the merged cases (a self-closing root
		// is rewritten below when suites are added to it).
		rootTag := string(cur[curDoc.rootStart:curDoc.rootEnd])
		if bumped := bumpCounters(rootTag, rootDeltas); bumped != rootTag {
			edits = append(edits, mergeEdit{curDoc.rootStart, curDoc.rootEnd, bumped})
		}
	}
	if len(newSuites) == 0 {
		return edits
	}
	if !curDoc.rootSelf {
		return append(edits, mergeEdit{curDoc.rootClose, curDoc.rootClose, strings.Join(newSuites, "")})
	}
	// Expand <testsuites/> into an open and close tag around the suites.
	open := strings.TrimSuffix(strings.TrimRight(strings.TrimSuffix(bumpCounters(string(cur[curDoc.rootStart:curDoc.rootEnd]), rootDeltas), "/>"), " "), "/")
	return append(edits, mergeEdit{curDoc.rootStart, curDoc.rootEnd, open + ">\n" + strings.Join(newSuites, "") + "</" + curDoc.rootQName + ">"})
}

// suiteEdits lists the edits that add the cases to one suite of cur.
func suiteEdits(cur []byte, su junitSuite, cases []rawCase) []mergeEdit {
	var b strings.Builder
	for _, c := range cases {
		b.WriteString(c.raw + "\n")
	}
	open := bumpCounters(string(cur[su.openStart:su.openEnd]), caseDeltas(cases))
	if su.closeStart < 0 {
		open = strings.TrimSuffix(strings.TrimRight(strings.TrimSuffix(open, "/>"), " "), "/")
		return []mergeEdit{{su.openStart, su.openEnd, open + ">\n" + b.String() + "</" + su.qname + ">"}}
	}
	return []mergeEdit{{su.openStart, su.openEnd, open}, {su.closeStart, su.closeStart, b.String()}}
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
	if len(curDoc.suites) == 0 && !curDoc.hasRoot {
		return nil, false, errors.New("no <testsuite> element to merge into")
	}
	have := caseKeys(curDoc)
	curTimestamp := ""
	if curDoc.hasRoot {
		curTimestamp = firstTimestamp(cur, curDoc)
	}
	add, rootDeltas, newSuites := planMerge(old, oldDoc, curDoc, have, curTimestamp)
	if len(add) == 0 && len(newSuites) == 0 {
		return nil, false, nil
	}
	edits := mergeEdits(cur, curDoc, add, rootDeltas, newSuites)
	sort.Slice(edits, func(a, b int) bool { return edits[a].pos > edits[b].pos })
	out := append([]byte{}, cur...)
	for _, e := range edits {
		out = append(out[:e.pos], append([]byte(e.text), out[e.end:]...)...)
	}
	return out, true, nil
}

// caseKeys returns the classname + name key of every test case in doc.
func caseKeys(doc junitDoc) map[string]bool {
	have := map[string]bool{}
	for _, su := range doc.suites {
		for _, c := range su.cases {
			have[c.key()] = true
		}
	}
	return have
}

// planMerge picks the cases of oldDoc that cur lacks: per target suite index
// of curDoc (add), wholly new suites as XML (newSuites), and the counter
// deltas of every case added, for the <testsuites> totals (rootDeltas).
func planMerge(old []byte, oldDoc, curDoc junitDoc, have map[string]bool, curTimestamp string) (add map[int][]rawCase, rootDeltas map[string]int, newSuites []string) {
	add = map[int][]rawCase{}
	rootDeltas = map[string]int{}
	for _, osu := range oldDoc.suites {
		fresh := freshCases(osu, have)
		if len(fresh) == 0 {
			continue
		}
		for k, v := range caseDeltas(fresh) {
			rootDeltas[k] += v
		}
		target := suiteIndex(curDoc.suites, osu.name)
		if target < 0 && curDoc.hasRoot && osu.qname != "" {
			newSuites = append(newSuites, wholeSuiteXML(old, osu, fresh, curTimestamp))
			continue
		}
		if target < 0 {
			target = len(curDoc.suites) - 1
		}
		add[target] = append(add[target], fresh...)
	}
	return add, rootDeltas, newSuites
}
