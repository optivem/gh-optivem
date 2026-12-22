// Package disabledtests finds, adds and removes the disable annotation a
// story's waiting acceptance tests carry (optivem/gh-optivem#391).
//
// A story's tests reach trunk before its code exists, so after Red each new
// test is disabled with its language's own annotation, whose reason is the
// story's ID and nothing else:
//
//   - Java (JUnit 5): an `@Disabled("#142")` line above the test method;
//   - C# (xUnit): `Skip = "#142"` on the test's `[Fact]` / `[Theory]`
//     attribute, e.g. `[Theory(Skip = "#142")]`;
//   - TypeScript (Playwright): a `test.skip(true, '#142');` line as the first
//     statement of the test body.
//
// The reason is matched exactly: a test disabled for another story
// (`@Disabled("#1420")`, `@Disabled("US-7")`) is never found, changed or
// removed. Finding is line based and deterministic, never agent judgement:
// the code side removes a story's annotations with Enable, and the push check
// compares a diff against Find.
package disabledtests

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Lang is a test language this package reads.
type Lang string

const (
	Java       Lang = "java"
	CSharp     Lang = "csharp"
	TypeScript Lang = "typescript"
)

// LangOf returns the language of a test source file by its extension.
func LangOf(path string) (Lang, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".java":
		return Java, true
	case ".cs":
		return CSharp, true
	case ".ts":
		return TypeScript, true
	}
	return "", false
}

// Reason is the disable reason for a story: its ID and nothing else. A bare
// issue number (`142` or `#142`) becomes `#142`; any other ID (`US-142`,
// `owner/repo#142`) is kept as written.
func Reason(storyID string) string {
	id := strings.TrimSpace(storyID)
	num := strings.TrimPrefix(id, "#")
	if num != "" && strings.Trim(num, "0123456789") == "" {
		return "#" + num
	}
	return id
}

// validReason rejects a reason that cannot sit inside a string literal as is.
func validReason(reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("the disable reason (the story's ID) is empty")
	}
	if strings.ContainsAny(reason, "\"'`\\\r\n") {
		return fmt.Errorf("the disable reason %q holds a quote, backslash or line break; a story ID never does", reason)
	}
	return nil
}

// Test is one test disabled for a story.
type Test struct {
	// File is the source file, as given.
	File string
	// Line is the 1-based line of the disable annotation.
	Line int
	// Annotation is that line, trimmed.
	Annotation string
	// Name is the test the annotation disables: the Java / C# method name
	// (or class name, for a class-level annotation) or the TypeScript title.
	Name string
	// Class is the Java / C# class the test is declared in, fully qualified
	// with its package or namespace (optivem/gh-optivem#401): the nearest
	// class declared above the annotation, or the class it annotates. "" for
	// TypeScript, whose tests are named by their file.
	Class string
}

