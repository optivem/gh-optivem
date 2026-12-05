package runner

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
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
// test case (classname + name), the newer result winning:
//
//   - a file the run did not touch stays as it is;
//   - a file the run deleted (e.g. the runner cleaned its results dir) is
//     restored, since the filtered run did not re-run those tests;
//   - a file the run rewrote keeps every new test case and gets back the
//     earlier test cases the run did not produce.
//
// Only files that existed before the run are considered, so results of suites
// the run did not touch are never rewritten. Returns the number of files
// restored or merged.
func (s resultSnapshot) mergeInto() (int, error) {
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

// rawCase is one <testcase> element kept verbatim (attributes + inner XML) so
// it can be written back unchanged.
type rawCase struct {
	Attrs []xml.Attr `xml:",any,attr"`
	Inner string     `xml:",innerxml"`
}

func (c rawCase) attr(name string) string {
	for _, a := range c.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (c rawCase) key() string { return c.attr("classname") + "\x00" + c.attr("name") }

func (c rawCase) render() string {
	var b strings.Builder
	b.WriteString("<testcase")
	for _, a := range c.Attrs {
		b.WriteString(" ")
		b.WriteString(a.Name.Local)
		b.WriteString(`="`)
		_ = xml.EscapeText(&b, []byte(a.Value))
		b.WriteString(`"`)
	}
	if c.Inner == "" {
		b.WriteString("/>")
		return b.String()
	}
	b.WriteString(">")
	b.WriteString(c.Inner)
	b.WriteString("</testcase>")
	return b.String()
}

// junitCases returns the <testcase> elements of a JUnit XML document, wrapped
// in <testsuites> or a bare <testsuite>.
func junitCases(data []byte) ([]rawCase, error) {
	var multi struct {
		Suites []struct {
			Cases []rawCase `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal(data, &multi); err == nil && len(multi.Suites) > 0 {
		var out []rawCase
		for _, s := range multi.Suites {
			out = append(out, s.Cases...)
		}
		return out, nil
	}
	var single struct {
		Cases []rawCase `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &single); err != nil {
		return nil, err
	}
	return single.Cases, nil
}

var selfClosingSuiteRE = regexp.MustCompile(`<testsuite\b[^>]*/>`)

// mergeJUnit adds to cur every test case of old whose classname + name cur
// does not have, inside cur's last <testsuite>. Suite counters keep the newest
// run's values. ok is false when there was nothing to add.
func mergeJUnit(old, cur []byte) ([]byte, bool, error) {
	oldCases, err := junitCases(old)
	if err != nil {
		// An unparseable earlier file has nothing to contribute.
		return nil, false, nil
	}
	curCases, err := junitCases(cur)
	if err != nil {
		return nil, false, fmt.Errorf("parse new results: %w", err)
	}
	have := make(map[string]bool, len(curCases))
	for _, c := range curCases {
		have[c.key()] = true
	}
	var add strings.Builder
	for _, c := range oldCases {
		if have[c.key()] {
			continue
		}
		have[c.key()] = true
		add.WriteString(c.render())
		add.WriteString("\n")
	}
	if add.Len() == 0 {
		return nil, false, nil
	}
	if i := bytes.LastIndex(cur, []byte("</testsuite>")); i >= 0 {
		out := append([]byte{}, cur[:i]...)
		out = append(out, add.String()...)
		return append(out, cur[i:]...), true, nil
	}
	locs := selfClosingSuiteRE.FindAllIndex(cur, -1)
	if len(locs) == 0 {
		return nil, false, errors.New("no <testsuite> element to merge into")
	}
	last := locs[len(locs)-1]
	open := strings.TrimSuffix(strings.TrimRight(string(cur[last[0]:last[1]-2]), " "), "/")
	out := append([]byte{}, cur[:last[0]]...)
	out = append(out, open+">\n"+add.String()+"</testsuite>"...)
	return append(out, cur[last[1]:]...), true, nil
}
