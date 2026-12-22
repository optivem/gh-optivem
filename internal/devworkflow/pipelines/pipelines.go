// Package pipelines reads the last run of every pipeline of a GitHub repo. It
// is the one place that decides which pipelines are red, shared by
// `gh optivem actions status` and `gh optivem dashboard`.
package pipelines

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Roles of a workflow.
const (
	RolePipeline = "pipeline"
	RoleWatcher  = "watcher" // files the issues for red pipelines and findings
)

// States of a workflow's last completed run.
const (
	StatePass = "pass"
	StateFail = "fail"
	StateNone = "none" // no completed run
)

// Run is one workflow with its last completed run.
type Run struct {
	Role       string  `json:"role"`
	File       string  `json:"file"`
	Name       string  `json:"name"`
	Enabled    bool    `json:"enabled"`
	State      string  `json:"state"`
	Conclusion *string `json:"conclusion"`
	URL        *string `json:"url"`
	At         *string `json:"at"`
	ID         int64   `json:"-"` // the run's id, 0 without a run
	WorkflowID int64   `json:"-"`
}

// Report is what could be read of one repo.
type Report struct {
	Runs   []Run    `json:"runs"`
	Errors []string `json:"errors"`
	// Unreadable is set when the workflows could not even be listed.
	Unreadable bool `json:"-"`
}

type workflow struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	Path  string `json:"path"`
}

type workflowRun struct {
	ID         int64  `json:"id"`
	WorkflowID int64  `json:"workflow_id"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"html_url"`
	Updated    string `json:"updated_at"`
	Created    string `json:"created_at"`
	Event      string `json:"event"`
	HeadBranch string `json:"head_branch"`
}

const perPage = 100

// Get reads path and decodes the JSON answer into v.
func Get(api API, path string, v any) error {
	body, err := api(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("parse the answer of %s: %w", path, err)
	}
	return nil
}

// planned is one workflow whose last run is to be read.
type planned struct {
	wf     workflow
	role   string
	file   string
	anyRef bool
	// tagFallback: no clone tells the triggers, so without a run on the
	// default branch a run on a version tag is taken.
	tagFallback bool
}

// Read reads the last completed run of each active workflow of repo
// (owner/name), pull requests left out: on the default branch, or on any ref
// for a workflow that runs on tag pushes. Reusable workflows (a file name
// starting with "_", or only called by others) are left out. dir is the repo's
// clone, whose workflow files tell the triggers, or "".
func Read(api API, repo, dir string) Report {
	rep := Report{Runs: []Run{}, Errors: []string{}}
	workflows, err := listWorkflows(api, repo)
	if err != nil {
		rep.Unreadable = true
		rep.Errors = append(rep.Errors, fmt.Sprintf("could not list the workflows: %v", err))
		return rep
	}
	plan, errs := planReads(workflows, dir)
	rep.Errors = append(rep.Errors, errs...)
	if len(plan) == 0 {
		return rep
	}
	branch, err := defaultBranch(api, repo, dir)
	if err != nil {
		rep.Unreadable = true
		rep.Errors = append(rep.Errors, fmt.Sprintf("could not read the default branch: %v", err))
		return rep
	}
	runs, readErrs := make([]Run, len(plan)), make([]error, len(plan))
	var wg sync.WaitGroup
	for i, p := range plan {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runs[i], readErrs[i] = lastRun(api, repo, branch, p)
		}()
	}
	wg.Wait()
	for i, err := range readErrs {
		if err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("could not read the last run of %s: %v", plan[i].file, err))
			continue
		}
		rep.Runs = append(rep.Runs, runs[i])
	}
	return rep
}

func listWorkflows(api API, repo string) ([]workflow, error) {
	var all []workflow
	for page := 1; ; page++ {
		path := fmt.Sprintf("repos/%s/actions/workflows?per_page=%d", repo, perPage)
		if page > 1 {
			path += fmt.Sprintf("&page=%d", page)
		}
		var body struct {
			Workflows []workflow `json:"workflows"`
		}
		if err := Get(api, path, &body); err != nil {
			return nil, err
		}
		all = append(all, body.Workflows...)
		if len(body.Workflows) < perPage {
			return all, nil
		}
	}
}

var ymlSuffixRe = regexp.MustCompile(`\.ya?ml$`)

func fileOf(path string) string {
	return ymlSuffixRe.ReplaceAllString(strings.TrimPrefix(path, ".github/workflows/"), "")
}

func planReads(workflows []workflow, dir string) (plan []planned, errs []string) {
	for _, wf := range workflows {
		p := planned{wf: wf, role: RolePipeline, file: fileOf(wf.Path)}
		if p.file == "pipeline-bug" || p.file == "sonar-findings" {
			p.role, p.anyRef = RoleWatcher, true
			plan = append(plan, p)
			continue
		}
		if strings.HasPrefix(p.file, "_") || wf.State != "active" {
			continue
		}
		data, ok, err := workflowFile(dir, p.file)
		switch {
		case err != nil:
			errs = append(errs, fmt.Sprintf("could not read the triggers of %s: %v", p.file, err))
			continue
		case !ok:
			p.tagFallback = dir == ""
		default:
			called, tags, err := triggers(data)
			if err != nil {
				errs = append(errs, fmt.Sprintf("could not read the triggers of %s: %v", p.file, err))
				continue
			}
			if called {
				continue
			}
			p.anyRef = tags
		}
		plan = append(plan, p)
	}
	return plan, errs
}

