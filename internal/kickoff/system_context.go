package kickoff

import (
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/spec"
)

// The system context: its lists of users and external systems are the only
// source of both. Kickoff draws its diagram from them, and checks that the later
// steps name nobody else.

// readContext reads the system context. A missing file is an fs.ErrNotExist
// error.
func readContext(l Layout) (spec.SystemContext, string, error) {
	data, err := os.ReadFile(l.Abs(l.ContextFile()))
	c := spec.ParseSystemContext(string(data))
	if err == nil {
		c.Product, err = productName(l)
	}
	return c, string(data), err
}

// ReadSystemContext reads the users and the external systems of the product.
func ReadSystemContext(l Layout) (spec.SystemContext, error) {
	c, _, err := readContext(l)
	if err != nil {
		return c, fmt.Errorf("read the users and external systems: %w", err)
	}
	return c, nil
}

// Redraw writes the diagrams of ph again from its lists: the one of the system
// context, or those of the use cases. note says that this replaced others, e.g.
// a change made in a diagram by hand; it is "" when there is nothing to say.
func Redraw(l Layout, ph Phase) (note string, err error) {
	var replaced bool
	var said string
	switch ph {
	case PhaseContext:
		replaced, err = drawSystemContext(l)
		said = fmt.Sprintf("The diagram in %s did not fit its lists, so it was drawn again from them. A change made in the diagram itself is replaced: change the lists instead.", l.ContextFile())
	case PhaseDiagram:
		replaced, err = drawUseCases(l)
		said = fmt.Sprintf("What is below the list in %s did not fit it, so the diagrams were drawn again from the list. A change made in a diagram itself is replaced: change the list instead.", l.DiagramFile())
	}
	if err != nil || !replaced {
		return "", err
	}
	return said, nil
}

// drawFromLists is Redraw that also prints the note.
func drawFromLists(o Options, ph Phase) (note string, err error) {
	if note, err = Redraw(o.Layout, ph); note != "" {
		fmt.Fprintln(o.Stdout, note)
	}
	return note, err
}

// drawSystemContext writes the diagram of the system context again from its
// lists. replaced says that the file had another diagram. Lists that can't be
// used are left as they are: the approval is refused until they are right.
func drawSystemContext(l Layout) (replaced bool, err error) {
	c, text, err := readContext(l)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // the agent wrote none; that is reported where it is read
	}
	if err != nil {
		return false, err
	}
	if len(c.Problems) > 0 {
		return false, nil
	}
	if err := writeDrawn(l, l.ContextFile(), text, c.Render()); err != nil {
		return false, err
	}
	return c.ReplacesDrawn(), nil
}

// writeDrawn replaces the text of a file by what was drawn, when that differs.
func writeDrawn(l Layout, file, text, drawn string) error {
	if strings.ReplaceAll(text, "\r\n", "\n") == drawn {
		return nil
	}
	if err := replaceFile(l.Abs(file), []byte(drawn)); err != nil {
		return fmt.Errorf("draw the diagram in %s: %w", file, err)
	}
	return nil
}

// ContextCheck compares the names of a step with the system context.
type ContextCheck struct {
	// Changed says that the system context is not the approved one any more, and
	// what to do, "" when it is.
	Changed string `json:"changed,omitempty"`
	// Problems say what is wrong in the lists of the step itself: the system
	// context, or the use cases.
	Problems []string `json:"problems,omitempty"`
	// Missing are the names the step uses and the lists don't have.
	Missing []ContextName `json:"missing,omitempty"`
	// Unused are the names of the lists the step never uses.
	Unused []ContextName `json:"unused,omitempty"`
	// Notes say what a use case list from before kickoff held that is not kept.
	Notes []string `json:"notes,omitempty"`
	// Unnamed says that the step names nobody, so there is nothing to compare,
	// e.g. for the user's own mockups used as they are.
	Unnamed bool `json:"unnamed,omitempty"`
}

// Kinds of a ContextName.
const (
	kindUser   = "user"
	kindSystem = "external system"
)