var (
	javaDisabledRE = regexp.MustCompile(`^\s*@(?:org\.junit\.jupiter\.api\.)?Disabled\s*\(\s*(?:value\s*=\s*)?"([^"]*)"\s*\)\s*$`)
	javaMethodRE   = regexp.MustCompile(`^\s*(?:(?:public|protected|private|static|final|abstract|synchronized)\s+)*(?:<[^>]*>\s*)?[\w<>\[\],.? ]*?\bvoid\s+(\w+)\s*\(`)
	javaClassRE    = regexp.MustCompile(`\b(?:class|interface|record)\s+(\w+)`)
	javaPackageRE  = regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`)

	// classDeclRE is a class declaration a test method belongs to, and
	// csNamespaceRE a C# namespace (block or file-scoped).
	classDeclRE   = regexp.MustCompile(`\b(?:class|record)\s+(\w+)`)
	csNamespaceRE = regexp.MustCompile(`^\s*namespace\s+([\w.]+)`)

	csAttrRE   = regexp.MustCompile(`^(\s*\[\s*(?:[\w.]*\.)?\w*(?:Fact|Theory)\w*)\s*(?:\((.*)\))?\s*\]\s*$`)
	csSkipRE   = regexp.MustCompile(`\bSkip\s*=\s*"([^"]*)"`)
	csMethodRE = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|async|virtual|override|new|unsafe)\s+)+[\w<>\[\],.? ]*?\b(\w+)\s*\(`)

	tsSkipRE     = regexp.MustCompile("^\\s*test\\.skip\\(\\s*true\\s*,\\s*(['\"`])(.*?)['\"`]\\s*\\)\\s*;?\\s*$")
	tsTestRE     = regexp.MustCompile("\\btest\\s*\\(\\s*(['\"`])((?:[^'\"`\\\\]|\\\\.)*)['\"`]")
	tsTestOpenRE = regexp.MustCompile(`\btest\s*\(\s*$`)
	// tsBodyOpenRE is the line that opens a test callback's body: an arrow
	// `=> {` or a function's `) {`, never the `({` of a destructured
	// parameter list split over several lines.
	tsBodyOpenRE  = regexp.MustCompile(`(=>\s*|\)\s*)\{\s*$`)
	tsTitleLineRE = regexp.MustCompile("^\\s*(['\"`])((?:[^'\"`\\\\]|\\\\.)*)['\"`]")
)

// lines splits src into lines without their line endings, and reports the
// file's line ending ("\r\n" when it uses it, else "\n").
func lines(src []byte) ([]string, string) {
	text := string(src)
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	ls := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	return ls, eol
}

func join(ls []string, eol string) []byte { return []byte(strings.Join(ls, eol)) }

// Find returns the tests in one source file disabled with exactly reason.
func Find(lang Lang, file string, src []byte, reason string) ([]Test, error) {
	if err := validReason(reason); err != nil {
		return nil, err
	}
	ls, _ := lines(src)
	switch lang {
	case Java:
		return findJava(file, ls, reason), nil
	case CSharp:
		return findCSharp(file, ls, reason), nil
	case TypeScript:
		return findTypeScript(file, ls, reason), nil
	}
	return nil, fmt.Errorf("%s: unknown test language %q", file, lang)
}

// FindJava returns the Java tests in src disabled with `@Disabled("<reason>")`.
func FindJava(file string, src []byte, reason string) ([]Test, error) {
	return Find(Java, file, src, reason)
}

// FindCSharp returns the C# tests in src whose [Fact] / [Theory] carries
// `Skip = "<reason>"`.
func FindCSharp(file string, src []byte, reason string) ([]Test, error) {
	return Find(CSharp, file, src, reason)
}

// FindTypeScript returns the Playwright tests in src whose body holds
// `test.skip(true, '<reason>');`.
func FindTypeScript(file string, src []byte, reason string) ([]Test, error) {
	return Find(TypeScript, file, src, reason)
}

func findJava(file string, ls []string, reason string) []Test {
	var out []Test
	for i, l := range ls {
		m := javaDisabledRE.FindStringSubmatch(l)
		if m == nil || m[1] != reason {
			continue
		}
		name := javaTarget(ls, i+1)
		cls := enclosingClass(ls, i)
		if d := nextDecl(ls, i+1); name != "" && !javaMethodRE.MatchString(d) && javaClassRE.MatchString(d) {
			cls = name // a class-level annotation: the class it annotates
		}
		out = append(out, Test{File: file, Line: i + 1, Annotation: strings.TrimSpace(l), Name: name, Class: qualify(firstMatch(ls, javaPackageRE), cls)})
	}
	return out
}

// nextDecl is the first line from from on that is not blank, a comment or an
// annotation: the declaration an annotation block belongs to.
func nextDecl(ls []string, from int) string {
	for j := from; j < len(ls); j++ {
		t := strings.TrimSpace(ls[j])
		if t == "" || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, ")") || strings.HasPrefix(t, "\"") {
			continue
		}
		return ls[j]
	}
	return ""
}

