package ticketstatus

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FailedTest is one failing <testcase> of a JUnit XML report: it has a
// <failure> or <error> child.
type FailedTest struct {
	Name      string // the testcase name attribute
	Classname string // the testcase classname attribute
	File      string // the report it was read from
}

// String names the test the way comments and the regression ticket show it.
func (f FailedTest) String() string {
	if f.Classname == "" || strings.HasPrefix(f.Name, f.Classname) {
		return f.Name
	}
	return f.Name + " (" + f.Classname + ")"
}

// JUnitResults is what ReadJUnitResults found in a results directory.
type JUnitResults struct {
	Reports int          // JUnit reports read
	Tests   int          // testcases in them
	Failed  []FailedTest // failing testcases, in report order
	Skipped []string     // .xml files that are not JUnit reports (another root element)
}

// ReadJUnitResults reads every *.xml file under dir (recursively) as a JUnit
// report: Maven surefire/failsafe TEST-*.xml, the .NET JUnit logger, the
// Playwright junit reporter, all `<testsuites>` or `<testsuite>` at the root.
// An .xml file with another root element (e.g. failsafe-summary.xml) is not a
// report and is listed in Skipped. A missing directory, no JUnit report in
// it, or a report that is not well-formed XML is an error naming the
// directory or file: the results are never guessed.
func ReadJUnitResults(dir string) (JUnitResults, error) {
	var res JUnitResults
	info, err := os.Stat(dir)
	if err != nil {
		return res, fmt.Errorf("ticketstatus: read test results %s: %w", dir, err)
	}
	if !info.IsDir() {
		return res, fmt.Errorf("ticketstatus: test results %s is not a directory", dir)
	}
	var files []string
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.IsDir() && strings.EqualFold(filepath.Ext(p), ".xml") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("ticketstatus: read test results %s: %w", dir, err)
	}
	sort.Strings(files)
	for _, f := range files {
		isReport, tests, failed, err := readJUnitFile(f)
		if err != nil {
			return res, fmt.Errorf("ticketstatus: test results %s: %s is not a readable JUnit report: %w", dir, f, err)
		}
		if !isReport {
			res.Skipped = append(res.Skipped, f)
			continue
		}
		res.Reports++
		res.Tests += tests
		res.Failed = append(res.Failed, failed...)
	}
	if res.Reports == 0 {
		return res, fmt.Errorf("ticketstatus: test results %s: no JUnit XML report found (want *.xml files with a <testsuites> or <testsuite> root)", dir)
	}
	return res, nil
}

// junitCase is one <testcase>.
type junitCase struct {
	Name      string    `xml:"name,attr"`
	Classname string    `xml:"classname,attr"`
	Failure   *struct{} `xml:"failure"`
	Error     *struct{} `xml:"error"`
}

// readJUnitFile streams one file: isReport is false when its root element is
// neither testsuites nor testsuite.
func readJUnitFile(path string) (isReport bool, tests int, failed []FailedTest, err error) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0, nil, err
	}
	defer f.Close()
	dec := xml.NewDecoder(f)
	dec.Strict = true
	root := ""
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return false, 0, nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if root == "" {
			root = se.Name.Local
			if root != "testsuites" && root != "testsuite" {
				return false, 0, nil, nil
			}
			continue
		}
		if se.Name.Local != "testcase" {
			continue
		}
		var c junitCase
		if err := dec.DecodeElement(&c, &se); err != nil {
			return false, 0, nil, err
		}
		tests++
		if c.Failure != nil || c.Error != nil {
			failed = append(failed, FailedTest{Name: strings.TrimSpace(c.Name), Classname: strings.TrimSpace(c.Classname), File: path})
		}
	}
	if root == "" {
		return false, 0, nil, errors.New("no root element")
	}
	return true, tests, failed, nil
}

// TestMatches reports whether the JUnit testcase name names the recorded
// test (a name of a story's Story tests comment: the Java or C# test method,
// the Playwright test title, as internal/atdd/disabledtests finds them).
//
// The rule: the recorded name equals one of the testcase name's forms:
//   - the name itself;
//   - the name without its parameters: a trailing `[...]` index (JUnit 5
//     parameterized, `place(String)[2]`) and, when the part before the first
//     `(` has no space, everything from that `(` (`place()`,
//     `Ns.Cls.Place(sku: "A")`);
//   - for a name with no space, its last `.` segment (the .NET JUnit logger
//     writes `Namespace.Class.Method`);
//   - the last ` › ` segment (Playwright: `describe › title`).
//
// Or, for a recorded name with a space (a Playwright title), the name ends
// with " " + the recorded name (older Playwright joins the title path with
// spaces). Matching is exact and case-sensitive otherwise.
func TestMatches(name, recorded string) bool {
	recorded = strings.TrimSpace(recorded)
	if recorded == "" {
		return false
	}
	for _, c := range nameForms(strings.TrimSpace(name)) {
		if c == recorded {
			return true
		}
	}
	return strings.Contains(recorded, " ") && strings.HasSuffix(strings.TrimSpace(name), " "+recorded)
}

// nameForms lists the forms of a testcase name TestMatches compares.
func nameForms(n string) []string {
	forms := []string{n}
	p := n
	for strings.HasSuffix(p, "]") {
		i := strings.LastIndex(p, "[")
		if i <= 0 {
			break
		}
		p = strings.TrimSpace(p[:i])
	}
	if i := strings.Index(p, "("); i > 0 && !strings.Contains(p[:i], " ") {
		p = p[:i]
	}
	forms = append(forms, p)
	if !strings.Contains(p, " ") {
		if i := strings.LastIndex(p, "."); i >= 0 && i < len(p)-1 {
			forms = append(forms, p[i+1:])
		}
	}
	if i := strings.LastIndex(n, " › "); i >= 0 {
		forms = append(forms, strings.TrimSpace(n[i+len(" › "):]))
	}
	return forms
}