// ContextName is a user or an external system, and where a step names it.
type ContextName struct {
	Kind  string   `json:"kind"`
	Name  string   `json:"name"`
	Where []string `json:"where,omitempty"`
}

func (n ContextName) String() string {
	s := fmt.Sprintf("the %s %q", n.Kind, n.Name)
	if len(n.Where) > 0 {
		s += " (" + strings.Join(n.Where, ", ") + ")"
	}
	return s
}

func joinNames(names []ContextName) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n.String()
	}
	return strings.Join(out, "; ")
}

// Blocks says why the step can't be approved, "" when it can.
func (c *ContextCheck) Blocks() string {
	switch {
	case c == nil:
		return ""
	case c.Changed != "":
		return c.Changed
	case len(c.Problems) > 0:
		return "what is in its file is not right: " + strings.Join(c.Problems, " ")
	case len(c.Missing) > 0:
		return "it names what the system context does not have: " + joinNames(c.Missing) + ". Add them to the system context (`gh optivem kickoff --redo system-context --feedback \"...\"`), or have them changed here"
	}
	return ""
}

// CheckContext checks the system context at its own step, and at a later one
// whether it is still the approved one and has all users and external systems
// the step names. It is nil where there is nothing to check.
func CheckContext(l Layout, ph Phase) (*ContextCheck, error) {
	if ph == PhaseDescription {
		return nil, nil
	}
	check, err := namesInContext(l, ph)
	if err != nil || ph == PhaseContext {
		return check, err
	}
	prog, err := LoadProgress(l)
	if err != nil {
		return nil, err
	}
	if _, was := prog.Approvals[string(PhaseContext)]; !was {
		return check, nil // it is asked about before the later step is
	}
	if ok, err := prog.stillApproved(l, PhaseContext); err != nil || ok {
		return check, err
	}
	if check == nil {
		check = &ContextCheck{}
	}
	check.Changed = l.ContextFile() + " changed since you approved it, so approve the system context first: stop here and run `gh optivem kickoff` again, it asks about that step. Or undo the change to the file"
	return check, nil
}

// namesInContext is CheckContext without the approval of the system context.
func namesInContext(l Layout, ph Phase) (*ContextCheck, error) {
	c, _, err := readContext(l)
	if errors.Is(err, fs.ErrNotExist) {
		if ph == PhaseContext {
			return &ContextCheck{Problems: []string{l.ContextFile() + " is missing."}}, nil
		}
		return nil, nil // the step of the system context comes first
	}
	if err != nil {
		return nil, err
	}
	if ph == PhaseContext {
		return &ContextCheck{Problems: c.Problems}, nil
	}
	if ph == PhasePrototype {
		used, err := prototypeNames(l)
		if err != nil {
			return nil, err
		}
		return compareNames(c, used), nil
	}
	list, _, err := readUseCases(l)
	if errors.Is(err, fs.ErrNotExist) {
		return &ContextCheck{Problems: []string{l.DiagramFile() + " is missing."}}, nil
	}
	if err != nil {
		return nil, err
	}
	check := compareNames(c, useCaseNames(list))
	prog, err := LoadProgress(l)
	if err != nil {
		return nil, err
	}
	kept, err := prog.existingProblems(l)
	if err != nil {
		return nil, err
	}
	check.Problems, check.Notes = append(list.Problems, kept...), prog.ExistingNotes
	return check, nil
}

func compareNames(c spec.SystemContext, used []ContextName) *ContextCheck {
	check := &ContextCheck{Unnamed: len(used) == 0}
	if check.Unnamed {
		return check
	}
	has := func(names []ContextName, name string) int {
		return slices.IndexFunc(names, func(n ContextName) bool { return spec.SameName(n.Name, name) })
	}
	var listed []ContextName
	for _, u := range c.Users {
		listed = append(listed, ContextName{Kind: kindUser, Name: u.Name})
	}
	for _, s := range c.ExternalSystems {
		listed = append(listed, ContextName{Kind: kindSystem, Name: s.Name})
	}
	for _, n := range used {
		if has(listed, n.Name) >= 0 {
			continue
		}
		at := has(check.Missing, n.Name)
		if at < 0 {
			at = len(check.Missing)
			check.Missing = append(check.Missing, ContextName{Kind: n.Kind, Name: n.Name})
		}
		for _, w := range n.Where {
			if m := &check.Missing[at]; !slices.Contains(m.Where, w) {
				m.Where = append(m.Where, w)
			}
		}
	}
	for _, n := range listed {
		if has(used, n.Name) < 0 {
			check.Unused = append(check.Unused, n)
		}
	}
	return check
}

