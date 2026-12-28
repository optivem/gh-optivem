// Package runview builds the run view of the local HTML views
// (optivem/home#27): one page per `gh optivem implement` run, with the
// workflow process (process-flow.yaml) drawn as Mermaid diagrams and the
// run's steps marked on it, the run's totals and its step timeline. It reads
// the run's sidecars (steps.jsonl, summary.jsonl, summary.md) and renders
// through the shared HTML shell (package htmlview).
package runview

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/htmlview"
)

// FileName is the page's file name inside the run directory.
const FileName = "run-view.html"

// Status of a run, read from its digest (summary.md, written at run exit).
const (
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusEnded     = "ended" // a digest without a recognised verdict line
)

// RunStatus reads the run's status: running while summary.md is absent,
// then the digest's verdict.
func RunStatus(runDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(runDir, "summary.md"))
	if err != nil {
		if os.IsNotExist(err) {
			return StatusRunning, nil
		}
		return "", fmt.Errorf("read run digest: %w", err)
	}
	s := string(data)
	switch {
	case strings.Contains(s, "**Result:** ❌"):
		return StatusFailed, nil
	case strings.Contains(s, "**Result:** ✅"):
		return StatusSucceeded, nil
	}
	return StatusEnded, nil
}

// Options configures one page build.
type Options struct {
	// RunDir is the run's directory (.gh-optivem/runs/<ts>); required.
	RunDir string
	// Engine holds the process definitions the run walked; required.
	Engine *statemachine.Engine
	// Refresh is how often a running run's page reloads itself; 0 means 5 s.
	Refresh time.Duration
	// Now stamps the page and the live elapsed time; nil means time.Now.
	Now func() time.Time
	// QuietSince, when set on a run that has no digest yet, marks the run
	// as gone quiet: no activity since that instant, so it may have stopped
	// (killed or crashed before writing summary.md). The page then says so
	// and no longer reloads itself.
	QuietSince time.Time
	// UseCaseHref returns the link to a use case's page of the docs site
	// (`gh optivem docs build`); nil lists the use cases the run touched
	// without links.
	UseCaseHref func(id string) string
	// SiteNote, when set, is shown under the use cases (e.g. that the docs
	// site has not been built yet, so the links do not open).
	SiteNote string
}

// useCaseIDPattern matches a use case ID, or the use case part of a
// criterion ID (UC-001 in UC-001.2).
var useCaseIDPattern = regexp.MustCompile(`\bUC-\d+\b`)

// UseCases returns the use cases a run touched, sorted: every use case ID
// (UC-NNN, or the use case of a criterion ID UC-NNN.M) its step records
// (steps.jsonl: the resolved commands and their errors) and its agents'
// declared outputs (*.outputs.jsonl) carry. The prompts are left out: a
// prompt can list the whole use case model. A run with neither file touched
// none.
func UseCases(runDir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(runDir, "*.outputs.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("list the outputs of %s: %w", runDir, err)
	}
	files = append([]string{filepath.Join(runDir, "steps.jsonl")}, files...)
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", f, err)
		}
		for _, id := range useCaseIDPattern.FindAllString(string(data), -1) {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// LastActivity returns the newest modification time of the files in the run
// directory, the page itself left out: the last time the run wrote anything.
// The step-start marker (current.json) counts too, by its updated_at as well
// as its mtime: the driver refreshes it while a node runs, so a long step
// that writes nothing else is still activity. Zero when the directory holds
// no other file.
func LastActivity(runDir string) (time.Time, error) {
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return time.Time{}, fmt.Errorf("read run dir: %w", err)
	}
	last, err := newestFile(entries)
	if err != nil {
		return time.Time{}, err
	}
	cur, err := driver.LoadRunCurrent(runDir)
	if err != nil {
		return time.Time{}, err
	}
	if cur != nil && cur.UpdatedAt.After(last) {
		last = cur.UpdatedAt
	}
	if last.IsZero() {
		// No file written yet: the run dir's own mtime is its last activity,
		// so a run that died before writing anything still goes stale.
		info, err := os.Stat(runDir)
		if err != nil {
			return time.Time{}, fmt.Errorf("stat run dir: %w", err)
		}
		last = info.ModTime()
	}
	return last, nil
}

