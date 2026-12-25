package spec

import (
	"fmt"
	"regexp"
	"strings"
)

// SystemContextFile is the system context (C4 level 1) kickoff keeps in the use
// cases dir, beside UseCaseDiagramFile: the users and the external systems of
// the product, and a diagram drawn from the two lists. It is not a use case, so
// LoadDir skips it.
const SystemContextFile = "system-context.md"

// The headings of SystemContextFile.
const (
	contextUsers   = "Users"
	contextSystems = "External systems"
	contextDiagram = "Diagram"
)

// SystemContext is the content of SystemContextFile. The lists are the only
// source of the names; Render draws the diagram from them.
type SystemContext struct {
	// Product is the name of the product, for the box in the middle of the
	// diagram; "" when it is not known. It is in no list, so parsing leaves it "".
	Product         string
	Users           []SystemContextEntry // the primary actors
	ExternalSystems []SystemContextEntry // the secondary actors
	// Problems say why the lists can't be used, one sentence each.
	Problems []string
	// Drawn is what the file has under its diagram heading, "" when it has none.
	Drawn string
}

// SystemContextEntry is a user or an external system, with one line on it.
type SystemContextEntry struct {
	Name string `json:"name"`
	What string `json:"what"`
}

// unusableInName are the characters a name can't have: they separate names in
// the use case table and in the prototype, or end a name in a diagram.
const unusableInName = ",;|\"*`<>"

var listEntry = regexp.MustCompile(`^[-*+]\s+(.*)$`)

// ParseSystemContext reads the content of SystemContextFile. Every file has a
// result; Problems says what is wrong with it.
func ParseSystemContext(content string) SystemContext {
	var c SystemContext
	problem := func(format string, args ...any) { c.Problems = append(c.Problems, fmt.Sprintf(format, args...)) }
	lists := map[string]*[]SystemContextEntry{contextUsers: &c.Users, contextSystems: &c.ExternalSystems}
	seen, named := map[string]bool{}, map[string]bool{}
	section, fence := "", false // fence: inside the drawn block
	var drawn []string
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if m := sectionHeading.FindStringSubmatch(line); m != nil {
			section = m[1]
			for _, known := range []string{contextUsers, contextSystems, contextDiagram} {
				if strings.EqualFold(section, known) {
					section = known
				}
			}
			switch {
			case seen[section]:
				problem("The heading `## %s` is there twice.", section)
			case lists[section] == nil && section != contextDiagram:
				problem("The heading `## %s` is not part of the system context: it has only the users and the external systems.", section)
			}
			seen[section] = true
			continue
		}
		text := strings.TrimSpace(line)
		list := lists[section]
		switch {
		case section == contextDiagram:
			drawn = append(drawn, line)
			if strings.HasPrefix(text, "```") {
				fence = !fence
			} else if !fence && listEntry.MatchString(text) { // it would be lost when the diagram is drawn
				problem("The entry %q is under `## %s`: move it to its list.", text, contextDiagram)
			}
			continue
		case text == "" || section == "" && strings.HasPrefix(text, "# "):
			continue
		case list == nil:
			problem("The line %q is in neither list.", text)
			continue
		}
		m := listEntry.FindStringSubmatch(text)
		if m != nil {
			text = m[1]
		}
		if strings.EqualFold(strings.Trim(text, "*_. "), "none") {
			continue
		}
		name, what, _ := strings.Cut(strings.ReplaceAll(text, "**", ""), ":")
		name, what = plainName(name), plainName(what)
		switch {
		case m == nil:
			problem("The line %q under `## %s` is no list entry: each entry is one line, `- **<Name>**: <one line on it>`.", text, section)
		case name == "":
			problem("The entry %q under `## %s` has no name.", text, section)
		case strings.ContainsAny(name, unusableInName):
			problem("The name %q can't be used: it has one of the characters %s.", name, unusableInName)
		case named[nameKey(name)]:
			problem("The name %q is in the lists more than once.", name)
		default:
			if what == "" {
				problem("%q under `## %s` has no line on what it is.", name, section)
			}
			named[nameKey(name)] = true
			*list = append(*list, SystemContextEntry{name, what})
		}
	}
	for _, heading := range []string{contextUsers, contextSystems} {
		if !seen[heading] {
			problem("The heading `## %s` is missing.", heading)
		}
	}
	if seen[contextUsers] && len(c.Users) == 0 {
		problem("There is no user.")
	}
	c.Drawn = strings.TrimSpace(strings.Join(drawn, "\n"))
	return c
}

