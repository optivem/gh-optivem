package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// draftRig is a trunk with a pushed draft and a later commit; gh and the test
// run are stubbed, git is real.
type draftRig struct {
	*Real
	board        *boardStub
	draft, later string
	// runs per workflow (gh run list), junit per run id ("" : no artifact).
	workflows string
	runs      map[string]string
	junit     map[string]string
	ghErr     map[string]error
	// self answers the gh-optivem calls.
	self  func(call string) ([]byte, error)
	calls []string
	waits int
}

func pushCommit(t *testing.T, r *Real, file, body, msg string) string {
	t.Helper()
	write(t, r.Dir, file, body)
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", msg}, {"push", "-q", "origin", "main"}} {
		if _, err := r.git(context.Background(), args...); err != nil {
			t.Fatal(err)
		}
	}
	sha, err := r.git(context.Background(), "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(sha)
}

const draftTest = "class PayTest {\n    @Disabled(\"#4\")\n    @Test\n    void shouldPay() {\n    }\n}\n"

func newDraftRig(t *testing.T, setting string) *draftRig {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	d := &draftRig{Real: trunkRepo(t), board: &boardStub{}, runs: map[string]string{}, junit: map[string]string{}, ghErr: map[string]error{},
		workflows: `[{"name":"java-acceptance-stage-docker-compose","state":"active"},{"name":"java-acceptance-stage","state":"active"},{"name":"_acceptance-stage-docker-compose","state":"active"},{"name":"commit-stage","state":"active"}]`}
	d.Cfg = &projectconfig.Config{SystemTest: projectconfig.TierSpec{Path: "system-test", Lang: "java", Config: "tests.yaml"}}
	d.Tracker, d.Self = d.board, "self"
	if setting != "" {
		write(t, d.Dir, ".claude/optivem.json", setting)
	}
	write(t, d.Dir, "tests.yaml", "suites:\n  - id: acceptance\n    name: acceptance\n    command: x\n    path: .\n    testReportPath: r\n    testCountPath: report.xml\n")
	write(t, d.Dir, ".gitignore", "report.xml\n")
	d.draft = pushCommit(t, d.Real, "system-test/PayTest.java", draftTest, "Acceptance tests for #4 Pay")
	d.later = pushCommit(t, d.Real, "other.txt", "x", "Acceptance tests for #41 Other")
	d.pause = func(context.Context, time.Duration) error { d.waits++; return nil }
	d.AcceptanceWait = 3 * acceptancePoll
	d.Exec = d.exec
	return d
}

func (d *draftRig) exec(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	switch name {
	case "git":
		return RunCommand(ctx, dir, name, args...)
	case "self":
		d.calls = append(d.calls, call)
		if d.self == nil {
			return []byte("ok"), nil
		}
		return d.self(call)
	}
	for k, err := range d.ghErr {
		if strings.HasPrefix(call, k) {
			return []byte("gh failed"), err
		}
	}
	switch {
	case strings.HasPrefix(call, "workflow list"):
		return []byte(d.workflows), nil
	case strings.HasPrefix(call, "run list"):
		if r := d.runs[args[3]]; r != "" {
			return []byte(r), nil
		}
		return []byte("[]"), nil
	case strings.HasPrefix(call, "api "):
		id := strings.Split(args[1], "/")[5]
		if d.junit[id] == "" {
			return []byte(`{"artifacts":[]}`), nil
		}
		return []byte(`{"artifacts":[{"name":"junit-results-java","expired":false}]}`), nil
	case strings.HasPrefix(call, "run download"):
		return nil, os.WriteFile(filepath.Join(args[4], "r.xml"), []byte(d.junit[args[2]]), 0o644)
	}
	return nil, errors.New("unexpected: gh " + call)
}

func (d *draftRig) check() error {
	return d.switchedOnTestsPass(context.Background(), &Job{Ticket: Ticket{ID: "4", Handle: "o/r#4"}, Values: map[string]string{}})
}

func ghRunJSON(id int, sha, conclusion string) string {
	status := "completed"
	if conclusion == "" {
		status = "in_progress"
	}
	return fmt.Sprintf(`{"databaseId":%d,"status":%q,"conclusion":%q,"headSha":%q,"displayTitle":"x [latest-image]","url":"url%d"}`, id, status, conclusion, sha, id)
}

const (
	junitGreen = `<testsuite><testcase name="viewOrder" classname="OrderTest"/></testsuite>`
	junitRed   = `<testsuite><testcase name="viewOrder" classname="OrderTest"><failure/></testcase><testcase name="ok"/></testsuite>`
	composeWF  = "java-acceptance-stage-docker-compose"
)