// newestFile returns the newest modification time of the files in entries, the
// page itself left out; zero when there is none. A file that is gone since the
// directory was read is skipped.
func newestFile(entries []fs.DirEntry) (time.Time, error) {
	var last time.Time
	for _, e := range entries {
		if e.IsDir() || e.Name() == FileName {
			continue
		}
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			// The driver renames and removes current.json while a node runs.
			continue
		}
		if err != nil {
			return time.Time{}, fmt.Errorf("stat %s: %w", e.Name(), err)
		}
		if info.ModTime().After(last) {
			last = info.ModTime()
		}
	}
	return last, nil
}

// node status classes on the diagram.
const (
	nodeDone    = "done"
	nodeFailed  = "failed"
	nodeCurrent = "current"
)

// Build reads the run's sidecars and writes its page into w.
func Build(w io.Writer, o Options) error {
	if o.RunDir == "" {
		return fmt.Errorf("runview: run directory is required")
	}
	if o.Engine == nil {
		return fmt.Errorf("runview: process definitions are required")
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	refresh := o.Refresh
	if refresh <= 0 {
		refresh = 5 * time.Second
	}
	status, err := RunStatus(o.RunDir)
	if err != nil {
		return err
	}
	steps, err := driver.LoadRunSteps(o.RunDir)
	if err != nil {
		return err
	}
	dispatches, err := driver.LoadRunDispatches(o.RunDir)
	if err != nil {
		return err
	}
	current, err := driver.LoadRunCurrent(o.RunDir)
	if err != nil {
		return err
	}
	ucIDs, err := UseCases(o.RunDir)
	if err != nil {
		return err
	}
	var useCases []useCaseLink
	for _, id := range ucIDs {
		l := useCaseLink{ID: id}
		if o.UseCaseHref != nil {
			l.Href = o.UseCaseHref(id)
		}
		useCases = append(useCases, l)
	}
	ts := filepath.Base(o.RunDir)
	running := status == StatusRunning
	quiet := ""
	if running && !o.QuietSince.IsZero() {
		running = false
		quiet = o.QuietSince.Local().Format("2006-01-02 15:04:05")
	}
	// The marker names the node running now only while the run goes on; a
	// run that ended or went quiet keeps a stale one at most.
	if !running || current == nil || len(current.Path) == 0 {
		current = nil
	}

	var body bytes.Buffer
	data := pageData{
		Run:        ts,
		Status:     status,
		Quiet:      quiet,
		Running:    running,
		RefreshMS:  refresh.Milliseconds(),
		RefreshS:   int(refresh.Seconds()),
		Ticket:     ticketOf(dispatches),
		KPIs:       kpis(steps, dispatches, running, now()),
		RunningNow: runningNow(current),
		Processes:  diagrams(o.Engine, steps, current, running, status == StatusFailed),
		Steps:      stepRows(steps),
		Dispatches: dispatchRows(dispatches),
		UseCases:   useCases,
		SiteNote:   o.SiteNote,
	}
	if err := bodyTmpl.Execute(&body, data); err != nil {
		return fmt.Errorf("runview: render body: %w", err)
	}
	page := htmlview.Page{
		Title:   "Run " + ts,
		Heading: "Run " + ts + headingTicket(data.Ticket),
		Label:   "gh optivem · run view",
		Body:    template.HTML(body.String()),
		Mermaid: len(data.Processes) > 0,
		// Self-contained: the diagrams draw with no network access.
		Offline: true,
		Footer:  fmt.Sprintf("Read from %s (steps.jsonl, summary.jsonl, summary.md) at %s.", o.RunDir, now().Format("2006-01-02 15:04:05")),
	}
	if status == StatusFailed {
		page.Stopped = "The run failed" + lastErrorSuffix(steps)
	}
	if quiet != "" {
		page.Stopped = "No activity since " + quiet + ": the run may have stopped (no summary.md was written). This page no longer refreshes."
	}
	return htmlview.Render(w, page)
}

func headingTicket(t string) string {
	if t == "" {
		return ""
	}
	return " · ticket " + t
}

func ticketOf(ds []driver.RunDispatch) string {
	for _, d := range ds {
		if d.Ticket != "" {
			return d.Ticket
		}
	}
	return ""
}

func lastErrorSuffix(steps []driver.RunStep) string {
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Error != "" {
			return ": " + stepLabel(steps[i]) + ": " + steps[i].Error
		}
	}
	return "."
}

