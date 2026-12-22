package dashboard

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itchyny/gojq"
)

//go:embed render.jq
var renderJQ string

// checksMark ends the part of render.jq that decides the checks.
const checksMark = "] as $checks"

// checksTail turns that part into the check states alone.
const checksTail = checksMark + ` | ($checks | map({(.nm): {s: .s, one: .one}}) | add)`

// Check is one row of the page: its color and status line.
type Check struct {
	Color string `json:"s"`
	Line  string `json:"one"`
}

// Page is a rendered build.
type Page struct {
	HTML   string
	Checks map[string]Check
}

// Saved is a build's data as saved.
type Saved map[string]any

// ParseSaved reads a saved data file.
func ParseSaved(data []byte) (Saved, error) {
	var s Saved
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	if _, ok := s["repos"].([]any); !ok {
		return nil, errors.New("it has no repos list")
	}
	return s, nil
}

// Now is the time the data was collected, or def when it names none.
func (s Saved) Now(def time.Time) time.Time {
	text, _ := s["now"].(string)
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t
	}
	return def
}

// Render renders saved data, ages counted from now. rerendered notes on the
// page that it is not a fresh build.
func Render(data Saved, now time.Time, rerendered bool) (Page, error) {
	input := make(map[string]any, len(data)+1)
	for k, v := range data {
		input[k] = v
	}
	if rerendered {
		input["rerendered"] = true
	}
	at := now.UTC().Format(timeLayout)
	html, err := runJQ(renderJQ, input, at)
	if err != nil {
		return Page{}, fmt.Errorf("render the page: %w", err)
	}
	text, ok := html.(string)
	if !ok || text == "" {
		return Page{}, errors.New("the page came out empty")
	}
	head, _, ok := strings.Cut(renderJQ, checksMark)
	if !ok {
		return Page{}, errors.New("the renderer names no checks")
	}
	states, err := runJQ(head+checksTail, input, at)
	if err != nil {
		return Page{}, fmt.Errorf("read the check states: %w", err)
	}
	encoded, err := json.Marshal(states)
	if err != nil {
		return Page{}, err
	}
	p := Page{HTML: text + "\n"}
	return p, json.Unmarshal(encoded, &p.Checks)
}

func runJQ(program string, input map[string]any, now string) (any, error) {
	query, err := gojq.Parse(program)
	if err != nil {
		return nil, err
	}
	code, err := gojq.Compile(query, gojq.WithVariables([]string{"$now"}))
	if err != nil {
		return nil, err
	}
	v, ok := code.Run(input, now).Next()
	if !ok {
		return nil, errors.New("no output")
	}
	if err, ok := v.(error); ok {
		return nil, err
	}
	return v, nil
}
