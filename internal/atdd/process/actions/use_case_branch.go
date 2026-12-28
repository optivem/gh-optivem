package actions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// A review branch never gets tests from another narrative than the approved one
// (optivem/gh-optivem#690). The layers committed on it come from the narrative at
// the commit it started from, so that one and today's approved one have to be the
// same text. Only characterize's own deletion of the criteria is no difference.
// Otherwise the use case is refused, and the user decides about the branch: no
// branch, commit or file is removed here.

// outdatedBranch refuses a use case, seen from the base branch, whose review
// branch does not have the approved narrative text; "" when it has, or when there
// is no such branch. With the pull request open no test is written any more, so
// an edit made on the branch for that review is left alone.
func (a actions) outdatedBranch(id, branch string, prOpen bool) (string, error) {
	ref, err := a.reviewBranchRef(branch)
	if err != nil || ref == "" {
		return "", err
	}
	final, text, err := a.finalNarrative(id)
	if err != nil {
		return "", err
	}
	old, _, err := a.startedWith(ref, final.File)
	if err != nil {
		return "", err
	}
	same := old == text
	if same && !prOpen {
		tip, _, err := a.textAt(ref, final.File)
		if err != nil {
			return "", err
		}
		if same, err = keepsNarrative(final.File, old, tip); err != nil {
			return "", err
		}
	}
	if same {
		return "", nil
	}
	return outdated(id, branch, ""), nil
}

// outdatedBranchHere names the use case's review branch when it is known in this
// clone and started from another text; it asks no remote.
func (a actions) outdatedBranchHere(id, file, text string) (string, error) {
	branch := prstep.BranchName("characterize", UseCaseUnit(id, ""))
	for _, ref := range []string{"refs/heads/" + branch, "refs/remotes/origin/" + branch} {
		if there, err := a.refExists(ref); err != nil {
			return "", err
		} else if !there {
			continue
		}
		old, _, err := a.startedWith(ref, file)
		if err != nil || old == text {
			return "", err
		}
		return branch, nil
	}
	return "", nil
}

// checkedOutBranchOutdated refuses to go on with a use case on its checked out
// review branch, "" when its narrative is still the approved one.
func (a actions) checkedOutBranchOutdated(id string) (string, error) {
	repo := a.reviewStep().Repo
	branch, err := repo.CurrentBranch()
	if err != nil {
		return "", err
	}
	base, err := repo.DefaultBranch()
	if err != nil {
		return "", fmt.Errorf("the review branch %s is checked out and its base branch is unknown (switch back to the base branch and run again): %w", branch, err)
	}
	final, now, err := a.finalNarrative(id)
	if err != nil {
		return "", err
	}
	old, commits, err := a.startedWith("HEAD", final.File)
	if err != nil {
		return "", err
	}
	if !commits && old == now && old != "" && len(spec.Parse(final.File, old).Criteria) == 0 {
		return "", nil // its pull request is merged, so nothing is written here any more
	}
	same, err := keepsNarrative(final.File, old, now)
	if err != nil {
		return "", err
	}
	approved := final.Done
	if !approved && same && now != old {
		if approved, err = a.approvedAs(id, final.File, old); err != nil {
			return "", err
		}
	}
	if !approved {
		why := unapproved(id, final)
		if !same {
			why += " Its review branch " + branch + ", which is checked out, has tests from an earlier version of the narrative."
		}
		return why, nil
	}
	if same {
		if same, err = a.baseKeepsNarrative(base, final.File, old); err != nil {
			return "", err
		}
	}
	if !same {
		return outdated(id, branch, fmt.Sprintf("make sure that %s has the approved narrative and %s, switch to %s, ", base, kickoff.ProgressFile, base)), nil
	}
	return unusable(id, final.File, old)
}

func outdated(id, branch, before string) string {
	return fmt.Sprintf("%s is refused: its review branch %s has tests from an earlier version of the narrative than the approved one; %sclose the branch's pull request if it has one, and delete the branch, here and on origin. Then run `gh optivem characterize` again: it starts this use case afresh.", id, branch, before)
}

