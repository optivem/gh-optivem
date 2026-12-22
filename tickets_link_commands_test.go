package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	blockedByPath = "repos/o/r/issues/5/dependencies/blocked_by?per_page=100"
	subIssuesPath = "repos/o/r/issues/5/sub_issues?per_page=100"
)

// linkRoutes: o/r#5 is blocked by x/y#3, has the parent x/y#4 and one closed
// sub-issue; o/r#9 has no link.
func linkRoutes() map[string]string {
	return map[string]string{
		"repos/o/r/issues/5": fakeIssue{n: 5}.json(),
		"repos/o/r/issues/9": fakeIssue{n: 9}.json(),
		"repos/x/y/issues/3": fakeIssue{n: 3, repo: "x/y"}.json(),
		"repos/x/y/issues/4": fakeIssue{n: 4, repo: "x/y"}.json(),
		blockedByPath:        fakeIssue{n: 3, repo: "x/y"}.json(),
		subIssuesPath:        fakeIssue{n: 6, state: "closed"}.json(),
		"repos/o/r/issues/9/dependencies/blocked_by?per_page=100": "",
		"repos/o/r/issues/9/sub_issues?per_page=100":              "",
		"repos/o/r/issues/5/parent":                               fakeIssue{n: 4, repo: "x/y"}.json(),
	}
}

func TestTicketsLinksReadsSeveralIssues(t *testing.T) {
	c, out, _ := ticketsCliFor(&restFakeGh{routes: linkRoutes()})
	if err := c.links(context.Background(), "", []string{"#5", "o/r#9"}, false); err != nil {
		t.Fatal(err)
	}
	want := "o/r#5 blocked-by x/y#3 open\no/r#5 parent x/y#4 open\no/r#5 sub-issue o/r#6 closed\no/r#9 has no links\n"
	if out.String() != want {
		t.Errorf("got:\n%s", out.String())
	}
	out.Reset()
	if err := c.links(context.Background(), "", []string{"9"}, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != `{"ref":"o/r#9","blocked_by":[],"parent":null,"sub_issues":[]}` {
		t.Errorf("json %s", got)
	}
}

func TestTicketsLinkAddAndRemove(t *testing.T) {
	for name, tc := range map[string]struct {
		issue  string
		flags  linkFlags
		remove bool
		write  string // "" = nothing changes
	}{
		"add blocker across repos": {"9", linkFlags{blockedBy: "x/y#3"}, false, "api -X POST repos/o/r/issues/9/dependencies/blocked_by -F issue_id=1003"},
		"blocker exists":           {"5", linkFlags{blockedBy: "x/y#3"}, false, ""},
		"remove blocker":           {"5", linkFlags{blockedBy: "https://github.com/x/y/issues/3"}, true, "api -X DELETE repos/o/r/issues/5/dependencies/blocked_by/1003"},
		"remove missing blocker":   {"9", linkFlags{blockedBy: "x/y#3"}, true, ""},
		"add parent across repos":  {"9", linkFlags{parent: "x/y#4"}, false, "api -X POST repos/x/y/issues/4/sub_issues -F sub_issue_id=1009"},
		"parent exists":            {"5", linkFlags{parent: "x/y#4"}, false, ""},
		"remove parent":            {"5", linkFlags{parent: "x/y#4"}, true, "api -X DELETE repos/x/y/issues/4/sub_issue -F sub_issue_id=1005"},
		"remove missing parent":    {"9", linkFlags{parent: "x/y#4"}, true, ""},
	} {
		gh := &restFakeGh{routes: linkRoutes()}
		c, out, _ := ticketsCliFor(gh)
		if err := c.setLink(context.Background(), tc.flags, tc.issue, tc.remove); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		writes := gh.writes()
		if tc.write == "" {
			if len(writes) != 0 || !strings.Contains(out.String(), "nothing to do") {
				t.Errorf("%s: writes %v out %q", name, writes, out.String())
			}
		} else if len(writes) != 1 || writes[0] != tc.write {
			t.Errorf("%s: writes %v", name, writes)
		}
	}
}

func TestTicketsLinkFailures(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		fail string
		run  func(*ticketsCli) error
		want string
	}{
		"parent read":   {"issues/5/parent", func(c *ticketsCli) error { return c.links(ctx, "", []string{"5"}, false) }, "o/r#5"},
		"blockers read": {"blocked_by?per_page", func(c *ticketsCli) error { return c.links(ctx, "", []string{"5"}, false) }, "o/r#5"},
		"sub read":      {"sub_issues?per_page", func(c *ticketsCli) error { return c.links(ctx, "", []string{"5"}, false) }, "o/r#5"},
		"add":           {"-X POST", func(c *ticketsCli) error { return c.setLink(ctx, linkFlags{blockedBy: "x/y#3"}, "9", false) }, "o/r#9"},
		"remove":        {"-X DELETE", func(c *ticketsCli) error { return c.setLink(ctx, linkFlags{parent: "x/y#4"}, "5", true) }, "o/r#5"},
		"missing issue": {"nothing", func(c *ticketsCli) error { return c.links(ctx, "", []string{"77"}, false) }, "o/r#77"},
		"other parent":  {"nothing", func(c *ticketsCli) error { return c.setLink(ctx, linkFlags{parent: "x/y#3"}, "5", false) }, "already has the parent x/y#4"},
		"no flag":       {"nothing", func(c *ticketsCli) error { return c.setLink(ctx, linkFlags{}, "5", false) }, "exactly one"},
	} {
		c, _, _ := ticketsCliFor(&restFakeGh{routes: linkRoutes(), fail: map[string]error{tc.fail: errors.New("gh api: HTTP 502")}})
		err := tc.run(c)
		if err == nil || !strings.Contains(err.Error(), tc.want) || linkExitCode(err) == notAttachedExitCode {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestTicketsLinkRepoNotAttachedHasItsOwnExitCode(t *testing.T) {
	refused := errors.New("gh api: HTTP 403: access to this repository is not enabled for this session")
	for _, sub := range []string{"repos/x/y/issues/3", "-X POST"} {
		c, _, _ := ticketsCliFor(&restFakeGh{routes: linkRoutes(), fail: map[string]error{sub: refused}})
		err := c.setLink(context.Background(), linkFlags{blockedBy: "x/y#3"}, "9", false)
		if err == nil || linkExitCode(err) != notAttachedExitCode || !strings.Contains(err.Error(), "isn't attached") {
			t.Errorf("%s: got %v", sub, err)
		}
	}
}
