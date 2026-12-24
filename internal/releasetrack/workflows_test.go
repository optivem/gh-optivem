package releasetrack

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	repoRoot = "../.."
	testSHA  = "0123456789abcdef0123456789abcdef01234567"
)

// runBash runs a bash script from the repo root and returns its output.
func runBash(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	cmd := exec.Command("bash", args...)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// pushRun is one gh-commit-stage run as the GitHub API lists it.
func pushRun(number int, status, conclusion string) string {
	c := "null"
	if conclusion != "" {
		c = `"` + conclusion + `"`
	}
	return fmt.Sprintf(`{"head_sha":%q,"event":"push","run_number":%d,"status":%q,"conclusion":%s,"html_url":"https://run/%d"}`,
		testSHA, number, status, c, number)
}

func runList(runs ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ","))
}

func TestRequireCommitStage(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not on PATH")
	}
	running := runList(pushRun(7, "in_progress", ""))
	passed := runList(pushRun(7, "completed", "success"))
	cases := []struct {
		name    string
		answers []string // one per lookup, the last one repeats; "fail:<message>" makes gh fail with it
		pass    bool
		want    string
	}{
		{"passed", []string{passed}, true, "passed on"},
		{"queued, running, passed", []string{runList(pushRun(7, "queued", "")), running, passed}, true, "passed on"},
		{"shows up late", []string{runList(), passed}, true, "passed on"},
		{"running, then failed", []string{running, runList(pushRun(7, "completed", "failure"))}, false, "result: failure"},
		{"cancelled", []string{runList(pushRun(7, "completed", "cancelled"))}, false, "result: cancelled"},
		{"no conclusion", []string{runList(pushRun(7, "completed", ""))}, false, "result: none given"},
		{"newest run decides", []string{runList(pushRun(7, "completed", "success"), pushRun(8, "completed", "failure"))}, false, "result: failure"},
		{"never finishes", []string{running}, false, "still 'in_progress'"},
		{"never ran", []string{runList()}, false, "never ran"},
		{"pull request run only", []string{strings.ReplaceAll(passed, `"push"`, `"pull_request"`)}, false, "never ran"},
		{"other commit only", []string{strings.ReplaceAll(passed, testSHA, strings.Repeat("f", 40))}, false, "never ran"},
		{"unknown status", []string{runList(pushRun(7, "paused", ""))}, false, "unknown status"},
		{"gh fails", []string{"fail:gh: Resource not accessible by integration (HTTP 403)"}, false, "Could not read"},
		{"not JSON", []string{"<html>"}, false, "Could not read"},
		{"no run list", []string{`{"message":"hello"}`}, false, "Could not read"},
		{"empty answer", []string{""}, false, "Could not read"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for i, a := range tc.answers {
				writeFile(t, filepath.Join(dir, fmt.Sprintf("answer%d", i+1)), a)
			}
			writeFile(t, filepath.Join(dir, "gh"), `#!/usr/bin/env bash
dir="$(dirname "${BASH_SOURCE[0]}")"
echo "$*" >> "$dir/calls"
n=$(wc -l < "$dir/calls")
while [ ! -f "$dir/answer$((n))" ]; do n=$((n - 1)); done
answer=$(cat "$dir/answer$((n))")
if [[ "$answer" == fail:* ]]; then echo "${answer#fail:}" >&2; exit 1; fi
printf '%s\n' "$answer"
`)
			limit := "60"
			if tc.want == "never ran" || tc.want == "still 'in_progress'" {
				limit = "1" // these cases run into the limit
			}
			out, err := runBash(t, []string{
				"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"GITHUB_REPOSITORY=acme/tool", "GITHUB_STEP_SUMMARY=",
				"COMMIT_STAGE_WAIT_SECONDS=" + limit, "COMMIT_STAGE_APPEAR_SECONDS=" + limit, "COMMIT_STAGE_POLL_SECONDS=1",
			}, ".github/scripts/require-commit-stage.sh", testSHA)
			if (err == nil) != tc.pass || !strings.Contains(out, tc.want) {
				t.Fatalf("err = %v, want pass=%v and %q in:\n%s", err, tc.pass, tc.want, out)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			want := "api repos/acme/tool/actions/workflows/gh-commit-stage.yml/runs?event=push&head_sha=" + testSHA
			if first, _, _ := strings.Cut(string(calls), "\n"); first != want {
				t.Errorf("gh called with %q, want %q", first, want)
			}
		})
	}
}

