package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
)

// defaultProductCodeGlobs are the product-code paths used when the
// productCodePaths setting is not set. "*" and "**" both match across "/".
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

// productCodeGlobs are the productCodePaths setting of the clone at repo, the
// default globs when it is not set. [] means the repo has no product code.
func productCodeGlobs(repo string) ([]string, error) {
	settings, err := pluginsettings.Load(repo)
	if err != nil {
		return nil, err
	}
	v := settings["productCodePaths"]
	if v == nil {
		return defaultProductCodeGlobs, nil
	}
	list, ok := v.([]any)
	globs := settings.Strings("productCodePaths")
	if !ok || len(globs) != len(list) {
		return nil, fmt.Errorf("productCodePaths must be a list of globs, not %v; fix it in .claude/optivem.json", v)
	}
	return globs, nil
}

// refuseGenericMessage refuses a Claude-made commit (a Co-Authored-By: Claude
// line in the message or a --trailer) whose subject is generic ("Sync changes",
// "Update", "WIP") when any of files is product code. It names the first such
// file, as the plugin's commit.sh does.
func refuseGenericMessage(repo, msg string, trailers, files []string) error {
	full := msg + "\n" + strings.Join(trailers, "\n")
	subj := commitSubject(msg)
	if !claudeCoAuthorRe.MatchString(full) || !genericSubjectRe.MatchString(subj) {
		return nil
	}
	globs, err := productCodeGlobs(repo)
	if err != nil {
		return err
	}
	for _, f := range files {
		for _, g := range globs {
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
