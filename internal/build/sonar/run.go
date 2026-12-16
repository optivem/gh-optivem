package sonar

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// Attempts is how many times a SonarCloud step runs before giving up.
const Attempts = 4

// Delays are the waits between attempts.
var Delays = []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}

// Failure classes of one attempt's output. Hard-fail is checked before
// transient, but the force-retry phrasings (transient infra that reads like
// an auth error) win over both.
var (
	transientRe = regexp.MustCompile(`(?i)HTTP 5[0-9][0-9]|Error 5[0-9][0-9] on https://|received unexpected HTTP status:? 5[0-9][0-9]|Request failed with status code 5[0-9][0-9]|Bootstrapper: An error occurred|Internal Server Error|Bad Gateway|Service Unavailable|Gateway Time-?out|status code does not indicate success: 5[0-9][0-9]|server error|context deadline exceeded|Client\.Timeout|timed out|timeout|connection reset|connection refused|\bEOF\b|TLS handshake|temporary failure in name resolution|no such host|Could not resolve host`)
	hardFailRe  = regexp.MustCompile(`(?i)HTTP 4[0-9][0-9]|Error 4[0-9][0-9] on https://|unauthorized|forbidden|not authorized|permission denied|Project key .* does not exist|Project .* not found`)
	forceRetry  = regexp.MustCompile(`(?i)Failed to query JRE metadata|/analysis/jres|scanner\.sonarcloud\.io/jres|binaries\.sonarsource\.com`)
	// serverErrorRe is an HTTP 5xx from the server, in the phrasings the
	// scanners use: only this, after every attempt, counts as an outage.
	serverErrorRe = regexp.MustCompile(`Error 5[0-9][0-9] on https://|HTTP 5[0-9][0-9]|status code 5[0-9][0-9]|received unexpected HTTP status:? 5[0-9][0-9]|Internal Server Error|Bad Gateway|Service Unavailable|Gateway Time-?out|status code does not indicate success: 5[0-9][0-9]`)
	// stackFrameRe drops Java stack frames before matching: a frame's class
	// name (e.g. ...UnauthorizedException) must not decide the verdict.
	stackFrameRe = regexp.MustCompile(`(?m)^[ \t]*(at [A-Za-z_$][A-Za-z0-9_.$/]*\(.*|\.\.\.[ \t]+[0-9]+[ \t]+(common frames omitted|more)[ \t]*)$`)
)

// Verdict of an attempt that failed.
type Verdict int

const (
	// Hard is a failure no retry fixes: auth, config, a build error.
	Hard Verdict = iota
	// Transient is worth another attempt.
	Transient
)

// Classify decides whether a failed attempt's output is worth retrying.
func Classify(output string) Verdict {
	s := stackFrameRe.ReplaceAllString(output, "")
	switch {
	case forceRetry.MatchString(s):
		return Transient
	case hardFailRe.MatchString(s):
		return Hard
	case transientRe.MatchString(s):
		return Transient
	}
	return Hard
}

// Exec runs argv in dir, writing its combined output to out.
type Exec func(dir string, argv []string, out io.Writer) error

// Runner runs a scan's steps.
type Runner struct {
	Exec  Exec
	Sleep func(time.Duration)
	// Out receives the steps' output and the messages.
	Out io.Writer
}

// Result of a scan.
type Result struct {
	// Skipped is true when SonarCloud returned a server error on every
	// attempt of a step: an outage. The scan then passes with a warning.
	Skipped bool
	// Warning is the outage message (empty unless Skipped).
	Warning string
}

// Run runs steps in dir. A Sonar step is retried on a transient failure up
// to Attempts times; when every attempt failed and the last one on an HTTP
// 5xx, the scan stops and passes as Skipped (a SonarCloud outage). Any other
// failure (auth, a missing project, a build or scanner error, a failed
// quality gate) fails the scan: never a silent skip.
func (r Runner) Run(dir string, steps []Step) (Result, error) {
	for _, st := range steps {
		if !st.Sonar {
			var buf bytes.Buffer
			err := r.Exec(dir, st.Argv, io.MultiWriter(r.Out, &buf))
			if err != nil && st.Tolerant {
				fmt.Fprintf(r.Out, "%s failed (continuing): %v\n", st.Label, err)
				continue
			}
			if err != nil {
				return Result{}, fmt.Errorf("%s failed: %w", st.Label, err)
			}
			continue
		}
		res, err := r.runSonarStep(dir, st)
		if err != nil || res.Skipped {
			return res, err
		}
	}
	return Result{}, nil
}

func (r Runner) runSonarStep(dir string, st Step) (Result, error) {
	var last string
	attempts := 0
	for attempts < Attempts {
		attempts++
		var buf bytes.Buffer
		err := r.Exec(dir, st.Argv, io.MultiWriter(r.Out, &buf))
		if err == nil {
			return Result{}, nil
		}
		last = buf.String()
		if Classify(last) == Hard {
			break
		}
		if attempts < Attempts {
			d := Delays[min(attempts-1, len(Delays)-1)]
			fmt.Fprintf(r.Out, "%s: transient SonarCloud failure (attempt %d/%d), retrying in %s\n", st.Label, attempts, Attempts, d)
			r.Sleep(d)
		}
	}
	if attempts >= Attempts {
		if m := serverErrorRe.FindString(last); m != "" {
			snippet := firstLineWith(last, m)
			w := fmt.Sprintf("%s: SonarCloud returned a server error after %d attempts (%s). Treating it as an outage: the stage continues without analysis for this commit.", st.Label, attempts, snippet)
			return Result{Skipped: true, Warning: w}, nil
		}
	}
	return Result{}, fmt.Errorf("%s failed (attempts: %d). This is not a SonarCloud outage (that needs %d attempts all ending on an HTTP 5xx), so the step fails; see the output above", st.Label, attempts, Attempts)
}

// firstLineWith returns the first line of s holding m, without backticks and
// carriage returns, cut to 200 characters.
func firstLineWith(s, m string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, m) {
			line = strings.NewReplacer("`", "", "\r", "").Replace(line)
			if len(line) > 200 {
				line = line[:200]
			}
			return strings.TrimSpace(line)
		}
	}
	return m
}

// WriteOutput records skipped=true|false in $GITHUB_OUTPUT when set, so a
// workflow step can read whether the analysis ran.
func WriteOutput(res Result) error {
	p := os.Getenv("GITHUB_OUTPUT")
	if p == "" {
		return nil
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("sonar: cannot open GITHUB_OUTPUT %s: %w", p, err)
	}
	if _, err := fmt.Fprintf(f, "skipped=%t\n", res.Skipped); err != nil {
		f.Close()
		return fmt.Errorf("sonar: cannot write GITHUB_OUTPUT %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("sonar: cannot write GITHUB_OUTPUT %s: %w", p, err)
	}
	return nil
}

// ReportSkip prints the outage warning as a GitHub Actions annotation (in
// CI) or a plain warning, and adds it to the job summary when there is one.
func ReportSkip(w io.Writer, res Result) {
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		fmt.Fprintf(w, "::warning title=SonarCloud analysis skipped::%s\n", res.Warning)
	} else {
		fmt.Fprintf(w, "WARNING: SonarCloud analysis skipped: %s\n", res.Warning)
	}
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "### Warning: SonarCloud analysis skipped\n\n%s\nThis commit has **no Sonar analysis**. Re-run the job once SonarCloud is back if you need it.\n", res.Warning)
	}
}
