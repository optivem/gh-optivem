package main

import (
	"fmt"
	"regexp"
	"strings"
)

// defaultProductCodeGlobs are the product-code paths the plugin's commit.sh
// uses when the repo sets no productCodePaths. "*" and "**" both match across "/".
var defaultProductCodeGlobs = []string{"src/**", "system/**", "system-test/**"}

var (
	claudeCoAuthorRe = regexp.MustCompile(`(?im)^Co-Authored-By:\s*Claude`)
	genericSubjectRe = regexp.MustCompile(`(?i)^(sync(ed)?( all)? changes|sync|update[sd]?|changes|wip|commit)\.?$`)
)

// commitSubject is the first line of msg, trimmed.
func commitSubject(msg string) string {
	first, _, _ := strings.Cut(msg, "\n")
	return strings.TrimSpace(first)
}

// globMatches reports whether path matches glob, where "*" and "**" both match
// across "/" (the same reading as the plugin's commit.sh).
func globMatches(glob, path string) bool {
	parts := strings.Split(strings.ReplaceAll(glob, "**", "*"), "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile("^" + strings.Join(parts, ".*") + "$")
	return err == nil && re.MatchString(path)
}

// refuseGenericMessage refuses a Claude-made commit (a Co-Authored-By: Claude
// line in the message or a --trailer) whose subject is generic ("Sync changes",
// "Update", "WIP") when any of files is product code. It names the first such
// file, as the plugin's commit.sh does.
func refuseGenericMessage(msg string, trailers, files []string) error {
	full := msg + "\n" + strings.Join(trailers, "\n")
	subj := commitSubject(msg)
	if !claudeCoAuthorRe.MatchString(full) || !genericSubjectRe.MatchString(subj) {
		return nil
	}
	for _, f := range files {
		for _, g := range defaultProductCodeGlobs {
			if globMatches(g, f) {
				return fmt.Errorf("refused: the generic message %q on product code (%s); write what changed and why, with the owner/repo#N it belongs to (e.g. \"Add retry to export job (owner/repo#12)\")", subj, f)
			}
		}
	}
	return nil
}

// statusFiles extracts the file names from `git status --short` output
// (renames yield the new name).
func statusFiles(status string) []string {
	var files []string
	for line := range strings.SplitSeq(status, "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) < 4 {
			continue
		}
		f := line[3:]
		if _, after, ok := strings.Cut(f, " -> "); ok {
			f = after
		}
		files = append(files, strings.Trim(f, `"`))
	}
	return files
}
