package prstep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Runner runs one CLI (git or gh) with args and returns its stdout.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// GitRepo is the real Repo: git in Dir (the current directory when empty).
type GitRepo struct {
	Git Runner
	Dir string
}

func (g GitRepo) run(args ...string) (string, error) {
	if g.Dir != "" {
		args = append([]string{"-C", g.Dir}, args...)
	}
	out, err := g.Git.Run(context.Background(), args...)
	return strings.TrimSpace(string(out)), err
}

func (g GitRepo) CurrentBranch() (string, error) {
	b, err := g.run("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("read current branch: %w", err)
	}
	if b == "HEAD" || b == "" {
		return "", fmt.Errorf("read current branch: HEAD is detached")
	}
	return b, nil
}

func (g GitRepo) HasChanges() (bool, error) {
	out, err := g.run("status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("read working tree status: %w", err)
	}
	return out != "", nil
}

func (g GitRepo) RemoteBranchExists(branch string) (bool, error) {
	out, err := g.run("ls-remote", "--heads", "origin", "refs/heads/"+branch)
	if err != nil {
		return false, fmt.Errorf("look up origin/%s: %w", branch, err)
	}
	return out != "", nil
}

func (g GitRepo) LocalBranchAhead(branch, base string) (bool, error) {
	if _, err := g.run("rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return false, nil
	}
	out, err := g.run("rev-list", "--count", "refs/heads/"+base+"..refs/heads/"+branch)
	if err != nil {
		return false, fmt.Errorf("count commits of %s ahead of %s: %w", branch, base, err)
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return false, fmt.Errorf("count commits of %s ahead of %s: %q is not a number", branch, base, out)
	}
	return n > 0, nil
}

func (g GitRepo) DefaultBranch() (string, error) {
	out, err := g.run("symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", fmt.Errorf("read origin's default branch: %w", err)
	}
	b := strings.TrimPrefix(out, "origin/")
	if b == "" {
		return "", fmt.Errorf("read origin's default branch: empty")
	}
	return b, nil
}

func (g GitRepo) CommitOnBranch(branch, base, message string) error {
	current, err := g.CurrentBranch()
	if err != nil {
		return err
	}
	if current != branch {
		if _, err := g.run("rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			if _, err := g.run("switch", branch); err != nil {
				return err
			}
		} else if _, err := g.run("switch", "-c", branch); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"add", "--all"}, {"commit", "--message", message}} {
		if _, err := g.run(args...); err != nil {
			// Back to base, carrying the uncommitted work along, so the
			// next run commits it again on the review branch.
			return g.backToBase(base, err)
		}
	}
	return g.PushBranch(branch, base)
}

func (g GitRepo) PushBranch(branch, base string) error {
	if _, err := g.run("push", "--set-upstream", "origin", branch); err != nil {
		// The commit stays on the local review branch; the next run finds
		// it ahead of base and pushes it again.
		return g.backToBase(base, err)
	}
	return g.backToBase(base, nil)
}

// backToBase switches to base and returns cause, joined with the switch's own
// error when that fails too.
func (g GitRepo) backToBase(base string, cause error) error {
	if current, err := g.CurrentBranch(); err == nil && current == base {
		return cause
	}
	if _, err := g.run("switch", base); err != nil {
		if cause == nil {
			return err
		}
		return errors.Join(cause, fmt.Errorf("switch back to %s: %w", base, err))
	}
	return cause
}

func (g GitRepo) CheckoutBranch(branch string) error {
	if _, err := g.run("rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		_, err := g.run("switch", branch)
		return err
	}
	// No local branch: a run resumed on another machine (a code PR, or a fix
	// run from review comments) must continue origin's branch, so its push
	// fast-forwards onto the PR branch instead of diverging from it.
	onOrigin, err := g.RemoteBranchExists(branch)
	if err != nil {
		return err
	}
	if onOrigin {
		remote := "refs/remotes/origin/" + branch
		if _, err := g.run("fetch", "origin", "+refs/heads/"+branch+":"+remote); err != nil {
			return fmt.Errorf("fetch origin/%s: %w", branch, err)
		}
		_, err := g.run("switch", "-c", branch, "--track", "origin/"+branch)
		return err
	}
	_, err = g.run("switch", "-c", branch)
	return err
}

