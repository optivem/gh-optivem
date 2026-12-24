package kickoff

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// prepareSampleUseCases clears UC-001 for the user's first use case before
// the narratives are written. The shop sample's narrative is deleted, but only
// with the very text the scaffold shipped: the user's own first use case can
// have the same file name. The greeting sample stays, renumbered to UC-000
// (renumberGreetingSample).
func prepareSampleUseCases(l Layout) error {
	origin, err := sampleFileOrigin(l)
	if err != nil {
		return err
	}
	if origin == originSample {
		if err := os.Remove(l.Abs(l.sampleUseCaseFile())); err != nil {
			return fmt.Errorf("remove sample use case %s: %w", l.sampleUseCaseFile(), err)
		}
	}
	return renumberGreetingSample(l)
}

// fileOrigin is whose file has the name of the shop sample's use case.
type fileOrigin int

const (
	originNone    fileOrigin = iota // there is no such file
	originUser                      // the user's own
	originSample                    // the shop sample as it was shipped
	originUnclear                   // it has text of the sample, but was changed
)

// shopSampleHashes are the texts in which optivem/shop shipped the file, up to
// its move to a folder per use case.
var shopSampleHashes = []string{
	"538d23bef215e3182a45cdb29bd1969882dc29f9b37fce7addb563abcb0f3b71", // optivem/shop@de8e76c24
	"f45cf0dc7132275a8c9e6a9b323d5aab26d62cbce32b9a075a66a97a37fb8c0c", // optivem/shop@308306355
}

// shopSampleSteps is the first step of each of those texts.
var shopSampleSteps = []string{
	"1. Customer enters SKU, quantity, country (and optional coupon).",
	"1. The customer submits an order for a product: its SKU, a quantity, a country and, optionally, a coupon code.",
}

func sampleFileOrigin(l Layout) (fileOrigin, error) {
	data, err := os.ReadFile(l.Abs(l.sampleUseCaseFile()))
	if errors.Is(err, fs.ErrNotExist) {
		return originNone, nil
	}
	if err != nil {
		return originNone, fmt.Errorf("check whether %s is the shop sample: %w", l.sampleUseCaseFile(), err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if slices.Contains(shopSampleHashes, fmt.Sprintf("%x", sha256.Sum256([]byte(text)))) {
		return originSample, nil
	}
	if slices.ContainsFunc(shopSampleSteps, func(step string) bool { return strings.Contains(text, step) }) {
		return originUnclear, nil
	}
	return originUser, nil
}

var (
	// sampleIDRe matches the sample's use case id and its criterion ids.
	sampleIDRe = regexp.MustCompile(`\bUC-001\b`)
	// sampleIndexRe matches the sample's entries in the use cases index:
	// its folder link, its title and its table row.
	sampleIndexRe = regexp.MustCompile(`UC-001(-greet-user\b| Greet User\b| \| \[Greet User\])`)
	// sampleTestTagRe matches a quoted criterion tag of the sample's tests:
	// @Tag("UC-001.1") in Java, [Trait("tag", "UC-001.1")] in .NET and
	// criteria('UC-001.1') in TypeScript.
	sampleTestTagRe = regexp.MustCompile(`(["'])UC-001\.(\d+)(["'])`)
	// renumberedTestTagRe matches such a tag after the renumbering.
	renumberedTestTagRe = regexp.MustCompile(`["']UC-000\.\d+["']`)
)

// sampleTestExts are the test source files whose tags are renumbered.
var sampleTestExts = map[string]bool{".java": true, ".cs": true, ".ts": true}

// sampleTestSkipDirs are build output and dependency folders under the
// system tests that are never rewritten.
var sampleTestSkipDirs = map[string]bool{"node_modules": true, "bin": true, "obj": true, "build": true, "target": true, ".gradle": true}

// sampleTargetExists is replaced in tests.
var sampleTargetExists = fileExists

// renumberGreetingSample renumbers the greeting sample from UC-001 to UC-000:
// its use case folder, the ids inside it, its entries in the use cases index
// and the criterion tags of the system tests. It does nothing once the folder
// is renumbered (or when the repo has no greeting sample).
func renumberGreetingSample(l Layout) error {
	from := l.Abs(path.Join(l.UseCasesRel(), greetingSampleFolder))
	to := l.Abs(path.Join(l.UseCasesRel(), renumberedSampleFolder))
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check the greeting sample %s: %w", greetingSampleFolder, err)
	}
	if !info.IsDir() {
		return nil
	}
	ok, err := sampleTargetExists(to)
	if err != nil {
		return fmt.Errorf("renumber the greeting sample: check %s: %w", renumberedSampleFolder, err)
	}
	if ok {
		return fmt.Errorf("renumber the greeting sample: %s already exists next to %s; remove one of them", renumberedSampleFolder, greetingSampleFolder)
	}
	// The folder is renamed last: until then a re-run still finds it and
	// finishes every rewrite, which are all safe to repeat.
	if err := rewriteTree(from, func(string) bool { return true }, func(s string) string {
		return sampleIDRe.ReplaceAllString(s, "UC-000")
	}); err != nil {
		return err
	}
	if err := rewriteFile(l.Abs(path.Join(l.UseCasesRel(), "README.md")), func(s string) string {
		return sampleIndexRe.ReplaceAllString(s, "UC-000$1")
	}); err != nil {
		return err
	}
	if err := rewriteTree(l.Abs(SystemTestDir), func(p string) bool { return sampleTestExts[filepath.Ext(p)] }, func(s string) string {
		return sampleTestTagRe.ReplaceAllString(s, "${1}UC-000.${2}${3}")
	}); err != nil {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("renumber the greeting sample: %w", err)
	}
	return nil
}

// rewriteTree applies edit to every file under dir that keep accepts. A
// missing dir is skipped.
func rewriteTree(dir string, keep func(string) bool, edit func(string) string) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && sampleTestSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !keep(p) {
			return nil
		}
		return rewriteFile(p, edit)
	})
}

// rewriteFile writes edit(content) back when it changed. A missing file is
// skipped.
func rewriteFile(p string, edit func(string) string) error {
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("renumber the greeting sample: read %s: %w", p, err)
	}
	if out := edit(string(data)); out != string(data) {
		if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
			return fmt.Errorf("renumber the greeting sample: write %s: %w", p, err)
		}
	}
	return nil
}

// validateNarratives is replaced in tests.
var validateNarratives = func(l Layout) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate gh-optivem binary: %w", err)
	}
	cmd := exec.Command(exe, "spec", "validate")
	cmd.Dir = l.Root
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("`gh optivem spec validate` failed on the generated use cases; re-run `gh optivem kickoff --feedback \"...\"` or fix them by hand:\n%s", strings.TrimSpace(out.String()))
	}
	return nil
}

// ValidateNarratives runs `gh optivem spec validate` over the use cases.
func ValidateNarratives(l Layout) error { return validateNarratives(l) }