func TestRequireCommitStage_NeedsFullSHA(t *testing.T) {
	out, err := runBash(t, []string{"GITHUB_REPOSITORY=acme/tool"}, ".github/scripts/require-commit-stage.sh", "main")
	if err == nil || !strings.Contains(out, "full commit SHA") {
		t.Fatalf("err = %v, output:\n%s", err, out)
	}
}

type workflowStep struct {
	ID, Name, If, Run string
}

type workflowJob struct {
	If          string
	Needs       any
	Permissions map[string]string
	Steps       []workflowStep
}

func readJobs(t *testing.T, name string) map[string]workflowJob {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct{ Jobs map[string]workflowJob }
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	return wf.Jobs
}

// The fast track runs fast-release only; every job that runs or needs the
// commit stage, or cuts an RC, belongs to the full track.
func TestPipeline_FastTrackRunsOnlyFastRelease(t *testing.T) {
	jobs := readJobs(t, "_gh-acceptance-pipeline.yml")
	for _, name := range []string{"preflight", "commit-stage", "check"} {
		if !strings.Contains(jobs[name].If, "needs.pick-gate.outputs.track == 'full'") {
			t.Errorf("%s must run on the full track only, if: %s", name, jobs[name].If)
		}
	}
	if !strings.Contains(jobs["create-prerelease"].If, "needs.commit-stage.result == 'success'") {
		t.Errorf("create-prerelease must need a passed commit-stage, if: %s", jobs["create-prerelease"].If)
	}

	fast := jobs["fast-release"]
	if fast.If != "needs.pick-gate.outputs.track == 'fast'" || fast.Needs != "pick-gate" {
		t.Errorf("fast-release: if %q, needs %v", fast.If, fast.Needs)
	}
	if fast.Permissions["actions"] != "read" || fast.Permissions["statuses"] != "write" {
		t.Errorf("fast-release permissions: %v", fast.Permissions)
	}
	gate := slices.IndexFunc(fast.Steps, func(s workflowStep) bool { return strings.Contains(s.Run, "require-commit-stage.sh") })
	if gate < 0 || fast.Steps[gate].If != "" {
		t.Fatal("fast-release must always require the commit stage")
	}
	// A step without a condition, or with one that has no status function, is
	// skipped once an earlier step failed.
	for i, s := range fast.Steps {
		if strings.Contains(s.If, "always()") || strings.Contains(s.If, "failure()") || strings.Contains(s.If, "cancelled()") {
			t.Errorf("step %q could run after a failed gate, if: %s", s.Name, s.If)
		}
		if strings.HasPrefix(s.Name, "Record") || strings.HasPrefix(s.Name, "Dispatch") {
			if i < gate || s.If != "steps.version.outputs.release == 'true'" {
				t.Errorf("step %q must follow the gate and the version check, if: %s", s.Name, s.If)
			}
		}
	}
}

func TestReleaseStage_ReleasesACommitWithoutRC(t *testing.T) {
	var script string
	for _, s := range readJobs(t, "gh-release-stage.yml")["check"].Steps {
		if s.ID == "rc" {
			script = s.Run
		}
		if s.Name == "Check RC Exists" && s.If != "inputs.commit == ''" {
			t.Errorf("the RC tag check must be skipped for a commit, if: %q", s.If)
		}
	}
	version, err := os.ReadFile(filepath.Join(repoRoot, "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(commit, rc string) (string, string, error) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "rc.sh"), script)
		output := filepath.Join(dir, "output")
		writeFile(t, output, "")
		out, err := runBash(t, []string{
			"INPUT_COMMIT=" + commit, "INPUT_VERSION=" + rc,
			"GITHUB_OUTPUT=" + output, "GITHUB_STEP_SUMMARY=" + filepath.Join(dir, "summary"),
		}, "-e", filepath.Join(dir, "rc.sh"))
		data, readErr := os.ReadFile(output)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(data), out, err
	}

	got, out, err := run(testSHA, "")
	if want := "version=v" + strings.TrimSpace(string(version)) + "\nsha=" + testSHA + "\n"; err != nil || got != want {
		t.Errorf("commit: err %v, outputs %q, want %q\n%s", err, got, want, out)
	}
	if got, out, err := run(testSHA, "v1.2.3-rc.4"); err == nil || got != "" || !strings.Contains(out, "not both") {
		t.Errorf("commit and version: err %v, outputs %q\n%s", err, got, out)
	}
	if got, out, err := run("main", ""); err == nil || got != "" || !strings.Contains(out, "full commit SHA") {
		t.Errorf("branch as commit: err %v, outputs %q\n%s", err, got, out)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}
