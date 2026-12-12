package prstep

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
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

func (g GitRepo) CommitOnBranch(branch, base, message string) error {
	if _, err := g.run("rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, err := g.run("switch", branch); err != nil {
			return err
		}
	} else if _, err := g.run("switch", "-c", branch); err != nil {
		return err
	}
	steps := [][]string{
		{"add", "--all"},
		{"commit", "--message", message},
		{"push", "--set-upstream", "origin", branch},
	}
	for _, args := range steps {
		if _, err := g.run(args...); err != nil {
			// Leave the work where it is (on the review branch) for the
			// operator to inspect; the error names the failing git call.
			return err
		}
	}
	if _, err := g.run("switch", base); err != nil {
		return err
	}
	return nil
}

func (g GitRepo) SyncBase(base string) error {
	if _, err := g.run("fetch", "origin", base); err != nil {
		return err
	}
	_, err := g.run("merge", "--ff-only", "FETCH_HEAD")
	return err
}

// GhHost is the real Host: the gh CLI against the current repository.
type GhHost struct {
	Gh Runner
}

func (h GhHost) run(args ...string) ([]byte, error) {
	return h.Gh.Run(context.Background(), args...)
}

type ghPR struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
}

func (p ghPR) pr() PR {
	return PR{Number: p.Number, URL: p.URL, State: p.State, Head: p.HeadRefName, Base: p.BaseRefName}
}

func (h GhHost) FindPR(branch string) (PR, bool, error) {
	out, err := h.run("pr", "list", "--head", branch, "--state", "all", "--limit", "1",
		"--json", "number,url,state,headRefName,baseRefName")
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
