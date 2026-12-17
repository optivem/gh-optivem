package orchestrate

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// selfRecorder answers git with dirty, records each gh-optivem call and
// fails the ones whose args contain a key of fail.
type selfRecorder struct {
	dirty string
	calls []string
	fail  map[string]string
}

func (s *selfRecorder) exec(_ context.Context, _, name string, args ...string) ([]byte, error) {
	if name == "git" {
		return []byte(s.dirty), nil
	}
	call := strings.Join(args, " ")
	s.calls = append(s.calls, call)
	for k, out := range s.fail {
		if strings.Contains(call, k) {
			return []byte(out), errors.New("exit status 1")
		}
	}
	return []byte("ok"), nil
}

func TestChannelOrder_APIBeforeUI(t *testing.T) {
	if got := channelOrder([]string{"ui", "cli", "api"}); !reflect.DeepEqual(got, []string{"api", "cli", "ui"}) {
		t.Errorf("order = %v", got)
	}
}

func TestStoryTestsPass_ChannelByChannelAPIFirst(t *testing.T) {
	s := &selfRecorder{fail: map[string]string{"acceptance-ui": "Tests run: 1, Failures: 1\nshouldPay FAILED"}}
	r := &Real{Cfg: &projectconfig.Config{Channels: []string{"ui", "api"}}, Exec: s.exec, Self: "self"}
	job := &Job{Values: map[string]string{OutputTestNames: "shouldPay"}}
	err := r.storyTestsPass(context.Background(), job)
	var f *Failure
	if !errors.As(err, &f) || !strings.Contains(f.Reason, "acceptance-ui") {
		t.Fatalf("err = %v", err)
	}
	want := []string{"system start", "system-test run --suite acceptance-api --test shouldPay --membership-probe", "system-test run --suite acceptance-ui --test shouldPay --membership-probe"}
	if !reflect.DeepEqual(s.calls, want) {
		t.Errorf("calls = %v", s.calls)
	}
}

func TestStartSystem_RestartsOnlyWhenAMigrationOrStubChanged(t *testing.T) {
	cfg := &projectconfig.Config{}
	cfg.System.DbMigrationPath = "db/migration"
	for dirty, want := range map[string]string{
		" M system/App.java\x00":     "system start",
		"?? db/migration/V2.sql\x00": "system start --restart",
	} {
		s := &selfRecorder{dirty: dirty}
		r := &Real{Cfg: cfg, Exec: s.exec, Self: "self"}
		if err := r.startSystem(context.Background()); err != nil {
			t.Fatal(err)
		}
		if s.calls[0] != want {
			t.Errorf("%q: %v, want %s", dirty, s.calls, want)
		}
	}
}

func TestInnerLoop_ComponentTestsAndMutationWhereTheRepoTurnsThemOn(t *testing.T) {
	cfg := &projectconfig.Config{}
	cfg.System.Architecture = projectconfig.ArchMonolith
	s := &selfRecorder{}
	r := &Real{Cfg: cfg, Exec: s.exec, Self: "self"}
	if err := r.innerLoop(context.Background(), &Job{}); err != nil || len(s.calls) != 0 {
		t.Errorf("no inner loop: nothing runs: %v %v", s.calls, err)
	}
	cfg.System.InnerLoop.Mode = projectconfig.InnerLoopTestAfter
	s.fail = map[string]string{"mutation": "2 mutants survived"}
	err := r.innerLoop(context.Background(), &Job{})
	var f *Failure
	if !errors.As(err, &f) || !strings.Contains(f.Reason, "mutants survived") {
		t.Errorf("err = %v", err)
	}
	if !reflect.DeepEqual(s.calls, []string{"component-test run --component monolith --suite component", "component-test mutation --component monolith"}) {
		t.Errorf("calls = %v", s.calls)
	}
}

