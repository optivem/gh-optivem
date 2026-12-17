package actions

import (
	"errors"
	"testing"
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