// enclosingClass is the name of the nearest class declared above line i,
// comment lines skipped; "" for none.
func enclosingClass(ls []string, i int) string {
	for j := i - 1; j >= 0; j-- {
		t := strings.TrimSpace(ls[j])
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") {
			continue
		}
		if m := classDeclRE.FindStringSubmatch(t); m != nil {
			return m[1]
		}
	}
	return ""
}

// firstMatch is the first submatch of re in ls, "" for none.
func firstMatch(ls []string, re *regexp.Regexp) string {
	for _, l := range ls {
		if m := re.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	return ""
}

// qualify joins a package or namespace and a class name; "" when the class is
// unknown.
func qualify(pkg, cls string) string {
	if cls == "" {
		return ""
	}
	if pkg == "" {
		return cls
	}
	return pkg + "." + cls
}

// javaTarget names the method (or class) the annotation block at from belongs
// to: the first declaration after it.
func javaTarget(ls []string, from int) string {
	for j := from; j < len(ls); j++ {
		if m := javaMethodRE.FindStringSubmatch(ls[j]); m != nil {
			return m[1]
		}
		t := strings.TrimSpace(ls[j])
		if t == "" || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") {
			continue
		}
		if m := javaClassRE.FindStringSubmatch(t); m != nil {
			return m[1]
		}
		if strings.HasPrefix(t, ")") || strings.HasPrefix(t, "\"") {
			continue // the rest of a multi-line annotation
		}
		return ""
	}
	return ""
}

func findCSharp(file string, ls []string, reason string) []Test {
	var out []Test
	for i, l := range ls {
		m := csAttrRE.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		s := csSkipRE.FindStringSubmatch(m[2])
		if s == nil || s[1] != reason {
			continue
		}
		name := ""
		for j := i + 1; j < len(ls); j++ {
			t := strings.TrimSpace(ls[j])
			if t == "" || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "//") {
				continue
			}
			if mm := csMethodRE.FindStringSubmatch(ls[j]); mm != nil {
				name = mm[1]
			}
			break
		}
		out = append(out, Test{File: file, Line: i + 1, Annotation: strings.TrimSpace(l), Name: name, Class: qualify(firstMatch(ls, csNamespaceRE), enclosingClass(ls, i))})
	}
	return out
}

func findTypeScript(file string, ls []string, reason string) []Test {
	var out []Test
	for i, l := range ls {
		m := tsSkipRE.FindStringSubmatch(l)
		if m == nil || m[2] != reason {
			continue
		}
		out = append(out, Test{File: file, Line: i + 1, Annotation: strings.TrimSpace(l), Name: tsEnclosingTitle(ls, i)})
	}
	return out
}

// tsEnclosingTitle is the title of the nearest test declared above line i.
func tsEnclosingTitle(ls []string, i int) string {
	for j := i - 1; j >= 0; j-- {
		if m := tsTestRE.FindStringSubmatch(ls[j]); m != nil {
			return m[2]
		}
		if tsTestOpenRE.MatchString(ls[j]) {
			for k := j + 1; k < i; k++ {
				if m := tsTitleLineRE.FindStringSubmatch(ls[k]); m != nil {
					return m[2]
				}
			}
			return ""
		}
	}
	return ""
}

// Disable disables every test named name in src with the language's
// annotation for reason, and returns the new source and how many tests it
// disabled. A test already disabled with exactly reason is left as is (and
// counted); one disabled for another reason is an error, as is a name that is
// not declared in src (n == 0 with no error means the name is not in src).
func Disable(lang Lang, file string, src []byte, name, reason string) ([]byte, int, error) {
	if err := validReason(reason); err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, 0, fmt.Errorf("%s: empty test name", file)
	}
	ls, eol := lines(src)
	var n int
	var err error
	switch lang {
	case Java:
		ls, n, err = disableJava(file, ls, name, reason)
	case CSharp:
		ls, n, err = disableCSharp(file, ls, name, reason)
	case TypeScript:
		ls, n, err = disableTypeScript(file, ls, name, reason)
	default:
		return nil, 0, fmt.Errorf("%s: unknown test language %q", file, lang)
	}
	if err != nil {
		return nil, 0, err
	}
	return join(ls, eol), n, nil
}

