package pipelines

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Issue is an open issue, as far as tracking needs it.
type Issue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	RepoURL     string    `json:"repository_url"`
	Association string    `json:"author_association"`
	PullRequest *struct{} `json:"pull_request"`
}

// RedTitlePrefix starts the title of the issue filed for a red pipeline.
const RedTitlePrefix = "Pipeline red: "

// OpenIssues lists the open issues of repo, pull requests left out.
func OpenIssues(api API, repo string) ([]Issue, error) {
	var all []Issue
	for page := 1; ; page++ {
		var body []Issue
		if err := Get(api, fmt.Sprintf("repos/%s/issues?state=open&per_page=%d&page=%d", repo, perPage, page), &body); err != nil {
			return nil, err
		}
		for _, i := range body {
			if i.PullRequest == nil {
				all = append(all, i)
			}
		}
		if len(body) < perPage {
			return all, nil
		}
	}
}

var spellingRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// spelling folds a workflow name, file name or title to lowercase words, so
// "gh Acceptance Stage" and "gh-acceptance-stage.yml" read the same.
func spelling(s string) string {
	s = regexp.MustCompile(`\.ya?ml\b`).ReplaceAllString(strings.ToLower(s), " ")
	return " " + strings.TrimSpace(spellingRe.ReplaceAllString(s, " ")) + " "
}

// Tracks reports whether an issue title is a red-pipeline issue naming r.
func Tracks(title string, r Run) bool {
	if !strings.HasPrefix(title, RedTitlePrefix) {
		return false
	}
	t := spelling(strings.TrimPrefix(title, RedTitlePrefix))
	for _, name := range []string{r.Name, r.File} {
		if n := spelling(name); strings.TrimSpace(n) != "" && strings.Contains(t, n) {
			return true
		}
	}
	return false
}

// Tracking returns the open issues that track the red run r of repo: those
// that cite its run id (in the title, body or comments, in any repo of the
// owner), else the repo's red-pipeline issues named after it. An error means
// it is unknown whether one does. open is called at most once per use.
func Tracking(api API, repo string, r Run, open func() ([]Issue, error)) ([]string, error) {
	owner, _, _ := strings.Cut(repo, "/")
	q := fmt.Sprintf(`is:issue is:open user:%s "%d"`, owner, r.ID)
	var found struct {
		Incomplete bool    `json:"incomplete_results"`
		Items      []Issue `json:"items"`
	}
	searchErr := Get(api, "search/issues?per_page=30&q="+url.QueryEscape(q), &found)
	if searchErr == nil && found.Incomplete {
		searchErr = errors.New("GitHub returned only part of the results")
	}
	var refs []string
	for _, i := range found.Items {
		if !slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, i.Association) {
			continue
		}
		_, in, _ := strings.Cut(i.RepoURL, "/repos/")
		refs = append(refs, ref(in, i.Number))
	}
	if len(refs) > 0 {
		return refs, nil
	}
	issues, err := open()
	if err != nil {
		return nil, fmt.Errorf("could not list the open issues: %w", err)
	}
	for _, i := range issues {
		if Tracks(i.Title, r) {
			refs = append(refs, ref(repo, i.Number))
		}
	}
	if len(refs) == 0 && searchErr != nil {
		return nil, fmt.Errorf("could not search the open issues: %w", searchErr)
	}
	return refs, nil
}

func ref(repo string, n int) string { return fmt.Sprintf("%s#%d", repo, n) }

// Wait is a run waiting for an environment approval.
type Wait struct {
	WorkflowID  int64  `json:"-"`
	Environment string `json:"environment"`
	Hours       int    `json:"hours"`
	URL         string `json:"url"`
}

// Waiting returns the newest run per workflow of repo that waits for an
// environment approval, pull requests left out.
func Waiting(api API, repo string, now time.Time) ([]Wait, error) {
	var runs []workflowRun
	for page := 1; ; page++ {
		path := fmt.Sprintf("repos/%s/actions/runs?status=waiting&per_page=%d", repo, perPage)
		if page > 1 {
			path += fmt.Sprintf("&page=%d", page)
		}
		var body struct {
			Runs []workflowRun `json:"workflow_runs"`
		}
		if err := Get(api, path, &body); err != nil {
			return nil, fmt.Errorf("could not list the runs waiting for approval: %w", err)
		}
		runs = append(runs, body.Runs...)
		if len(body.Runs) < perPage {
			break
		}
	}
	var waits []Wait
	for _, r := range runs {
		if r.ofPullRequest() ||
			slices.ContainsFunc(waits, func(w Wait) bool { return w.WorkflowID == r.WorkflowID }) {
			continue
		}
		var pending []struct {
			Environment struct {
				Name string `json:"name"`
			} `json:"environment"`
		}
		if err := Get(api, fmt.Sprintf("repos/%s/actions/runs/%d/pending_deployments", repo, r.ID), &pending); err != nil {
			return waits, fmt.Errorf("could not read the environment run %d waits for: %w", r.ID, err)
		}
		var envs []string
		for _, p := range pending {
			envs = append(envs, p.Environment.Name)
		}
		w := Wait{WorkflowID: r.WorkflowID, Environment: strings.Join(envs, ", "), URL: r.URL}
		if created, err := time.Parse(time.RFC3339, r.Created); err == nil {
			w.Hours = int(now.Sub(created).Hours())
		}
		waits = append(waits, w)
	}
	return waits, nil
}