type kpi struct{ Value, Label string }

// kpis are the run's totals: elapsed (from the first step's start to the
// last step's end, or to now while the run goes on), API cost, tokens,
// dispatches and steps.
func kpis(steps []driver.RunStep, ds []driver.RunDispatch, running bool, now time.Time) []kpi {
	var first, last time.Time
	var sum time.Duration
	for _, s := range steps {
		sum += s.Elapsed
		if s.StartedAt.IsZero() {
			continue
		}
		if first.IsZero() || s.StartedAt.Before(first) {
			first = s.StartedAt
		}
		if end := s.StartedAt.Add(s.Elapsed); end.After(last) {
			last = end
		}
	}
	elapsed := sum
	if !first.IsZero() {
		elapsed = last.Sub(first)
		if running && now.After(last) {
			elapsed = now.Sub(first)
		}
	}
	var cost float64
	var tokens int
	for _, d := range ds {
		cost += d.CostUSD
		tokens += d.InputTokens + d.OutputTokens
	}
	return []kpi{
		{formatDuration(elapsed), "elapsed"},
		{fmt.Sprintf("$%.2f", cost), "API cost"},
		{formatTokens(tokens), "tokens"},
		{fmt.Sprint(len(ds)), "dispatches"},
		{fmt.Sprint(len(steps)), "steps"},
	}
}

// diagramData is one process drawn with the run on it.
type diagramData struct {
	ID, Name string
	Mermaid  template.HTML
}

// runningNow is the status line naming the node running now, from the
// step-start marker; empty without one.
func runningNow(cur *driver.RunCurrent) string {
	if cur == nil {
		return ""
	}
	s := cur.Path[len(cur.Path)-1]
	if !cur.StartedAt.IsZero() {
		s += " since " + cur.StartedAt.Local().Format("15:04:05")
	}
	return s
}

// diagrams draws every process the run entered, in the order the run first
// entered it, with each node the run reached marked done, failed or current.
// current, the step-start marker of a running run (nil otherwise), names the
// exact node stack running now; without it the running node is guessed from
// the last finished step.
func diagrams(eng *statemachine.Engine, steps []driver.RunStep, current *driver.RunCurrent, running, failed bool) []diagramData {
	status := map[string]string{}  // "process/NODE" -> class
	count := map[string]int{}      // leaf frame -> times it ran
	items := map[string][]string{} // source frame -> the channels its clones ran for
	canon := func(path []string) []string { return sourcePath(eng, path, items) }
	var order []string
	seen := map[string]bool{}
	lastErr := -1
	paths := make([][]string, len(steps)) // each step's path, clones mapped to their source
	for i, s := range steps {
		paths[i] = canon(s.Path)
		for _, f := range paths[i] {
			if _, ok := status[f]; !ok {
				status[f] = nodeDone
			}
			if p := processOf(f); !seen[p] {
				seen[p] = true
				order = append(order, p)
			}
		}
		if n := len(paths[i]); n > 0 {
			leaf := paths[i][n-1]
			count[leaf]++
			if s.Error != "" {
				status[leaf] = nodeFailed
				lastErr = i
			} else {
				status[leaf] = nodeDone
			}
		}
	}
	// A failed run: the chain down to the last failed step failed with it.
	if failed && lastErr >= 0 {
		for _, f := range paths[lastErr] {
			status[f] = nodeFailed
		}
	}
	// A running run with a marker: every frame of its stack runs now.
	if current != nil {
		for _, f := range canon(current.Path) {
			status[f] = nodeCurrent
			if p := processOf(f); !seen[p] {
				seen[p] = true
				order = append(order, p)
			}
		}
	} else if running && len(steps) > 0 {
		// No marker: the run is still inside the sub-flows its last step
		// ran under.
		p := paths[len(paths)-1]
		for i := 0; i+1 < len(p); i++ {
			status[p[i]] = nodeCurrent
		}
	}
	var out []diagramData
	for _, id := range order {
		proc := eng.Processes[id]
		name := id
		if proc != nil && proc.Name != "" {
			name = proc.Name
		}
		out = append(out, diagramData{ID: id, Name: name, Mermaid: htmlview.MermaidBlock(processMermaid(id, proc, status, count, items))})
	}
	return out
}