func indentOf(l string) string { return l[:len(l)-len(strings.TrimLeft(l, " \t"))] }

func insert(ls []string, at int, l string) []string {
	return slices.Insert(ls, at, l)
}

func disableJava(file string, ls []string, name, reason string) ([]string, int, error) {
	n := 0
	for i := 0; i < len(ls); i++ {
		m := javaMethodRE.FindStringSubmatch(ls[i])
		if m == nil || m[1] != name {
			continue
		}
		// The method's annotation block: the contiguous annotation lines
		// right above it.
		top := i
		for top > 0 && strings.HasPrefix(strings.TrimSpace(ls[top-1]), "@") {
			top--
		}
		done := false
		for j := top; j < i; j++ {
			if d := javaDisabledRE.FindStringSubmatch(ls[j]); d != nil {
				if d[1] != reason {
					return nil, 0, fmt.Errorf("%s:%d: test %s is already disabled for %q, not %q", file, j+1, name, d[1], reason)
				}
				done = true
			}
		}
		n++
		if done {
			continue
		}
		ls = insert(ls, i, indentOf(ls[i])+`@Disabled("`+reason+`")`)
		i++
	}
	if n > 0 {
		ls = ensureJavaImport(ls)
	}
	return ls, n, nil
}

// ensureJavaImport adds `import org.junit.jupiter.api.Disabled;` unless the
// file already imports it (or the whole package).
func ensureJavaImport(ls []string) []string {
	last, pkg := -1, -1
	for i, l := range ls {
		t := strings.TrimSpace(l)
		if t == "import org.junit.jupiter.api.Disabled;" || t == "import org.junit.jupiter.api.*;" {
			return ls
		}
		if strings.HasPrefix(t, "import ") {
			last = i
		}
		if pkg < 0 && strings.HasPrefix(t, "package ") {
			pkg = i
		}
	}
	const imp = "import org.junit.jupiter.api.Disabled;"
	switch {
	case last >= 0:
		return insert(ls, last+1, imp)
	case pkg >= 0:
		return insert(insert(ls, pkg+1, ""), pkg+2, imp)
	}
	return insert(ls, 0, imp)
}

func disableCSharp(file string, ls []string, name, reason string) ([]string, int, error) {
	n := 0
	for i := range ls {
		m := csMethodRE.FindStringSubmatch(ls[i])
		if m == nil || m[1] != name || strings.HasPrefix(strings.TrimSpace(ls[i]), "[") {
			continue
		}
		attr := -1
		for j := i - 1; j >= 0; j-- {
			t := strings.TrimSpace(ls[j])
			if t == "" || strings.HasPrefix(t, "//") {
				continue
			}
			if !strings.HasPrefix(t, "[") {
				break
			}
			if csAttrRE.MatchString(ls[j]) {
				attr = j
				break
			}
		}
		if attr < 0 {
			return nil, 0, fmt.Errorf("%s:%d: test %s has no [Fact] or [Theory] attribute on a line of its own to carry Skip", file, i+1, name)
		}
		a := csAttrRE.FindStringSubmatch(ls[attr])
		if s := csSkipRE.FindStringSubmatch(a[2]); s != nil {
			if s[1] != reason {
				return nil, 0, fmt.Errorf("%s:%d: test %s is already disabled for %q, not %q", file, attr+1, name, s[1], reason)
			}
			n++
			continue
		}
		skip := `Skip = "` + reason + `"`
		args := strings.TrimSpace(a[2])
		if args == "" {
			args = skip
		} else {
			args += ", " + skip
		}
		ls[attr] = a[1] + "(" + args + ")]"
		n++
	}
	return ls, n, nil
}