func (g GitRepo) SyncBase(base string) error {
	if _, err := g.run("fetch", "origin", base); err != nil {
		return err
	}
	_, err := g.run("merge", "--ff-only", "FETCH_HEAD")
	return err
}

// DirRunner is a Runner that can run its CLI in a given directory.
type DirRunner interface {
	Runner
	RunIn(ctx context.Context, dir string, args ...string) ([]byte, error)
}

// GhHost is the real Host: the gh CLI against the repository in Dir (the
// current directory when empty). gh has no -C flag, so Dir needs a Gh that
// is a DirRunner; gh then runs with the clone as its working directory, as
// git does with -C, wherever the process was started.
type GhHost struct {
	Gh  Runner
	Dir string
	// Wait pauses between polls for CI to start (MergeCommitCI); nil is
	// time.Sleep.
	Wait func(time.Duration)
}

func (h GhHost) run(args ...string) ([]byte, error) {
	if h.Dir == "" {
		return h.Gh.Run(context.Background(), args...)
	}
	dr, ok := h.Gh.(DirRunner)
	if !ok {
		return nil, fmt.Errorf("prstep: gh must run in %s, but its runner (%T) cannot set a working directory", h.Dir, h.Gh)
	}
	return dr.RunIn(context.Background(), h.Dir, args...)
}

type ghPR struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (p ghPR) pr() PR {
	pr := PR{Number: p.Number, URL: p.URL, State: p.State, Head: p.HeadRefName, Base: p.BaseRefName}
	for _, l := range p.Labels {
		pr.Labels = append(pr.Labels, l.Name)
	}
	return pr
}

func (h GhHost) FindPR(branch string) (PR, bool, error) {
	out, err := h.run("pr", "list", "--head", branch, "--state", "all", "--limit", "1",
		"--json", "number,url,state,headRefName,baseRefName,labels")
	if err != nil {
		return PR{}, false, err
	}
	var prs []ghPR
	if err := json.Unmarshal(out, &prs); err != nil {
		return PR{}, false, fmt.Errorf("parse gh pr list: %w", err)
	}
	if len(prs) == 0 {
		return PR{}, false, nil
	}
	return prs[0].pr(), true, nil
}

func (h GhHost) OpenPR(req OpenRequest) (PR, error) {
	args := []string{"pr", "create", "--head", req.Head, "--base", req.Base, "--title", req.Title, "--body", req.Body}
	if req.Label != "" {
		// `gh pr create --label` fails on a label the repo lacks: create it
		// first (an existing label makes this fail, which is fine).
		_, _ = h.run("label", "create", req.Label)
		args = append(args, "--label", req.Label)
	}
	out, err := h.run(args...)
	if err != nil {
		return PR{}, err
	}
	// gh pr create prints the new PR's URL as its last line.
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	url := strings.TrimSpace(lines[len(lines)-1])
	pr := PR{URL: url, State: "OPEN", Head: req.Head, Base: req.Base}
	if i := strings.LastIndex(url, "/"); i >= 0 {
		pr.Number, _ = strconv.Atoi(url[i+1:])
	}
	return pr, nil
}

func (h GhHost) LabelIssue(issue, label string) error {
	_, err := h.run("issue", "edit", issue, "--add-label", label)
	return err
}

func (h GhHost) LabelPR(number int, label string) error {
	_, err := h.run("pr", "edit", strconv.Itoa(number), "--add-label", label)
	return err
}

func (h GhHost) CommentPR(number int, body string) error {
	_, err := h.run("pr", "comment", strconv.Itoa(number), "--body", body)
	return err
}