// sourcePath maps each frame of path that names a node a load-time unroll
// cloned per channel (or per external system), and that the static process
// does not hold, back to the node it was cloned from
// (statemachine.UnrolledSource), so the run marks that node on the diagram
// instead of a standalone box. The clone's channel is added to items under
// the source frame, in first-seen order, for the node's label. path itself
// is left unchanged.
func sourcePath(eng *statemachine.Engine, path []string, items map[string][]string) []string {
	out := make([]string, len(path))
	for i, f := range path {
		out[i] = f
		pid, nid, ok := strings.Cut(f, "/")
		if !ok {
			continue
		}
		proc := eng.Processes[pid]
		if proc == nil {
			continue
		}
		if _, known := proc.Nodes[nid]; known {
			continue
		}
		anchor, item, ok := statemachine.UnrolledSource(pid, nid)
		if !ok {
			continue
		}
		if _, known := proc.Nodes[anchor]; !known {
			continue
		}
		src := pid + "/" + anchor
		out[i] = src
		if !slices.Contains(items[src], item) {
			items[src] = append(items[src], item)
		}
	}
	return out
}

func processOf(frame string) string {
	if i := strings.Index(frame, "/"); i >= 0 {
		return frame[:i]
	}
	return frame
}

// processMermaid draws one process as a Mermaid flowchart. Nodes the run
// reached carry their status class; a node the run reached that the process
// definition does not hold (a node cloned at run time, e.g. per channel) is
// drawn on its own, so no step goes missing from the picture.
//
// A node whose run-time clones ran (see sourcePath) shows their channels in
// its label, e.g. "Implement System (api, ui)".
func processMermaid(id string, proc *statemachine.Process, status map[string]string, count map[string]int, items map[string][]string) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	b.WriteString("classDef done fill:#dcf1e5,stroke:#1f7a4d,color:#1b1b1b\n")
	b.WriteString("classDef failed fill:#f8e0dd,stroke:#b4322a,color:#1b1b1b,stroke-width:2px\n")
	b.WriteString("classDef current fill:#fbeccf,stroke:#a86400,color:#1b1b1b,stroke-width:3px\n")
	var ids []string
	nodes := map[string]statemachine.Node{}
	if proc != nil {
		for nid, n := range proc.Nodes {
			ids = append(ids, nid)
			nodes[nid] = n
		}
	}
	prefix := id + "/"
	for f := range status {
		if nid, ok := strings.CutPrefix(f, prefix); ok {
			if _, known := nodes[nid]; !known {
				ids = append(ids, nid)
			}
		}
	}
	sort.Strings(ids)
	// Draw the start node first so Mermaid lays the flow out from it.
	if proc != nil && proc.Start != "" {
		for i, nid := range ids {
			if nid == proc.Start {
				ids = append([]string{nid}, append(ids[:i:i], ids[i+1:]...)...)
				break
			}
		}
	}
	for _, nid := range ids {
		n, known := nodes[nid]
		label := nid
		if known && n.Raw.Name != "" {
			label = n.Raw.Name
		}
		frame := prefix + nid
		if its := items[frame]; len(its) > 0 {
			label += " (" + strings.Join(its, ", ") + ")"
		}
		if c := count[frame]; c > 1 {
			label += fmt.Sprintf(" ×%d", c)
		}
		fmt.Fprintf(&b, "%s%s\n", mermaidID(nid), shape(n.Kind, known, label))
		if cls, ok := status[frame]; ok {
			fmt.Fprintf(&b, "class %s %s\n", mermaidID(nid), cls)
		}
	}
	if proc != nil {
		for _, e := range proc.Edges {
			if e.Predicate != "" {
				fmt.Fprintf(&b, "%s -->|\"%s\"| %s\n", mermaidID(e.From), mermaidText(e.Predicate), mermaidID(e.To))
			} else {
				fmt.Fprintf(&b, "%s --> %s\n", mermaidID(e.From), mermaidID(e.To))
			}
		}
	}
	return b.String()
}