func TestSwitchedOnTests_InThePipeline(t *testing.T) {
	for name, c := range map[string]struct {
		set func(d *draftRig)
		// red: sent back; wantErr: stops ("" and not red: green).
		red     bool
		wantErr string
	}{
		"green on the draft": {set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "success") + "]"
			d.junit["1"] = junitGreen
		}},
		"red on the draft": {red: true, set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "failure") + "]"
			d.junit["1"] = junitRed
		}},
		"green on a later commit": {set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(2, d.later, "success") + "]"
			d.junit["2"] = junitGreen
		}},
		"red on a later commit is not blamed on the draft": {wantErr: "later commit", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(2, d.later, "failure") + "]"
			d.junit["2"] = junitRed
		}},
		"a later run dispatched on an older commit does not count": {wantErr: "no result", set: func(d *draftRig) {
			d.runs[composeWF] = strings.Replace("["+ghRunJSON(2, d.later, "success")+"]", "[latest-image]", "[sha:aaaaaaaaaa]", 1)
			d.junit["2"] = junitGreen
		}},
		"no run": {wantErr: "no result", set: func(*draftRig) {}},
		"a success that ran no test": {wantErr: "ran no test", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "success") + "]"
		}},
		"still running": {wantErr: "running: url1", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "") + "]"
		}},
		"unreadable results": {wantErr: "cannot be read", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "failure") + "]"
			d.junit["1"] = "<testsuite>"
		}},
		"runs that cannot be listed": {wantErr: "HTTP 502", set: func(d *draftRig) { d.ghErr["run list"] = errors.New("HTTP 502") }},
		"one variant has not run": {wantErr: "dotnet-acceptance-stage", set: func(d *draftRig) {
			d.workflows = strings.Replace(d.workflows, "[", `[{"name":"dotnet-acceptance-stage","state":"active"},`, 1)
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "success") + "]"
			d.junit["1"] = junitGreen
		}},
		"a disabled variant": {wantErr: "not active", set: func(d *draftRig) {
			d.workflows = strings.Replace(d.workflows, "active", "disabled_manually", 1)
		}},
		"no acceptance stage": {wantErr: "no workflow", set: func(d *draftRig) { d.workflows = `[{"name":"commit-stage","state":"active"}]` }},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDraftRig(t, "")
			c.set(d)
			err := d.check()
			f, red := IsRed(err)
			switch {
			case c.red:
				if !red || !strings.Contains(f.Reason, "viewOrder (OrderTest)") || !strings.Contains(f.Reason, d.draft) {
					t.Fatalf("err = %v", err)
				}
			case c.wantErr != "":
				if err == nil || red || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want a stop with %q", err, c.wantErr)
				}
			case err != nil:
				t.Fatal(err)
			}
			if len(d.calls) != 0 {
				t.Errorf("ci never runs the local stack: %v", d.calls)
			}
		})
	}
}

func TestSwitchedOnTests_WaitsForTheRunThenIsGreen(t *testing.T) {
	d := newDraftRig(t, `{"localStackGate":"ci"}`)
	d.pause = func(context.Context, time.Duration) error {
		d.waits++
		d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "success") + "]"
		d.junit["1"] = junitGreen
		return nil
	}
	if err := d.check(); err != nil || d.waits != 1 {
		t.Errorf("err = %v after %d waits", err, d.waits)
	}
}

func TestSwitchedOnTests_Locally(t *testing.T) {
	report := func(d *draftRig, body string) {
		write(t, d.Dir, "report.xml", body)
	}
	for name, c := range map[string]struct {
		run     func(d *draftRig) ([]byte, error)
		red     bool
		wantErr string
	}{
		"green": {run: func(*draftRig) ([]byte, error) { return []byte("ok"), nil }},
		"red": {red: true, run: func(d *draftRig) ([]byte, error) {
			report(d, junitRed)
			return []byte("Timeout 30000ms exceeded"), errors.New("exit status 1")
		}},
		"no failing test named": {wantErr: "name no failing test", run: func(*draftRig) ([]byte, error) { return []byte("odd"), errors.New("exit status 1") }},
		"broken environment":    {wantErr: "could not be judged", run: func(*draftRig) ([]byte, error) { return []byte("connection refused"), errors.New("exit status 1") }},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDraftRig(t, `{"localStackGate":"run"}`)
			at := ""
			d.self = func(call string) ([]byte, error) {
				if call != "system-test run" {
					return []byte("ok"), nil
				}
				at, _ = d.git(context.Background(), "rev-parse", "HEAD")
				return c.run(d)
			}
			err := d.check()
			f, red := IsRed(err)
			if red != c.red || (err == nil) != (!c.red && c.wantErr == "") || (c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr)) || (red && !strings.Contains(f.Reason, "viewOrder")) {
				t.Fatalf("err = %v", err)
			}
			if strings.TrimSpace(at) != d.draft {
				t.Errorf("the tests ran on %s, want the draft %s", at, d.draft)
			}
			if b, _ := d.git(context.Background(), "rev-parse", "--abbrev-ref", "HEAD"); strings.TrimSpace(b) != "main" {
				t.Errorf("the checkout is left on %s", b)
			}
		})
	}
}