// actorComment is a comment of a prototype page such as <!-- actor: Customer -->
// or <!-- external system: Payment Provider -->.
var actorComment = regexp.MustCompile(`(?is)<!--\s*(actor|external[ -]system)s?\s*:(.*?)-->`)

// prototypeNames are the names in the prototype's list of use cases and in the
// comments of its pages.
func prototypeNames(l Layout) ([]ContextName, error) {
	var out []ContextName
	// A list that can't be used is reported with the routes.
	if r, err := ReadRoutes(l); err == nil {
		for _, a := range r.Actors {
			out = append(out, ContextName{kindUser, strings.TrimSpace(a.Name), []string{RoutesFile}})
		}
	}
	if err := RefuseLinkedPrototype(l); err != nil {
		return nil, err
	}
	dir := l.Abs(PrototypeDir)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == dir {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if err != nil || !d.Type().IsRegular() || ext != ".html" && ext != ".htm" {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		for _, m := range actorComment.FindAllStringSubmatch(string(data), -1) {
			kind := kindUser
			if !strings.EqualFold(m[1], "actor") {
				kind = kindSystem
			}
			for _, name := range spec.SplitNames(html.UnescapeString(m[2])) {
				out = append(out, ContextName{kind, name, []string{filepath.ToSlash(rel)}})
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the users and external systems of the prototype: %w", err)
	}
	return out, nil
}

// listProblems asks the agent of ph to put its lists right, "" when they are or
// when it has not written any yet.
func listProblems(l Layout, ph Phase) (string, error) {
	made, err := fileExists(l.Abs(ReviewFiles(l, ph)[0]))
	if err != nil || !made {
		return "", err
	}
	check, err := CheckContext(l, ph)
	if err != nil || check == nil || len(check.Problems) == 0 {
		return "", err
	}
	return "\n\nThe file can't be used as it is. Fix this too:\n- " + strings.Join(check.Problems, "\n- "), nil
}

// sayContextCheck names, before the approval of ph, what does not fit the system
// context.
func sayContextCheck(o Options, ph Phase) error {
	check, err := CheckContext(o.Layout, ph)
	if err != nil || check == nil {
		return err
	}
	if check.Unnamed && ph != PhaseContext && len(check.Problems) == 0 {
		fmt.Fprintf(o.Stdout, "The %s names no users and no external systems, so it can't be compared with %s.\n", ph, o.Layout.ContextFile())
	}
	if len(check.Unused) > 0 {
		fmt.Fprintf(o.Stdout, "In the system context, but not used here: %s. That does not stop the approval.\n", joinNames(check.Unused))
	}
	for _, note := range check.Notes {
		fmt.Fprintln(o.Stdout, note)
	}
	if blocks := check.Blocks(); blocks != "" {
		fmt.Fprintf(o.Stdout, "%s can't be approved: %s.\n", ph, strings.TrimSuffix(blocks, "."))
	}
	return nil
}

// contextBlocks says why ph can't be approved: it names somebody the system
// context does not have, or the lists can't be used. "" when it can.
func contextBlocks(l Layout, ph Phase) (string, error) {
	check, err := CheckContext(l, ph)
	return check.Blocks(), err
}

// reopensLater drops the later approvals when the output of ph to approve is
// not the one they were given for.
func (p *Progress) reopensLater(l Layout, ph Phase) error {
	fp, err := Fingerprint(l, ph)
	if err != nil {
		return err
	}
	if a, ok := p.Approvals[string(ph)]; !ok || a.Fingerprint != fp {
		p.Invalidate(ph)
	}
	return nil
}