// Render is the whole file: the lists, and the diagram drawn from them.
func (c SystemContext) Render() string {
	var b strings.Builder
	b.WriteString("# System context\n")
	for _, s := range c.Sections() {
		b.WriteString("\n" + s.Text)
	}
	return b.String()
}

// SystemContextSection is a part of the file, with its heading.
type SystemContextSection struct{ Name, Text string }

// Sections are the parts of the file in its order: the two lists and the
// diagram.
func (c SystemContext) Sections() []SystemContextSection {
	list := func(entries []SystemContextEntry) string {
		if len(entries) == 0 {
			return "None."
		}
		lines := make([]string, len(entries))
		for i, e := range entries {
			lines[i] = fmt.Sprintf("- **%s**: %s", e.Name, e.What)
		}
		return strings.Join(lines, "\n")
	}
	out := []SystemContextSection{{contextUsers, list(c.Users)}, {contextSystems, list(c.ExternalSystems)}, {contextDiagram, c.Diagram()}}
	for i, s := range out {
		out[i].Text = fmt.Sprintf("## %s\n\n%s\n", s.Name, s.Text)
	}
	return out
}

// Diagram is what the file has under its diagram heading: the system as one box
// between its users and its external systems.
func (c SystemContext) Diagram() string {
	var b strings.Builder
	b.WriteString("```mermaid\nflowchart LR\n")
	name := strings.NewReplacer(`"`, "'", "<", "", ">", "", "`", "'").Replace(plainName(c.Product))
	if name == "" {
		name = "The system"
	}
	fmt.Fprintf(&b, "  system[[\"%s\"]]\n", name)
	for i, u := range c.Users {
		fmt.Fprintf(&b, "  user%d([\"%s\"]) --> system\n", i+1, u.Name)
	}
	for i, s := range c.ExternalSystems {
		fmt.Fprintf(&b, "  system --> external%d[\"%s\"]\n", i+1, s.Name)
	}
	b.WriteString("```")
	return b.String()
}

var systemBox = regexp.MustCompile(`(?m)^  system\[\[".*"\]\]$`)

// ReplacesDrawn reports whether the diagram takes the place of one that does not
// fit the lists. Another name of the product is no such difference.
func (c SystemContext) ReplacesDrawn() bool {
	unnamed := func(diagram string) string { return systemBox.ReplaceAllString(diagram, "") }
	return c.Drawn != "" && unnamed(c.Drawn) != unnamed(c.Diagram())
}

// SameName reports whether two names of a user or an external system are the
// same: letter case and the width of spaces make no difference.
func SameName(a, b string) bool { return nameKey(a) == nameKey(b) }

func nameKey(name string) string { return strings.ToLower(plainName(name)) }

// plainName puts a name on one line.
func plainName(name string) string { return strings.Join(strings.Fields(name), " ") }

// SplitNames reads a list of names such as "Customer, Owner"; "None" and a dash
// stand for no name.
func SplitNames(list string) []string {
	var out []string
	for _, name := range strings.FieldsFunc(list, func(r rune) bool { return strings.ContainsRune(",;\r\n", r) }) {
		name = plainName(strings.NewReplacer("**", "", "`", "").Replace(name))
		if name != "" && !strings.EqualFold(strings.Trim(name, "().-–—"), "none") && strings.Trim(name, "-–—") != "" {
			out = append(out, name)
		}
	}
	return out
}
