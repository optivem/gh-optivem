package kickoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"strings"
)

// RoutesFile lists the use cases of the prototype per kind of user, each with its
// route: the screens and what is clicked on each. The prototype agent writes it; it
// is approved and committed with the prototype. For the user's own mockups that
// are used as they are, AgentRecognizer writes it, when it recognizes any.
const RoutesFile = PrototypeDir + "/use-cases.json"

const maxRoutes = 1 << 20

// Routes is the content of RoutesFile.
type Routes struct {
	Actors []RouteActor `json:"actors"`
}

// RouteActor is a kind of user of the product.
type RouteActor struct {
	Name     string         `json:"name"`
	UseCases []RouteUseCase `json:"useCases"`
}

// RouteUseCase is a use case as a route through the prototype.
type RouteUseCase struct {
	Title string        `json:"title"`
	Route []RouteScreen `json:"route"`
}

// RouteScreen is a screen of a route and what is clicked on it, in order. The
// last click leads to the next screen of the route.
type RouteScreen struct {
	Screen string       `json:"screen"` // a file in PrototypeDir, with an optional ?query or #part
	Clicks []RouteClick `json:"clicks,omitempty"`
}

// RouteClick is one thing to click.
type RouteClick struct {
	Element string `json:"element"` // its id in the screen's HTML, "" when it has none
	Label   string `json:"label"`   // what the user reads on it
}

// ReadRoutes reads RoutesFile. A missing file is an fs.ErrNotExist error; a file
// that lists no use case can't be used either.
func ReadRoutes(l Layout) (*Routes, error) {
	if err := RefuseLinkedPrototype(l); err != nil {
		return nil, err
	}
	data, err := readRegular(l, RoutesFile, maxRoutes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing: %w", RoutesFile, fs.ErrNotExist)
	}
	if err == nil {
		var r *Routes
		if r, err = parseRoutes(data); err == nil {
			return r, nil
		}
	}
	return nil, fmt.Errorf("%s can't be used: %w", RoutesFile, err)
}

func parseRoutes(data []byte) (*Routes, error) {
	var r Routes
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // a misspelled name would leave out part of a route
	if err := dec.Decode(&r); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is more text after the list")
	}
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	found := false
	for _, a := range r.Actors {
		if blank(a.Name) {
			return nil, errors.New("a kind of user has no name")
		}
		for _, u := range a.UseCases {
			if blank(u.Title) {
				return nil, fmt.Errorf("a use case of %q has no title", a.Name)
			}
			found = true
			for _, s := range u.Route {
				if blank(s.Screen) {
					return nil, fmt.Errorf("a step of the use case %q names no screen", u.Title)
				}
				for _, c := range s.Clicks {
					if blank(c.Label) {
						return nil, fmt.Errorf("a click of the use case %q on %s has no label", u.Title, s.Screen)
					}
				}
			}
		}
	}
	if !found {
		return nil, errNoUseCase
	}
	return &r, nil
}

// CheckedRoutes returns the routes for a review, with what is wrong in them, one
// sentence each. Without the file it returns nil; a file that can't be used is
// one of the problems. In the user's own mockups used as they are, a click on a
// part without an id is no problem: it keeps only its label.
func CheckedRoutes(l Layout) (*Routes, []string, error) {
	r, err := ReadRoutes(l)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, []string{err.Error()}, nil
	}
	prog, err := LoadProgress(l)
	if err != nil {
		return nil, nil, err
	}
	problems, err := r.problems(l, prog.usedAsIs())
	return r, problems, err
}

// problems names every screen and element of a route that the prototype doesn't
// have, and every place where a route does not go on. With asIs a click whose
// element is not there loses the element instead.
func (r *Routes) problems(l Layout, asIs bool) ([]string, error) {
	root, err := os.OpenRoot(l.Abs(PrototypeDir)) // a link can't lead outside
	if err != nil {
		return nil, err
	}
	defer root.Close()
	ids := map[string]map[string]bool{} // per screen file; no entry is no screen
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !mockupExts[strings.ToLower(path.Ext(p))] {
			return err
		}
		ids[p] = nil
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("check the routes in %s: %w", RoutesFile, err)
	}
	idsOf := func(file string) (map[string]bool, error) {
		if ids[file] == nil {
			ids[file] = map[string]bool{}
			if ext := strings.ToLower(path.Ext(file)); ext == ".html" || ext == ".htm" {
				data, err := root.ReadFile(file)
				if err != nil {
					return nil, fmt.Errorf("check the routes in %s: %w", RoutesFile, err)
				}
				ids[file] = elementIDs(string(data))
			}
		}
		return ids[file], nil
	}

	var out []string
	for _, a := range r.Actors {
		for _, u := range a.UseCases {
			add := func(format string, args ...any) {
				out = append(out, fmt.Sprintf("%s, %q: ", a.Name, u.Title)+fmt.Sprintf(format, args...))
			}
			if len(u.Route) == 0 {
				add("it has no route.")
			}
			for i, s := range u.Route {
				if i+1 < len(u.Route) && len(s.Clicks) == 0 {
					add("nothing to click on %s, so the route does not go on to %s.", s.Screen, u.Route[i+1].Screen)
				}
				file := screenFile(s.Screen)
				if _, ok := ids[file]; !ok {
					add("the screen %s is missing.", file)
					continue
				}
				have, err := idsOf(file)
				if err != nil {
					return nil, err
				}
				for j, c := range s.Clicks {
					switch {
					case have[c.Element]:
					case asIs:
						s.Clicks[j].Element = ""
					case c.Element == "":
						add("on the screen %s the click %q has no element.", file, c.Label)
					default:
						add("the screen %s has no element with the id %q (%s).", file, c.Element, c.Label)
					}
				}
			}
		}
	}
	return out, nil
}