func disableTypeScript(file string, ls []string, name, reason string) ([]string, int, error) {
	n := 0
	for i := 0; i < len(ls); i++ {
		decl := false
		if m := tsTestRE.FindStringSubmatch(ls[i]); m != nil && m[2] == name {
			decl = true
		} else if tsTestOpenRE.MatchString(ls[i]) && i+1 < len(ls) {
			if m := tsTitleLineRE.FindStringSubmatch(ls[i+1]); m != nil && m[2] == name {
				decl = true
			}
		}
		if !decl {
			continue
		}
		open := -1
		for j := i; j < len(ls); j++ {
			if tsBodyOpenRE.MatchString(ls[j]) {
				open = j
				break
			}
		}
		if open < 0 {
			return nil, 0, fmt.Errorf("%s:%d: test %q has no body opening `{` to put test.skip in", file, i+1, name)
		}
		n++
		if open+1 < len(ls) {
			if s := tsSkipRE.FindStringSubmatch(ls[open+1]); s != nil {
				if s[2] != reason {
					return nil, 0, fmt.Errorf("%s:%d: test %q is already disabled for %q, not %q", file, open+2, name, s[2], reason)
				}
				i = open
				continue
			}
		}
		indent := indentOf(ls[i]) + "    "
		if open+1 < len(ls) && strings.TrimSpace(ls[open+1]) != "" && strings.TrimSpace(ls[open+1]) != "})" && !strings.HasPrefix(strings.TrimSpace(ls[open+1]), "}") {
			indent = indentOf(ls[open+1])
		}
		ls = insert(ls, open+1, indent+"test.skip(true, '"+reason+"');")
		i = open + 1
	}
	return ls, n, nil
}

// Enable removes every disable annotation for exactly reason from src and
// returns the new source and the tests it enabled. Java and TypeScript lose
// the annotation line; C# loses `Skip = "<reason>"` from the attribute
// (`[Theory(Skip = "#142")]` becomes `[Theory]`). A test disabled for another
// reason is untouched.
func Enable(lang Lang, file string, src []byte, reason string) ([]byte, []Test, error) {
	found, err := Find(lang, file, src, reason)
	if err != nil || len(found) == 0 {
		return src, nil, err
	}
	ls, eol := lines(src)
	for k := len(found) - 1; k >= 0; k-- {
		i := found[k].Line - 1
		if lang != CSharp {
			ls = slices.Delete(ls, i, i+1)
			continue
		}
		a := csAttrRE.FindStringSubmatch(ls[i])
		var kept []string
		for _, arg := range splitArgs(a[2]) {
			if s := csSkipRE.FindStringSubmatch(arg); s != nil && strings.TrimSpace(arg) == s[0] && s[1] == reason {
				continue
			}
			kept = append(kept, strings.TrimSpace(arg))
		}
		if len(kept) == 0 {
			ls[i] = a[1] + "]"
		} else {
			ls[i] = a[1] + "(" + strings.Join(kept, ", ") + ")]"
		}
	}
	return join(ls, eol), found, nil
}

// splitArgs splits an attribute's argument list on top-level commas.
func splitArgs(s string) []string {
	var out []string
	depth, quoted, start := 0, false, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' && (i == 0 || s[i-1] != '\\'):
			quoted = !quoted
		case quoted:
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == ',' && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if strings.TrimSpace(s[start:]) != "" {
		out = append(out, s[start:])
	}
	return out
}

