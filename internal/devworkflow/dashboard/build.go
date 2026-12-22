package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const httpTimeout = 20 * time.Second

// ReadErrors lists what a build could not read, one line each.
func ReadErrors(d Saved) []string {
	var lines []string
	repos, _ := d["repos"].([]any)
	for _, r := range repos {
		repo, _ := r.(map[string]any)
		errs, _ := repo["errors"].([]any)
		if len(errs) == 0 {
			continue
		}
		texts := make([]string, 0, len(errs))
		for _, e := range errs {
			texts = append(texts, fmt.Sprint(e))
		}
		lines = append(lines, fmt.Sprintf("%v: %s", repo["repo"], strings.Join(texts, "; ")))
	}
	if e, _ := d["runsError"].(string); e != "" {
		lines = append(lines, "runs: "+e)
	}
	return lines
}

// ToSaved is the data as it reads back from its file.
func ToSaved(d Data) (Saved, []byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return nil, nil, err
	}
	s, err := ParseSaved(b.Bytes())
	return s, b.Bytes(), err
}

// Write writes the page to out, and calls.log and checks.json next to it.
func Write(out string, p Page, calls []Call, rateNote string) error {
	dir := filepath.Dir(out)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(out, []byte(p.HTML), 0o644); err != nil {
		return err
	}
	var log strings.Builder
	for _, c := range calls {
		state := "fail"
		if c.OK {
			state = "ok"
		}
		fmt.Fprintf(&log, "%s\t%s\t%s\n", c.At, state, c.Path)
	}
	if rateNote != "" {
		log.WriteString(rateNote + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "calls.log"), []byte(log.String()), 0o644); err != nil {
		return err
	}
	var checks bytes.Buffer
	enc := json.NewEncoder(&checks)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p.Checks); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "checks.json"), checks.Bytes(), 0o644)
}

// Previous reads the previous build's checks.json from a file or URL. note
// says why there is none to compare with.
func Previous(src string) (checks map[string]Check, note string) {
	if src == "" {
		return nil, "no previous states (set dashboard.siteUrl or --previous)"
	}
	var data []byte
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		resp, err := (&http.Client{Timeout: httpTimeout}).Get(src)
		if err != nil {
			return nil, fmt.Sprintf("could not read the previous states (%s)", src)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Sprintf("no previous build to compare with (%s: 404)", src)
		}
		if data, err = io.ReadAll(resp.Body); err != nil || resp.StatusCode != http.StatusOK {
			return nil, fmt.Sprintf("could not read the previous states (%s: HTTP %d)", src, resp.StatusCode)
		}
	} else {
		var err error
		if data, err = os.ReadFile(src); notFound(err) {
			return nil, "no previous states at " + src
		} else if err != nil {
			return nil, fmt.Sprintf("could not read the previous states: %v", err)
		}
	}
	if err := json.Unmarshal(data, &checks); err != nil || checks == nil {
		return nil, fmt.Sprintf("the previous states are not a checks.json (%s)", src)
	}
	return checks, ""
}

// TurnedRed names the checks red now that were not red before.
func TurnedRed(previous, now map[string]Check) []string {
	var names []string
	for name, c := range now {
		if c.Color == "red" && previous[name].Color != "red" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

var urlRe = regexp.MustCompile(`https?://[^\s"]*`)

// Notify sends one notification to an ntfy topic. The topic URL is a secret:
// no error names it.
func Notify(topic, check, line string) error {
	req, err := http.NewRequest(http.MethodPost, topic, strings.NewReader(line))
	if err != nil {
		return fmt.Errorf("OPTIVEM_NTFY_URL is not a URL")
	}
	req.Header.Set("Title", "Optivem Flow: "+check+" is red")
	req.Header.Set("Priority", "high")
	req.Header.Set("Tags", "rotating_light")
	resp, err := (&http.Client{Timeout: httpTimeout}).Do(req)
	if err != nil {
		if ue, ok := err.(*url.Error); ok {
			err = ue.Err
		}
		return fmt.Errorf("%s", urlRe.ReplaceAllString(err.Error(), "<url>"))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