// screenFile is the file of a screen such as "orders.html?state=empty".
func screenFile(screen string) string {
	if i := strings.IndexAny(screen, "?#"); i >= 0 {
		return screen[:i]
	}
	return screen
}

var (
	// What is not an element of the page itself.
	htmlNoElements = regexp.MustCompile(`(?is)<!--.*?-->|<script[\s>].*?</script\s*>|<style[\s>].*?</style\s*>|<template[\s>].*?</template\s*>`)
	htmlTag        = regexp.MustCompile(`<[a-zA-Z][^\s>]*((?:"[^"]*"|'[^']*'|[^'">])*)>`)
	htmlAttribute  = regexp.MustCompile(`([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?`)
)

// elementIDs are the ids of the elements in the page's own HTML.
func elementIDs(page string) map[string]bool {
	out := map[string]bool{}
	for _, tag := range htmlTag.FindAllStringSubmatch(htmlNoElements.ReplaceAllString(page, ""), -1) {
		for _, a := range htmlAttribute.FindAllStringSubmatch(tag[1], -1) {
			if id := html.UnescapeString(a[2] + a[3] + a[4]); strings.EqualFold(a[1], "id") && id != "" {
				out[id] = true
			}
		}
	}
	return out
}

// routesToFix tells the prototype agent what is wrong with the routes it works on,
// "" when nothing is.
func routesToFix(l Layout) (string, error) {
	r, problems, err := CheckedRoutes(l)
	if err != nil {
		return "", err
	}
	if r == nil && len(problems) == 0 {
		problems = []string{RoutesFile + " is missing: write it for the prototype as it is after this round."}
	}
	if len(problems) == 0 {
		return "", nil
	}
	return "\n## Use case routes to fix in this round\n\n- " + strings.Join(problems, "\n- ") + "\n", nil
}

// sayRouteProblems names, before the approval of the prototype, the routes that
// can't be followed.
func sayRouteProblems(o Options, ph Phase) error {
	if ph != PhasePrototype {
		return nil
	}
	r, problems, err := CheckedRoutes(o.Layout)
	switch {
	case err != nil:
		return err
	case len(problems) > 0:
		fmt.Fprintf(o.Stdout, "Not right in the use cases of the prototype (the agent is told in the next round):\n  %s\n", strings.Join(problems, "\n  "))
	case r == nil:
		return sayNoUseCases(o)
	}
	if r == nil {
		return nil // it can't be used, as said
	}
	return sayRecognized(o, r)
}

// lostRoutes says why the use cases of prototype the agent made or changed can't
// be used, nil when they can or when the prototype needs none.
func lostRoutes(l Layout, prog *Progress) (lost, err error) {
	if !prog.PrototypeByAgent {
		return nil, nil
	}
	if has, err := HasPrototype(l); err != nil || !has {
		return nil, err
	}
	_, lost = ReadRoutes(l)
	return lost, nil
}

func notApprovable(lost error) error {
	if lost == nil {
		return nil
	}
	return fmt.Errorf("the prototype is not approved, its list of use cases is lost: %w (run `gh optivem kickoff` without --approve, and the agent writes it again)", lost)
}

// restoreRoutes runs the prototype agent again when its list of use cases is lost,
// e.g. because its last run failed on that. With --approve it is an error: the
// user has not seen what the agent would make. willRun says that the agent runs
// anyway.
func restoreRoutes(ctx context.Context, o Options, prog *Progress, status PhaseStatus, willRun, approve bool) error {
	if status.Phase != PhasePrototype || !status.Generated || willRun {
		return nil
	}
	lost, err := lostRoutes(o.Layout, prog)
	if err != nil || lost == nil {
		return err
	}
	if approve {
		return notApprovable(lost)
	}
	fmt.Fprintf(o.Stdout, "The use cases of the prototype are lost: %v.\n", lost)
	sayAgentRuns(o, AgentPrototyper, "")
	return runPhaseAgent(ctx, o, prog, PhasePrototype, "The list of use cases is lost. Write "+RoutesFile+" again for the prototype as it is, and change nothing else.")
}

// notingTheAgent records PrototypeByAgent before the agent runs, so it is known
// however the run ends, and takes it back when a failed run changed nothing.
func notingTheAgent(l Layout, prog *Progress, run func() error) func() error {
	return func() error {
		if prog.PrototypeByAgent {
			return run()
		}
		before, err := prototypeHashes(l)
		if err != nil {
			return err
		}
		prog.PrototypeByAgent = true
		if err := prog.Save(l); err != nil {
			return err
		}
		failure := run()
		if failure == nil {
			return nil
		}
		after, err := prototypeHashes(l)
		if err == nil && maps.Equal(before, after) {
			prog.PrototypeByAgent = false
			err = prog.Save(l)
		}
		return errors.Join(failure, err)
	}
}
