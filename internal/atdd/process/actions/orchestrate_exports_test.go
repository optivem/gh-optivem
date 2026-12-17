package actions

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestClassifyTestRun(t *testing.T) {
	exit1 := errors.New("exit status 1")
	cases := []struct {
		name, output       string
		err                error
		passed, red, broke bool
	}{
		{"passed", "BUILD SUCCESSFUL", nil, true, false, false},
		{"red", "shouldCancelOrder FAILED\n    org.opentest4j.AssertionFailedError: expected: <CANCELLED> but was: <PLACED>", exit1, false, true, false},
		{"system unreachable", "java.net.ConnectException: Connection refused", exit1, false, false, true},
	}
	for _, c := range cases {
		passed, red, broken := ClassifyTestRun(c.output, c.err)
		if passed != c.passed || red != c.red || (broken != "") != c.broke {
			t.Errorf("%s: passed=%v red=%v broken=%q", c.name, passed, red, broken)
		}
	}
}

func TestStoryCriteriaFailing_SkippedWithoutTheSpecGate(t *testing.T) {
	skip, problems, err := StoryCriteriaFailing(t.TempDir(), []string{"UC-001.1"})
	if err != nil || skip == "" || len(problems) != 0 {
		t.Errorf("skip=%q problems=%v err=%v", skip, problems, err)
	}
}

func TestChannelsRegistered_ATestInNoConfiguredChannelIsAProblem(t *testing.T) {
	dir := t.TempDir()
	stageChannelReport(t, dir, "acceptance-parallel-api", "shouldCancel")
	stageChannelReport(t, dir, "acceptance-isolated-api")
	yaml := "suites:\n"
	for _, id := range []string{"acceptance-parallel-api", "acceptance-isolated-api"} {
		yaml += "  - {id: " + id + ", name: " + id + ", command: run, path: ., testCountPath: " + id + ".xml}\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "tests.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &projectconfig.Config{Channels: []string{"api"}}
	cfg.SystemTest.Config = "tests.yaml"
	if skip, problem, err := ChannelsRegistered(cfg, dir, []string{"shouldCancel"}); skip != "" || problem != "" || err != nil {
		t.Fatalf("a test in the api channel: skip %q, problem %q, err %v", skip, problem, err)
	}
	_, problem, err := ChannelsRegistered(cfg, dir, []string{"shouldCancel", "shouldSwipe"})
	if err != nil || !strings.Contains(problem, "shouldSwipe") || strings.Contains(problem, "shouldCancel,") {
		t.Fatalf("a test in no channel: problem %q, err %v", problem, err)
	}
	cfg.SystemTest.Config = ""
	if skip, _, _ := ChannelsRegistered(cfg, dir, []string{"x"}); skip == "" {
		t.Error("no tests.yaml configured is skipped")
	}
}
