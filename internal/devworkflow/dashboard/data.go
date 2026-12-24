// Package dashboard builds the Optivem Flow page: one static HTML page of what
// needs doing across repos. Collect reads GitHub and the clones into Data;
// Render turns saved Data (its JSON) into the page and the check states.
package dashboard

import "github.com/optivem/gh-optivem/internal/devworkflow/pipelines"

// Data is the collected data, the renderer's input. Its JSON is what --json
// saves and --from reads, so the keys are a file format: files saved by
// earlier builds must keep rendering.
type Data struct {
	Scope         string     `json:"scope"`
	Generated     string     `json:"generated"`
	Now           string     `json:"now"`
	Track         string     `json:"track"`
	ReadyLow      int        `json:"readyLow"`
	StaleHours    int        `json:"staleHours"`
	RefreshSecs   *float64   `json:"refreshSecs"`
	RefreshError  string     `json:"refreshError"`
	RunStaleHours int        `json:"runStaleHours"`
	IPStaleHours  int        `json:"ipStaleHours"`
	StuckHours    int        `json:"stuckHours"`
	Repos         []RepoData `json:"repos"`
	Runs          []RunInfo  `json:"runs"`
	RunsClosed    []RunInfo  `json:"runsClosed"`
	RoundsDays    int        `json:"roundsDays"`
	RunsError     string     `json:"runsError"`
	Calls         int        `json:"calls"`
	Seconds       int        `json:"seconds"`
	CallList      []Call     `json:"callList"`
	Rate          *Rate      `json:"rate"`
}

// RepoData is one repo's part of Data.
type RepoData struct {
	Repo        string          `json:"repo"`
	Errors      []string        `json:"errors"`
	Issues      []Ticket        `json:"issues"`
	Rounds      []Round         `json:"rounds"`
	ClosedStuck []ClosedTicket  `json:"closedStuck"`
	Pipelines   []pipelines.Run `json:"pipelines"`
	Watchers    []pipelines.Run `json:"watchers"`
	Setup       Setup           `json:"setup"`
}

// Setup says whether a repo's watchers and labels are in place.
type Setup struct {
	Watcher       string   `json:"watcher"` // bad, unreadable, ok or na
	Unwatched     []string `json:"unwatched"`
	Sonar         string   `json:"sonar"`         // bad, ok or na
	MissingLabels []string `json:"missingLabels"` // null when the labels could not be read
}

// Ticket is an open issue.
type Ticket struct {
	N           int       `json:"n"`
	Title       string    `json:"title"`
	Status      *string   `json:"status"`
	Updated     string    `json:"updated"`
	Labels      []string  `json:"labels"`
	Run         bool      `json:"run"`
	Deferred    bool      `json:"deferred"`
	Decision    bool      `json:"decision"`
	Human       bool      `json:"human"`
	Stuck       bool      `json:"stuck"`
	Blocked     bool      `json:"blocked"`
	NotBefore   *string   `json:"notBefore"`
	PipelineRed bool      `json:"pipelineRed"`
	Blockers    []Blocker `json:"blockers,omitempty"`
	StuckSince  *string   `json:"stuckSince,omitempty"`
	// Set only on a ticket that waits for its reporter (pending-verification).
	Assignees    []string `json:"assignees,omitempty"`
	PendingSince *string  `json:"pendingSince,omitempty"`
}

// Blocker is an open blocker of a ticket.
type Blocker struct {
	Ref    string   `json:"ref"`
	Labels []string `json:"labels"`
}

// ClosedTicket is a closed issue.
type ClosedTicket struct {
	N      int    `json:"n"`
	Title  string `json:"title"`
	Closed string `json:"closed"`
}

// Round counts how often a closed ticket went back.
type Round struct {
	Ref     string   `json:"ref"`
	URL     string   `json:"url"`
	Title   string   `json:"title"`
	Closed  string   `json:"closed"`
	Returns int      `json:"returns"`
	Stuck   int      `json:"stuck"`
	Runs    []string `json:"runs"`
}

// RunInfo is a run ticket; Total and Done count its checklist.
type RunInfo struct {
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	Updated string `json:"updated,omitempty"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
}

// Call is one GitHub call of the build.
type Call struct {
	At   string `json:"at"`
	OK   bool   `json:"ok"`
	Path string `json:"path"`
}

// Rate is the token's GitHub rate limit after the build.
type Rate struct {
	Left  int   `json:"left"`
	Limit int   `json:"limit"`
	Reset int64 `json:"reset"`
}