func mermaidID(nodeID string) string {
	var b strings.Builder
	b.WriteString("n_")
	for _, r := range nodeID {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func mermaidText(s string) string {
	return strings.NewReplacer(`"`, "#quot;", "|", "#124;", "\n", " ").Replace(s)
}

func shape(k statemachine.NodeKind, known bool, label string) string {
	l := `"` + mermaidText(label) + `"`
	if !known {
		return "[" + l + "]"
	}
	switch k {
	case statemachine.StartEvent, statemachine.EndEvent, statemachine.Halt:
		return "([" + l + "])"
	case statemachine.Branch:
		return "{" + l + "}"
	case statemachine.SubFlow:
		return "[[" + l + "]]"
	case statemachine.UserTask:
		return "[/" + l + "/]"
	}
	return "[" + l + "]"
}

type stepRow struct {
	Time, Step, Kind, Detail, Where, Elapsed, Error string
}

func stepRows(steps []driver.RunStep) []stepRow {
	out := make([]stepRow, 0, len(steps))
	for _, s := range steps {
		r := stepRow{Step: stepLabel(s), Kind: s.Kind, Elapsed: formatDuration(s.Elapsed), Error: s.Error}
		if !s.StartedAt.IsZero() {
			r.Time = s.StartedAt.Local().Format("15:04:05")
		}
		var detail []string
		if s.Channel != "" {
			detail = append(detail, s.Channel)
		}
		if s.Detail != "" && s.Detail != r.Step {
			detail = append(detail, s.Detail)
		}
		r.Detail = strings.Join(detail, " · ")
		if n := len(s.Path); n > 0 {
			r.Where = s.Path[n-1]
		}
		out = append(out, r)
	}
	return out
}

func stepLabel(s driver.RunStep) string {
	if s.WorkflowStep != "" {
		return s.WorkflowStep
	}
	return s.Name
}

type dispatchRow struct {
	Time, Agent, Model, Tokens, Cost, Elapsed, Error string
}

func dispatchRows(ds []driver.RunDispatch) []dispatchRow {
	out := make([]dispatchRow, 0, len(ds))
	for _, d := range ds {
		r := dispatchRow{Agent: d.Agent, Elapsed: formatDuration(d.Elapsed), Error: d.Error, Tokens: "—", Cost: "—"}
		if d.Channel != "" {
			r.Agent += " (" + d.Channel + ")"
		}
		if d.AttemptMax > 0 {
			r.Agent += fmt.Sprintf(" · attempt %d/%d", d.AttemptNumber, d.AttemptMax)
		}
		r.Model = strings.Trim(d.Model+" · "+d.Effort, " ·")
		if d.HasUsage {
			r.Tokens = formatTokens(d.InputTokens + d.OutputTokens)
			r.Cost = fmt.Sprintf("$%.2f", d.CostUSD)
		}
		if !d.StartedAt.IsZero() {
			r.Time = d.StartedAt.Local().Format("15:04:05")
		}
		out = append(out, r)
	}
	return out
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm %02ds", h, m, s)
	}
	return fmt.Sprintf("%dm %02ds", m, s)
}

func formatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprint(n)
}

// useCaseLink is one use case the run touched, linked to its docs site page
// when Href is set.
type useCaseLink struct{ ID, Href string }

type pageData struct {
	Run, Status, Ticket string
	Quiet               string
	Running             bool
	RunningNow          string
	RefreshMS           int64
	RefreshS            int
	KPIs                []kpi
	Processes           []diagramData
	Steps               []stepRow
	Dispatches          []dispatchRow
	UseCases            []useCaseLink
	SiteNote            string
}