// baseKeepsNarrative reports whether the narrative is on the base branch, here
// and as last fetched, as it was when the review branch started. Only a change
// since then counts: the branch can come from another one than base.
func (a actions) baseKeepsNarrative(base, file, old string) (bool, error) {
	for _, ref := range []string{"refs/heads/" + base, "refs/remotes/origin/" + base} {
		if there, err := a.refExists(ref); err != nil {
			return false, err
		} else if !there {
			continue
		}
		fork, err := a.gitLine("merge-base", ref, "HEAD")
		if err != nil {
			return false, err
		}
		then, _, err := a.textAt(fork, file)
		if err != nil {
			return false, err
		}
		now, _, err := a.textAt(ref, file)
		if err != nil {
			return false, err
		}
		if now == then {
			continue
		}
		if same, err := keepsNarrative(file, old, now); err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// keepsNarrative reports whether now is the narrative old, also with its criteria
// deleted as characterize does that.
func keepsNarrative(file, old, now string) (bool, error) {
	if old == "" || now == "" {
		return false, nil
	}
	if now == old {
		return true, nil
	}
	return isCriteriaDeletion(file, old, now)
}

// isCriteriaDeletion reports whether now is old without its criteria, and nothing
// else.
func isCriteriaDeletion(file, old, now string) (bool, error) {
	var ids []string
	for _, c := range spec.Parse(file, old).Criteria {
		ids = append(ids, c.ID)
	}
	if len(ids) == 0 || len(spec.Parse(file, now).Criteria) > 0 {
		return false, nil
	}
	deleted, err := spec.DeleteCriteria(file, old, ids)
	return err == nil && lf(deleted) == now, err
}

// approvedAs reports whether kickoff takes text as the approved narrative of the
// use case. It asks kickoff itself, about a copy of its files.
func (a actions) approvedAs(id, file, text string) (_ bool, err error) {
	l, err := a.kickoffLayout()
	if err != nil {
		return false, err
	}
	dir, err := os.MkdirTemp("", "characterize-approval-")
	if err != nil {
		return false, err
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); err == nil {
			err = rmErr
		}
	}()
	was := kickoff.Layout{Root: dir, UseCases: l.UseCases}
	if err := os.CopyFS(was.Abs(was.UseCasesRel()), os.DirFS(l.Abs(l.UseCasesRel()))); err != nil {
		return false, err
	}
	progress, err := os.ReadFile(l.Abs(kickoff.ProgressFile))
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(was.Abs(kickoff.ProgressFile), progress, 0o644); err != nil {
		return false, err
	}
	if err := os.WriteFile(was.Abs(file), []byte(text), 0o644); err != nil {
		return false, err
	}
	final, err := finalStep(was, id)
	return final.Done, err
}

// reviewBranchRef is the ref a call would continue the branch from: the local
// one, else origin's, fetched; "" when there is none.
func (a actions) reviewBranchRef(branch string) (string, error) {
	if there, err := a.refExists("refs/heads/" + branch); err != nil {
		return "", err
	} else if there {
		return "refs/heads/" + branch, nil
	}
	onOrigin, err := a.reviewStep().Repo.RemoteBranchExists(branch)
	if err != nil || !onOrigin {
		return "", err
	}
	ref := "refs/remotes/origin/" + branch
	if _, err := a.gitLine("fetch", "-q", "origin", "+refs/heads/"+branch+":"+ref); err != nil {
		return "", err
	}
	return ref, nil
}

// startedWith is the text of file at the commit where the review branch started:
// before its first commit that no other branch has. commits is false when it has
// none.
func (a actions) startedWith(ref, file string) (text string, commits bool, err error) {
	own, err := a.gitLine("rev-list", "--reverse", "--topo-order", ref, "--not",
		"--exclude="+prstep.BranchPrefix+"*", "--branches", "--exclude=*/"+prstep.BranchPrefix+"*", "--remotes")
	if err != nil {
		return "", false, err
	}
	start := ref
	if first, _, _ := strings.Cut(own, "\n"); first != "" {
		start, commits = strings.TrimSpace(first)+"^", true
	}
	text, _, err = a.textAt(start, file)
	return text, commits, err
}

// textAt is the text of file (slash form, from the root) at the commit, with LF
// line endings; there is false when it has no such file.
func (a actions) textAt(rev, file string) (text string, there bool, err error) {
	if file == "" {
		return "", false, nil
	}
	file = "./" + filepath.ToSlash(file)
	listed, err := a.gitLine("ls-tree", "--name-only", rev, "--", file)
	if err != nil || listed == "" {
		return "", false, err
	}
	out, err := a.gitIn(a.deps.RepoPath, "show", rev+":"+file)
	if err != nil {
		return "", false, fmt.Errorf("read %s at %s: %w", file, rev, err)
	}
	return lf(string(out)), true, nil
}

func (a actions) refExists(ref string) (bool, error) {
	out, err := a.gitLine("for-each-ref", "--format=%(refname)", ref)
	return out == ref, err
}

func (a actions) gitLine(args ...string) (string, error) {
	out, err := a.gitIn(a.deps.RepoPath, args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}