func TestTidyUp_NothingWithoutTheReposSignal(t *testing.T) {
	r := gitRepo(t)
	r.Cfg = &projectconfig.Config{}
	if err := r.tidyUp(context.Background(), &Job{Values: map[string]string{}}); err != nil {
		t.Errorf("no refactor-signal.command: no tidy-up: %v", err)
	}
}

func TestAgentOptions_TheTidyUpPromptRenders(t *testing.T) {
	r := &Real{Cfg: shopConfig(t), Dir: t.TempDir(), LogDir: t.TempDir(), Tracker: &boardStub{}}
	s := Settings()[0]
	s.Agent, s.Instructions = ActionTidyUp, "system-refactorer"
	opts, err := r.agentOptions(context.Background(), Job{Setting: s, Ticket: Ticket{ID: "7"}, Attempt: 1, Attempts: 1, Failure: "Refactor these files", Values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clauderun.RenderPrompt(opts); err != nil {
		t.Errorf("render: %v", err)
	}
	if !reflect.DeepEqual(opts.ScopeWrite, codeWriterWrite) {
		t.Errorf("the tidy-up has the code writer's scope: %v", opts.ScopeWrite)
	}
}

func TestExternalSystemsConfigured_TheTicketsExternalSystemsAreRegistered(t *testing.T) {
	body := "## Acceptance Criteria\n- x\n\n## External System Contract Criteria\n\nExternal System: Payments\n\n- returns a receipt\n"
	cfg := &projectconfig.Config{ExternalSystems: projectconfig.ExternalSystems{"erp": {}}}
	r := &Real{Cfg: cfg, Tracker: &boardStub{body: body}}
	err := r.externalSystemsConfigured(context.Background(), &Job{Ticket: Ticket{ID: "3"}})
	var f *Failure
	if !errors.As(err, &f) || !strings.Contains(f.Reason, "Payments") {
		t.Fatalf("err = %v", err)
	}
	cfg.ExternalSystems["payments"] = projectconfig.ExternalSystem{}
	if err := r.externalSystemsConfigured(context.Background(), &Job{Ticket: Ticket{ID: "3"}}); err != nil {
		t.Errorf("registered: %v", err)
	}
	r.Tracker = &boardStub{body: "## Acceptance Criteria\n- x\n"}
	if err := r.externalSystemsConfigured(context.Background(), &Job{Ticket: Ticket{ID: "3"}}); err != nil {
		t.Errorf("no external system declared: %v", err)
	}
}

func TestChannelsConfigured_EachTestRanInAConfiguredChannel(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "acceptance-parallel-api.xml", `<testsuite tests="1"><testcase name="shouldCancel"/></testsuite>`)
	write(t, dir, "tests.yaml", "suites:\n  - {id: acceptance-parallel-api, name: acceptance-parallel-api, command: run, path: ., testCountPath: acceptance-parallel-api.xml}\n")
	cfg := &projectconfig.Config{Channels: []string{"api"}}
	cfg.SystemTest.Config = "tests.yaml"
	r := &Real{Cfg: cfg, Dir: dir, Out: io.Discard}
	job := &Job{Ticket: Ticket{ID: "3"}, Outputs: map[string][]string{OutputTestNames: {"shouldCancel"}}}
	if err := r.channelsConfigured(context.Background(), job); err != nil {
		t.Fatalf("a test in the api channel: %v", err)
	}
	job.Outputs[OutputTestNames] = []string{"shouldCancel", "shouldSwipe"}
	err := r.channelsConfigured(context.Background(), job)
	var f *Failure
	if !errors.As(err, &f) || f.Check != CheckChannelsConfigured || !strings.Contains(f.Reason, "shouldSwipe") {
		t.Fatalf("a test in no configured channel: %v", err)
	}
	cfg.SystemTest.Config = ""
	if err := r.channelsConfigured(context.Background(), job); err != nil {
		t.Errorf("no tests.yaml: skipped, got %v", err)
	}
}
