package steps

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/build/sonar"
)

// stubSonarExec replaces the scanner subprocess seam with a script of outputs
// (the last one repeats) and records the commands run. Attempts before
// failFrom fail; later ones pass. Backoff sleeps are recorded, not slept.
func stubSonarExec(t *testing.T, outs []string, failFrom int) (calls *[][]string, sleeps *[]time.Duration) {
	t.Helper()
	var argvs [][]string
	var slept []time.Duration
	prevExec, prevSleep := sonarExec, sonarSleep
	sonarExec = func(_ string, argv []string, out io.Writer) error {
		i := len(argvs)
		argvs = append(argvs, argv)
		if i >= len(outs) {
			i = len(outs) - 1
		}
		_, _ = io.WriteString(out, outs[i])
		if len(argvs) < failFrom {
			return errors.New("exit status 1")
		}
		return nil
	}
	sonarSleep = func(d time.Duration) { slept = append(slept, d) }
	t.Cleanup(func() { sonarExec, sonarSleep = prevExec, prevSleep })
	return &argvs, &slept
}

func readSonarFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/sonar_scan_504.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(b)
}

func javaSonarProject() sonar.Project {
	return sonar.Project{Path: "system-test", Lang: "java", Key: "o_r-system-test", Organization: "o", Role: sonar.RoleSystemTest}
}

// The scan runs `gh optivem sonar`'s steps, not a run-sonar.sh script.
func TestRunSonarScan_RunsTheSonarCommandSteps(t *testing.T) {
	calls, _ := stubSonarExec(t, []string{"BUILD SUCCESSFUL"}, 1)
	if _, err := runSonarScan(javaSonarProject(), t.TempDir(), "tok", io.Discard); err != nil {
		t.Fatal(err)
	}
	argv := strings.Join((*calls)[0], " ")
	if strings.Contains(argv, "run-sonar.sh") || !strings.Contains(argv, "classes testClasses sonar") || !strings.Contains(argv, "-Dsonar.projectKey=o_r-system-test") {
		t.Errorf("argv = %s", argv)
	}
}

// The fixture contains the literal frame failIfUnauthorized next to a 504;
// classifying the whole log would hard-fail it as an auth error.
func TestRunSonarScan_504RetriesThenSucceeds(t *testing.T) {
	fixture := readSonarFixture(t)
	calls, sleeps := stubSonarExec(t, []string{fixture, fixture, "BUILD SUCCESSFUL"}, 3)

	res, err := runSonarScan(javaSonarProject(), "dir", "tok", io.Discard)
	if err != nil || res.Skipped || len(*calls) != 3 {
		t.Fatalf("calls=%d res=%+v err=%v, want 3 calls, success", len(*calls), res, err)
	}
	if len(*sleeps) != 2 || (*sleeps)[0] != sonar.Delays[0] || (*sleeps)[1] != sonar.Delays[1] {
		t.Fatalf("sleeps = %v, want %v", *sleeps, sonar.Delays[:2])
	}
}

func TestRunSonarScan_AuthFailureFailsFirstAttempt(t *testing.T) {
	out401 := "HttpException: Error 401 on https://sonarcloud.io/batch/project : Not authorized\n" +
		"\tat org.sonar.scanner.http.DefaultScannerWsClient.failIfUnauthorized(DefaultScannerWsClient.java:87)\n"
	calls, sleeps := stubSonarExec(t, []string{out401}, 1<<30)

	var out bytes.Buffer
	_, err := runSonarScan(javaSonarProject(), "dir", "tok", &out)
	if err == nil || len(*calls) != 1 || len(*sleeps) != 0 {
		t.Fatalf("calls=%d sleeps=%v err=%v, want 1 call, no sleep, error", len(*calls), *sleeps, err)
	}
	if out.String() != out401 {
		t.Fatalf("output must be returned unfiltered, got %q", out.String())
	}
}

// A 5xx on every attempt is a SonarCloud outage: the scan is skipped with a
// warning, as `gh optivem sonar` does, and keeps the full scanner output.
func TestRunSonarScan_OutageSkips(t *testing.T) {
	fixture := readSonarFixture(t)
	calls, _ := stubSonarExec(t, []string{fixture}, 1<<30)

	var out bytes.Buffer
	res, err := runSonarScan(javaSonarProject(), "dir", "tok", &out)
	if err != nil || !res.Skipped || len(*calls) != sonar.Attempts {
		t.Fatalf("calls=%d res=%+v err=%v, want %d calls and a skip", len(*calls), res, err, sonar.Attempts)
	}
	if !strings.Contains(out.String(), "failIfUnauthorized") {
		t.Fatalf("the output must keep the full unfiltered scanner log")
	}
}

func TestRunSonarScan_ForceRetryReclaimsJreProvisioning403(t *testing.T) {
	jre403 := "Failed to query JRE metadata: GET https://api.sonarcloud.io/analysis/jres failed with HTTP 403 Forbidden\n"
	calls, _ := stubSonarExec(t, []string{jre403, "BUILD SUCCESSFUL"}, 2)

	if _, err := runSonarScan(javaSonarProject(), "dir", "tok", io.Discard); err != nil || len(*calls) != 2 {
		t.Fatalf("calls=%d err=%v, want retry then success", len(*calls), err)
	}
}

func TestRunSonarScan_NeedsKeyOrganizationAndToken(t *testing.T) {
	calls, _ := stubSonarExec(t, []string{"BUILD SUCCESSFUL"}, 1)
	noKey, noOrg := javaSonarProject(), javaSonarProject()
	noKey.Key, noOrg.Organization = "", ""
	for _, c := range []struct {
		p     sonar.Project
		token string
	}{{noKey, "tok"}, {noOrg, "tok"}, {javaSonarProject(), ""}} {
		if _, err := runSonarScan(c.p, "dir", c.token, io.Discard); err == nil {
			t.Errorf("%+v token=%q: want an error", c.p, c.token)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("a scanner ran %d times without key, organization or token", len(*calls))
	}
}
