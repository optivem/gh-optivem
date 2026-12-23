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
	board *boardStub
	// before is the trunk commit before the draft.
	before, draft, later string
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
	d.before = pushCommit(t, d.Real, "system-test/Base.java", "class Base {}", "Before")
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
	junitRed   = `<testsuite><testcase name="viewOrder" classname="OrderTest"><failure message="Timeout 30000ms exceeded"/></testcase><testcase name="ok"/></testsuite>`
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
		"one required variant has not run": {wantErr: "multitier-java-acceptance-stage", set: func(d *draftRig) {
			d.workflows = strings.Replace(d.workflows, "[", `[{"name":"multitier-java-acceptance-stage","state":"active"},`, 1)
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "success") + "]"
			d.junit["1"] = junitGreen
		}},
		"a disabled variant": {wantErr: "not active", set: func(d *draftRig) {
			d.workflows = strings.Replace(d.workflows, "active", "disabled_manually", 1)
		}},
		"only skipped tests": {wantErr: "hold no test that ran", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "success") + "]"
			d.junit["1"] = `<testsuite><testcase name="viewOrder"><skipped/></testcase></testsuite>`
		}},
		"only tests that failed before the draft": {wantErr: "already failed before the draft", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(5, d.draft, "failure") + "," + ghRunJSON(4, d.before, "success") + "," + ghRunJSON(3, d.before, "failure") + "]"
			d.junit["5"], d.junit["3"] = junitRed, junitRed
		}},
		"failed before the draft, but green on a later commit": {set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(6, d.later, "success") + "," + ghRunJSON(5, d.draft, "failure") + "," + ghRunJSON(3, d.before, "failure") + "]"
			d.junit["6"], d.junit["5"], d.junit["3"] = junitGreen, junitRed, junitRed
		}},
		"infrastructure is not blamed on the draft": {wantErr: "connection refused", set: func(d *draftRig) {
			d.runs[composeWF] = "[" + ghRunJSON(1, d.draft, "failure") + "]"
			d.junit["1"] = `<testsuite><testcase name="viewOrder"><error message="java.net.ConnectException: no"/></testcase></testsuite>`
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

func workflowsJSON(names ...string) string {
	var out []string
	for _, n := range names {
		out = append(out, fmt.Sprintf(`{"name":%q,"state":"active"}`, n))
	}
	return "[" + strings.Join(out, ",") + "]"
}

// The pipeline skips a variant whose tests and images did not change, so a
// draft that changed only this project's tests needs only the variants its
// tests run on; the others would never have a result.
func TestSwitchedOnTests_OnlyTheVariantsTheDraftCanChange(t *testing.T) {
	const mono, multi, other = "monolith-java-acceptance-stage-docker-compose", "multitier-java-acceptance-stage-docker-compose", "monolith-dotnet-acceptance-stage-docker-compose"
	green := func(d *draftRig, wfs ...string) {
		for i, wf := range wfs {
			d.runs[wf] = "[" + ghRunJSON(i+1, d.draft, "success") + "]"
			d.junit[fmt.Sprint(i+1)] = junitGreen
		}
	}
	t.Run("only its own tests changed", func(t *testing.T) {
		d := newDraftRig(t, "")
		var out strings.Builder
		d.Out = &out
		d.workflows = strings.Replace(workflowsJSON(mono, multi, other), `"monolith-dotnet-acceptance-stage-docker-compose","state":"active"`, `"monolith-dotnet-acceptance-stage-docker-compose","state":"disabled_manually"`, 1)
		green(d, mono)
		if err := d.check(); err == nil || !strings.Contains(err.Error(), multi) || strings.Contains(err.Error(), other) {
			t.Fatalf("both java variants are required: %v", err)
		}
		green(d, mono, multi)
		if err := d.check(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), other) || !strings.Contains(out.String(), "java") {
			t.Errorf("the variants left out are named: %s", out.String())
		}
	})
	t.Run("a file elsewhere changed", func(t *testing.T) {
		d := newDraftRig(t, "")
		d.workflows = workflowsJSON(mono, other)
		// Two commits of one push: only the first changed a file elsewhere.
		pushCommit(t, d.Real, "docker/stub.json", "{}", "Stub for #4")
		d.draft = pushCommit(t, d.Real, "system-test/B.java", "class B {}", "Acceptance tests for #4 Pay")
		green(d, mono)
		if err := d.check(); err == nil || !strings.Contains(err.Error(), other) {
			t.Fatalf("every variant is required: %v", err)
		}
	})
	t.Run("no variant names the language", func(t *testing.T) {
		d := newDraftRig(t, "")
		d.workflows = workflowsJSON("a-acceptance-stage", "b-acceptance-stage")
		green(d, "a-acceptance-stage")
		if err := d.check(); err == nil || !strings.Contains(err.Error(), "b-acceptance-stage") {
			t.Fatalf("every variant is required: %v", err)
		}
	})
}

func TestSwitchedOnTests_OnlyTheTestsTheDraftBrokeAreSentBack(t *testing.T) {
	d := newDraftRig(t, "")
	d.runs[composeWF] = "[" + ghRunJSON(5, d.draft, "failure") + "," + ghRunJSON(3, d.before, "failure") + "]"
	d.junit["3"] = junitRed
	d.junit["5"] = `<testsuite><testcase name="viewOrder" classname="OrderTest"><failure message="x"/></testcase><testcase name="pay"><failure message="x"/></testcase></testsuite>`
	f, red := IsRed(d.check())
	if !red || !strings.Contains(f.Reason, "- pay in") || strings.Contains(f.Reason, "viewOrder") {
		t.Errorf("failure = %v", f)
	}
}

// A second draft that leaves the first one's tests broken goes back again: they
// did fail before it, but by the ticket's own doing.
func TestSwitchedOnTests_ASecondDraftStillRedIsSentBackAgain(t *testing.T) {
	d := newDraftRig(t, "")
	first := d.draft
	sentBackJob(d)
	d.draft = pushCommit(t, d.Real, "system-test/Driver.java", "class Driver {}", "Acceptance tests for #4 Pay")
	d.runs[composeWF] = "[" + ghRunJSON(7, d.draft, "failure") + "," + ghRunJSON(6, d.later, "failure") + "," + ghRunJSON(5, first, "failure") + "," + ghRunJSON(3, d.before, "success") + "]"
	d.junit["7"], d.junit["6"], d.junit["5"], d.junit["3"] = junitRed, junitRed, junitRed, junitGreen
	if f, red := IsRed(d.check()); !red || !strings.Contains(f.Reason, "viewOrder") || !strings.Contains(f.Reason, d.draft) {
		t.Errorf("failure = %v", f)
	}
}

func sentBackJob(d *draftRig) *Job {
	f, _ := IsRed(brokenByDraft(d.draft, []string{"viewOrder"}))
	d.board.timed = []tracker.Comment{{Body: SentBack(f)}}
	return &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
}

// A Playwright title may hold a comma: it is one name on the whole way back,
// so its test never reaches trunk enabled.
func TestReopenDraft_ATitleWithACommaIsOneName(t *testing.T) {
	d := newDraftRig(t, "")
	var out strings.Builder
	d.Out = &out
	spec := "test('pays, then ships', async () => {\n    test.skip(true, '#4');\n    go();\n});\n"
	d.draft = pushCommit(t, d.Real, "system-test/pay.spec.ts", spec, "Acceptance tests for #4 Pay")
	j := sentBackJob(d)
	if err := d.reopenDraft(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	// As the writer's output command splits it.
	names, err := d.withReopened(*j, []string{"pays", "then ships"})
	if err != nil || strings.Join(names, "|") != "shouldPay|pays, then ships" {
		t.Fatalf("names = %q, %v", names, err)
	}
	j.Outputs = map[string][]string{OutputTestNames: names}
	if err := d.disableTests(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if src, _ := os.ReadFile(filepath.Join(d.Dir, "system-test", "pay.spec.ts")); string(src) != spec {
		t.Errorf("not disabled again:\n%s", src)
	}
	d.board.timed = nil
	if err := d.recordTests(context.Background(), j); err != nil || !strings.Contains(d.board.timed[0].Body, "\npays, then ships\n") {
		t.Errorf("recorded %v, %v", d.board.timed, err)
	}
	if err := os.Remove(filepath.Join(d.Dir, "system-test", "pay.spec.ts")); err != nil {
		t.Fatal(err)
	}
	if names, err := d.withReopened(*j, nil); err != nil || strings.Join(names, "|") != "shouldPay" || !strings.Contains(out.String(), "pays, then ships") {
		t.Errorf("a removed test is stated: %q, %v\n%s", names, err, out.String())
	}
}

func TestReopenDraft_ContinuesFromTestsAlreadyEnabled(t *testing.T) {
	d := newDraftRig(t, "")
	enabled := strings.Replace(draftTest, "    @Disabled(\"#4\")\n", "", 1)
	write(t, d.Dir, "system-test/PayTest.java", enabled)
	j := sentBackJob(d)
	if err := d.reopenDraft(context.Background(), j); err != nil || j.Failure == "" || j.Values[OutputTestNames] != "shouldPay" {
		t.Errorf("enabled and uncommitted: continue: %+v, %v", j, err)
	}
	if _, err := d.git(context.Background(), "commit", "-q", "-am", "local"); err != nil {
		t.Fatal(err)
	}
	if err := d.reopenDraft(context.Background(), sentBackJob(d)); err == nil || !strings.Contains(err.Error(), "enabled in a commit") {
		t.Errorf("err = %v", err)
	}
	if _, err := d.git(context.Background(), "reset", "-q", "--hard", d.before); err != nil {
		t.Fatal(err)
	}
	if err := d.reopenDraft(context.Background(), sentBackJob(d)); err == nil || !strings.Contains(err.Error(), "pull trunk") {
		t.Errorf("err = %v", err)
	}
}