func TestSwitchedOnTests_AnUnreadableSettingIsAnError(t *testing.T) {
	for _, s := range []string{`{`, `{"localStackGate":"maybe"}`, `{"localStackGate":true}`} {
		if err := newDraftRig(t, s).check(); err == nil {
			t.Errorf("%s: no error", s)
		}
	}
}

// implement's commits have another subject: its Story tests comment names the
// commit. The newer of the two is the draft.
func TestDraftCommit_TheNewerOfTheCommitAndTheStoryTestsComment(t *testing.T) {
	d := newDraftRig(t, "")
	ctx := context.Background()
	if got, err := d.draftCommit(ctx, Ticket{ID: "4"}); err != nil || got != d.draft {
		t.Fatalf("draft = %s, %v", got, err)
	}
	newer := pushCommit(t, d.Real, "system-test/B.java", "class B {}", "Pay by card #4")
	d.board.timed = []tracker.Comment{{Body: tracker.FormatStoryTests("#4", newer, []string{"shouldPay"})}}
	if got, err := d.draftCommit(ctx, Ticket{ID: "4"}); err != nil || got != newer {
		t.Errorf("draft = %s, %v, want the comment's %s", got, err, newer)
	}
	last := pushCommit(t, d.Real, "system-test/C.java", "class C {}", "Acceptance tests for #4 Pay")
	if got, err := d.draftCommit(ctx, Ticket{ID: "4"}); err != nil || got != last {
		t.Errorf("draft = %s, %v, want the newer commit %s", got, err, last)
	}
	d.board.timed = nil
	if _, err := d.draftCommit(ctx, Ticket{ID: "9"}); err == nil {
		t.Error("a ticket with no draft is an error")
	}
}

func TestReopenDraft_TheWriterGetsTheFailureAndItsTestsEnabled(t *testing.T) {
	d := newDraftRig(t, "")
	ctx := context.Background()
	job := func() *Job {
		return &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
	}
	j := job()
	if err := d.reopenDraft(ctx, j); err != nil || j.Failure != "" || len(j.Values) != 0 {
		t.Fatalf("a ticket never sent back is left as it is: %+v %v", j, err)
	}
	f, _ := IsRed(brokenByDraft(d.draft, []string{"viewOrder"}))
	d.board.timed = []tracker.Comment{{Body: SentBack(f)}}
	if err := d.reopenDraft(ctx, j); err != nil {
		t.Fatal(err)
	}
	src, _ := os.ReadFile(filepath.Join(d.Dir, "system-test", "PayTest.java"))
	if !strings.Contains(j.Failure, "- viewOrder") || j.Values[OutputTestNames] != "shouldPay" || strings.Contains(string(src), "@Disabled") {
		t.Errorf("job %+v, test:\n%s", j, src)
	}
	// The writer changed only a driver and named no test, or another one: the
	// reopened test is still its own, so it is disabled again before the push.
	if names, err := d.withReopened(*j, []string{"other"}); err != nil || strings.Join(names, ",") != "other,shouldPay" {
		t.Errorf("names = %v, %v", names, err)
	}
	if err := d.disableTests(ctx, j); err != nil {
		t.Fatal(err)
	}
	if src, _ = os.ReadFile(filepath.Join(d.Dir, "system-test", "PayTest.java")); !strings.Contains(string(src), `@Disabled("#4")`) {
		t.Errorf("not disabled again:\n%s", src)
	}
	if _, err := d.git(ctx, "checkout", "--", "."); err != nil {
		t.Fatal(err)
	}
	pushCommit(t, d.Real, "system-test/Driver.java", "class Driver {}", "Acceptance tests for #4 Pay")
	if j = job(); d.reopenDraft(ctx, j) != nil || j.Failure != "" {
		t.Errorf("a draft pushed since is not reopened: %+v", j)
	}
}

// A crash after the push of a redraft that changed only a driver: the story's
// tests are read from the whole commit, not from its changed files.
func TestResume_ARedraftThatChangedOnlyADriver(t *testing.T) {
	d := newDraftRig(t, "")
	pushCommit(t, d.Real, "system-test/Driver.java", "class Driver {}", "Acceptance tests for #4 Pay")
	d.Tracker = pickUps(time.Now().Add(-time.Hour), time.Now())
	job := &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
	if err := d.resume(context.Background(), job); err != nil || job.Values[OutputTestNames] != "shouldPay" {
		t.Errorf("names = %q, %v", job.Values[OutputTestNames], err)
	}
}
