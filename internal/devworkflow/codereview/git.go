package codereview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ExecGit is the Git of a local clone, through the `git` CLI. The remote's
// tag is the truth: TagCommit reads it with ls-remote and fetches it, and
// MoveTag pushes the moved tag, so a CI checkout and a developer clone see the
// same tag. The clone needs the history back to the tag (fetch-depth: 0).
type ExecGit struct {
	Dir    string
	Remote string // default "origin"
}

func (g ExecGit) remote() string {
	if g.Remote == "" {
		return "origin"
	}
	return g.Remote
}

func (g ExecGit) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// TagCommit reads the tag on the remote; an empty answer is "no tag". When
// the tag exists it is fetched, and the commit it points at is returned.
func (g ExecGit) TagCommit(ctx context.Context, tag string) (string, bool, error) {
	ref := "refs/tags/" + tag
	out, err := g.run(ctx, "ls-remote", "--tags", g.remote(), ref)
	if err != nil {
		return "", false, err
	}
	if out == "" {
		return "", false, nil
	}
	if _, err := g.run(ctx, "fetch", "--no-tags", "--force", g.remote(), "+"+ref+":"+ref); err != nil {
		return "", false, err
	}
	sha, err := g.run(ctx, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", false, err
	}
	return sha, true, nil
}

// Head returns the commit HEAD points at.
func (g ExecGit) Head(ctx context.Context) (string, error) {
	return g.run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
}

// CommitTime returns the commit's committer date.
func (g ExecGit) CommitTime(ctx context.Context, sha string) (time.Time, error) {
	out, err := g.run(ctx, "show", "-s", "--format=%cI", sha)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339, out)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse the date of %s (%q): %w", sha, out, err)
	}
	return t, nil
}

// ChangedLines sums the added and deleted lines of `git diff --numstat
// base head`; a binary file counts 0.
func (g ExecGit) ChangedLines(ctx context.Context, base, head string) (int, error) {
	out, err := g.run(ctx, "diff", "--numstat", base, head)
	if err != nil {
		return 0, err
	}
	return sumNumstat(out)
}

func sumNumstat(out string) (int, error) {
	total := 0
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 3 {
			return 0, fmt.Errorf("unexpected numstat line %q", line)
		}
		for _, v := range f[:2] {
			if v == "-" {
				continue
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				return 0, fmt.Errorf("unexpected numstat line %q", line)
			}
			total += n
		}
	}
	return total, nil
}

// MoveTag points the tag at sha and pushes it to the remote.
func (g ExecGit) MoveTag(ctx context.Context, tag, sha string) error {
	if sha == "" {
		return errors.New("no commit to move the tag to")
	}
	if _, err := g.run(ctx, "tag", "--force", tag, sha+"^{commit}"); err != nil {
		return err
	}
	_, err := g.run(ctx, "push", "--force", g.remote(), "refs/tags/"+tag+":refs/tags/"+tag)
	return err
}
