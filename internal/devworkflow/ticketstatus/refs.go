// Package ticketstatus moves the tickets referenced by a pipeline's commits
// through the acceptance statuses (In Acceptance, In QA, Done), writing the
// status where the repo keeps it: the repo board's Status column, otherwise
// `status: <role>` labels. Status names come from the repo's
// `.claude/optivem.json` `statuses`, the same settings the optivem plugin
// reads, so board and pipeline cannot disagree.
package ticketstatus

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Ref is a reference to one issue: owner/repo#Number.
type Ref struct {
	Owner  string
	Repo   string
	Number int
}

// String renders the ref as owner/repo#N.
func (r Ref) String() string {
	return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number)
}

// refPattern matches `owner/repo#N` and bare `#N`. The leading group keeps a
// bare `#N` from matching inside a word or path (`abc#1`, `a/b/c#1`).
var refPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9_/.-])(?:([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+))?#(\d+)\b`)

// mergePRPattern matches the "Merge pull request #N" subject git and GitHub
// write for merged PRs; N there is a PR number, never a ticket.
var mergePRPattern = regexp.MustCompile(`Merge pull request #\d+`)

// ParseRefs collects the issue refs in the commit messages, deduplicated, in
// order of first appearance. A bare `#N` means defaultRepo ("owner/repo");
// when a bare ref is present and defaultRepo is empty or malformed, ParseRefs
// returns an error rather than dropping the ref. Repo names "." and ".." are
// not repos and never match. Closing keywords (Fixes, Closes, ...) carry no
// meaning here: only the refs themselves are collected.
func ParseRefs(messages []string, defaultRepo string) ([]Ref, error) {
	defOwner, defRepo, defOK := splitRepo(defaultRepo)
	var refs []Ref
	seen := map[Ref]bool{}
	for _, msg := range messages {
		msg = mergePRPattern.ReplaceAllString(msg, "")
		for _, m := range refPattern.FindAllStringSubmatch(msg, -1) {
			ref, ok, err := refFromMatch(m, defaultRepo, defOwner, defRepo, defOK)
			if err != nil {
				return nil, err
			}
			if !ok || seen[ref] {
				continue
			}
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

// refFromMatch builds the Ref of one refPattern match. ok is false for a match
// that is not a ticket (a zero number, or "." / ".." as the repo). A bare ref
// takes the default repo, and is an error when there is none.
func refFromMatch(m []string, defaultRepo, defOwner, defRepo string, defOK bool) (Ref, bool, error) {
	n, err := strconv.Atoi(m[3])
	if err != nil || n <= 0 || m[2] == "." || m[2] == ".." {
		return Ref{}, false, nil
	}
	ref := Ref{Owner: m[1], Repo: m[2], Number: n}
	if ref.Owner == "" {
		if !defOK {
			return Ref{}, false, fmt.Errorf("ticketstatus: bare ref #%d needs a default repo of the form owner/repo, got %q", n, defaultRepo)
		}
		ref.Owner, ref.Repo = defOwner, defRepo
	}
	return ref, true, nil
}

func splitRepo(s string) (owner, repo string, ok bool) {
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || parts[1] == "." || parts[1] == ".." {
		return "", "", false
	}
	return parts[0], parts[1], true
}