var bodyTmpl = template.Must(template.New("run").Parse(`<style>
.rv-kpis{display:flex;flex-wrap:wrap;gap:12px}
.rv-kpis .kpi{min-width:110px}
.rv-proc{margin-top:14px}
.rv-legend{display:flex;gap:8px;flex-wrap:wrap;margin:6px 0 2px}
.rv-err{color:var(--bad)}
</style>
<div class="stack">
<div class="panel">
  <div class="between"><h2>Status: {{if .Quiet}}no activity since {{.Quiet}}{{else}}{{.Status}}{{end}}</h2>{{if .Running}}<span class="live"><i></i>Live · refreshes every {{.RefreshS}} s</span>{{end}}</div>
  {{- if .RunningNow}}<p class="small">Running now: <span class="mono">{{.RunningNow}}</span></p>{{end}}
  <div class="kpis rv-kpis">{{range .KPIs}}<div class="kpi"><b>{{.Value}}</b><span>{{.Label}}</span></div>{{end}}</div>
</div>
<div class="panel">
  <h2>Use cases</h2>
  {{- if .UseCases}}
  <div class="row">{{range .UseCases}}{{if .Href}}<a class="pill p-acc mono" href="{{.Href}}">{{.ID}}</a>{{else}}<span class="pill p-none mono">{{.ID}}</span>{{end}} {{end}}</div>
  {{- else}}
  <p class="muted">This run touched no use case yet (no UC-NNN in its steps or its agents' outputs).</p>
  {{- end}}
  {{- if .SiteNote}}<p class="muted small">{{.SiteNote}}</p>{{end}}
</div>
<div class="panel">
  <h2>Process</h2>
  <div class="rv-legend"><span class="pill p-ok">done</span><span class="pill p-run">running now</span><span class="pill p-bad">failed</span><span class="pill p-none">not reached</span></div>
  {{- if .Processes}}
  {{- range .Processes}}
  <div class="rv-proc"><h3>{{.Name}} <span class="mono muted small">{{.ID}}</span></h3><div class="scroll">{{.Mermaid}}</div></div>
  {{- end}}
  {{- else}}
  <p class="muted">No step of this run has a recorded node path yet (it has not finished a step, or it predates the run view).</p>
  {{- end}}
</div>
<div class="panel">
  <h2>Steps</h2>
  <div class="scroll"><table><thead><tr><th>Start</th><th>Step</th><th>Kind</th><th>Detail</th><th>Node</th><th class="num">Elapsed</th></tr></thead><tbody>
  {{- range .Steps}}
  <tr><td class="mono">{{.Time}}</td><td>{{.Step}}{{if .Error}}<div class="rv-err small">✗ {{.Error}}</div>{{end}}</td><td>{{.Kind}}</td><td class="small">{{.Detail}}</td><td class="mono small">{{.Where}}</td><td class="num">{{.Elapsed}}</td></tr>
  {{- else}}
  <tr><td colspan="6" class="muted">No steps recorded yet.</td></tr>
  {{- end}}
  </tbody></table></div>
</div>
<div class="panel">
  <h2>Agent dispatches</h2>
  <div class="scroll"><table><thead><tr><th>Start</th><th>Agent</th><th>Model</th><th class="num">Tokens</th><th class="num">API cost</th><th class="num">Elapsed</th></tr></thead><tbody>
  {{- range .Dispatches}}
  <tr><td class="mono">{{.Time}}</td><td>{{.Agent}}{{if .Error}}<div class="rv-err small">✗ {{.Error}}</div>{{end}}</td><td class="small">{{.Model}}</td><td class="num">{{.Tokens}}</td><td class="num">{{.Cost}}</td><td class="num">{{.Elapsed}}</td></tr>
  {{- else}}
  <tr><td colspan="6" class="muted">No agent dispatches recorded yet.</td></tr>
  {{- end}}
  </tbody></table></div>
</div>
</div>
{{- if .Running}}
<script>setTimeout(function(){location.reload();},{{.RefreshMS}});</script>
{{- end}}
`))