func workflowFile(dir, file string) (data []byte, ok bool, err error) {
	if dir == "" {
		return nil, false, nil
	}
	for _, ext := range []string{".yml", ".yaml"} {
		data, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", file+ext))
		if err == nil {
			return data, true, nil
		}
		if !os.IsNotExist(err) {
			return nil, false, err
		}
	}
	return nil, false, nil
}

// triggers reads a workflow file's `on:`. called: other workflows call it and
// nothing else starts it but a manual run, so its result is part of its
// caller's run. tags: it runs on tag pushes.
func triggers(data []byte) (called, tags bool, err error) {
	names, tags, err := triggerNames(data)
	if err != nil {
		return false, false, err
	}
	called = slices.Contains(names, "workflow_call") && !slices.ContainsFunc(names, func(n string) bool {
		return n != "workflow_call" && n != "workflow_dispatch"
	})
	return called, tags, nil
}

// triggerNames lists the events of a workflow file's `on:`; tags is set when
// it has a push trigger with tags.
func triggerNames(data []byte) (names []string, tags bool, err error) {
	var doc struct {
		On yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, false, err
	}
	switch doc.On.Kind {
	case yaml.ScalarNode:
		names = []string{doc.On.Value}
	case yaml.SequenceNode:
		if err := doc.On.Decode(&names); err != nil {
			return nil, false, err
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(doc.On.Content); i += 2 {
			name, value := doc.On.Content[i].Value, doc.On.Content[i+1]
			names = append(names, name)
			if name == "push" && value.Kind == yaml.MappingNode {
				for j := 0; j < len(value.Content); j += 2 {
					tags = tags || value.Content[j].Value == "tags"
				}
			}
		}
	default:
		return nil, false, fmt.Errorf("no `on:`")
	}
	return names, tags, nil
}

// defaultBranch is what the clone's origin/HEAD names, else what GitHub says.
func defaultBranch(api API, repo, dir string) (string, error) {
	if dir != "" {
		out, err := exec.Command("git", "-C", dir, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD").Output()
		if b := strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/"); err == nil && b != "" {
			return b, nil
		}
	}
	var body struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := Get(api, "repos/"+repo, &body); err != nil {
		return "", err
	}
	if body.DefaultBranch == "" {
		return "", fmt.Errorf("GitHub names none")
	}
	return body.DefaultBranch, nil
}

var versionTagRe = regexp.MustCompile(`\d+\.\d+`)

func lastRun(api API, repo, branch string, p planned) (Run, error) {
	base := fmt.Sprintf("repos/%s/actions/workflows/%d/runs?status=completed&exclude_pull_requests=true", repo, p.wf.ID)
	query := base
	if !p.anyRef {
		query += "&branch=" + strings.ReplaceAll(branch, "#", "%23")
	}
	r, err := lastOwnRun(api, query)
	if err != nil {
		return Run{}, err
	}
	if r == nil && p.tagFallback {
		r, err = newestRun(api, base+"&per_page=20&event=push", func(r workflowRun) bool { return versionTagRe.MatchString(r.HeadBranch) })
		if err != nil {
			return Run{}, err
		}
	}
	run := Run{Role: p.role, File: p.file, Name: p.wf.Name, Enabled: p.wf.State == "active", State: StateNone, WorkflowID: p.wf.ID}
	if r == nil {
		return run, nil
	}
	run.ID, run.State = r.ID, StatePass
	if Red(r.Conclusion) {
		run.State = StateFail
	}
	run.Conclusion, run.URL, run.At = optional(r.Conclusion), optional(r.URL), optional(r.Updated)
	return run, nil
}

// runsPerPage and maxRunPages limit how far back lastOwnRun looks.
const (
	runsPerPage = 30
	maxRunPages = 5
)

// lastOwnRun is the newest run that is not of a pull request, nil when there is
// none. GitHub has no filter for that (exclude_pull_requests only empties the
// runs' pull_requests lists). Only pull request runs within the limit is an
// error: the state of the pipeline is then unknown.
func lastOwnRun(api API, query string) (*workflowRun, error) {
	for page := 1; page <= maxRunPages; page++ {
		path := fmt.Sprintf("%s&per_page=%d", query, runsPerPage)
		if page > 1 {
			path += fmt.Sprintf("&page=%d", page)
		}
		var body struct {
			Runs []workflowRun `json:"workflow_runs"`
		}
		if err := Get(api, path, &body); err != nil {
			return nil, err
		}
		for _, r := range body.Runs {
			if !r.ofPullRequest() {
				return &r, nil
			}
		}
		if len(body.Runs) < runsPerPage {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("its last %d runs are all pull request runs, so its state is unknown", runsPerPage*maxRunPages)
}

// ofPullRequest covers pull_request, pull_request_target and the review events.
func (r workflowRun) ofPullRequest() bool { return strings.HasPrefix(r.Event, "pull_request") }

func newestRun(api API, path string, keep func(workflowRun) bool) (*workflowRun, error) {
	var body struct {
		Runs []workflowRun `json:"workflow_runs"`
	}
	if err := Get(api, path, &body); err != nil {
		return nil, err
	}
	for _, r := range body.Runs {
		if keep(r) {
			return &r, nil
		}
	}
	return nil, nil
}

// Red reports whether a run's conclusion makes its pipeline red.
func Red(conclusion string) bool {
	switch conclusion {
	case "failure", "timed_out", "startup_failure", "action_required":
		return true
	}
	return false
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