// sourceFiles lists the Java, C# and TypeScript files under dirs (a dir may
// also be a single file), skipping build and dependency folders. A dir that
// does not exist is an error.
func sourceFiles(dirs []string) ([]string, error) {
	var files []string
	for _, d := range dirs {
		info, err := os.Stat(d)
		if err != nil {
			return nil, fmt.Errorf("test dir: %w", err)
		}
		if !info.IsDir() {
			if _, ok := LangOf(d); ok {
				files = append(files, d)
			}
			continue
		}
		err = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				switch e.Name() {
				case "node_modules", ".git", "bin", "obj", "build", "target", "dist":
					return filepath.SkipDir
				}
				return nil
			}
			if _, ok := LangOf(p); ok {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// FindInDirs returns every test under dirs disabled with exactly reason, in
// file and line order.
func FindInDirs(dirs []string, reason string) ([]Test, error) {
	if err := validReason(reason); err != nil {
		return nil, err
	}
	files, err := sourceFiles(dirs)
	if err != nil {
		return nil, err
	}
	var out []Test
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(string(src), reason) {
			continue
		}
		lang, _ := LangOf(f)
		found, err := Find(lang, f, src, reason)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	return out, nil
}

// Names returns the distinct test names of found, in order.
func Names(found []Test) []string {
	var out []string
	for _, t := range found {
		if t.Name != "" && !slices.Contains(out, t.Name) {
			out = append(out, t.Name)
		}
	}
	return out
}

// DisableInDirs disables each named test under dirs for reason and returns
// the files it changed. All or nothing: a name declared nowhere under dirs,
// a name declared in more than one file (it cannot tell which one is the
// story's, so it never disables an extra test), or a test already disabled
// for another reason, is an error and no file is written.
func DisableInDirs(dirs, names []string, reason string) ([]string, error) {
	if err := validReason(reason); err != nil {
		return nil, err
	}
	files, err := sourceFiles(dirs)
	if err != nil {
		return nil, err
	}
	type change struct {
		path string
		mode fs.FileMode
		out  []byte
	}
	var changes []change
	found := map[string][]string{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		lang, _ := LangOf(f)
		cur := src
		for _, name := range names {
			if !strings.Contains(string(cur), name) {
				continue
			}
			out, n, err := Disable(lang, f, cur, name, reason)
			if err != nil {
				return nil, err
			}
			if n > 0 {
				found[name] = append(found[name], f)
				cur = out
			}
		}
		if string(cur) != string(src) {
			info, err := os.Stat(f)
			if err != nil {
				return nil, err
			}
			changes = append(changes, change{path: f, mode: info.Mode().Perm(), out: cur})
		}
	}
	var missing, ambiguous []string
	for _, n := range names {
		switch len(found[n]) {
		case 0:
			missing = append(missing, n)
		case 1:
		default:
			ambiguous = append(ambiguous, fmt.Sprintf("%s (in %s)", n, strings.Join(found[n], ", ")))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no test named %s under %s; nothing was disabled", strings.Join(missing, ", "), strings.Join(dirs, ", "))
	}
	if len(ambiguous) > 0 {
		return nil, fmt.Errorf("test name declared in more than one file, so the story's test is ambiguous: %s; nothing was disabled", strings.Join(ambiguous, "; "))
	}
	var changed []string
	for _, c := range changes {
		if err := os.WriteFile(c.path, c.out, c.mode); err != nil {
			return changed, err
		}
		changed = append(changed, c.path)
	}
	return changed, nil
}

// EnableInDirs removes reason's disable annotations from every file under
// dirs and returns the tests it enabled.
func EnableInDirs(dirs []string, reason string) ([]Test, error) {
	if err := validReason(reason); err != nil {
		return nil, err
	}
	files, err := sourceFiles(dirs)
	if err != nil {
		return nil, err
	}
	var enabled []Test
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(string(src), reason) {
			continue
		}
		lang, _ := LangOf(f)
		out, found, err := Enable(lang, f, src, reason)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			continue
		}
		info, err := os.Stat(f)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(f, out, info.Mode().Perm()); err != nil {
			return enabled, err
		}
		enabled = append(enabled, found...)
	}
	return enabled, nil
}

// Declared returns the names of names that a test under dirs still has, in
// order. Nothing is written.
func Declared(dirs, names []string, reason string) ([]string, error) {
	files, err := sourceFiles(dirs)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		lang, _ := LangOf(f)
		for _, name := range names {
			if found[name] || !strings.Contains(string(src), name) {
				continue
			}
			_, n, err := Disable(lang, f, src, name, reason)
			if err != nil {
				return nil, err
			}
			found[name] = n > 0
		}
	}
	var out []string
	for _, n := range names {
		if found[n] {
			out = append(out, n)
		}
	}
	return out, nil
}
