package spec

import (
	"strings"
	"testing"
)

const areasFile = `# Use cases

| Use case | Who | Screens |
|---|---|---|
| UC-001 Plan meetup | Organizer | New meetup |
| UC-002 Invite speaker | Organizer | Meetup |
| UC-010 Submit talk | Speaker | Talk |

## Planning

` + "```mermaid" + `
flowchart LR
  o[Organizer] --> a([UC-001 Plan meetup])
  %% UC-077 is only a comment
` + "```" + `

## Speakers

` + "```mermaid" + `
flowchart LR
  o[Organizer] --> a([UC-002 Invite speaker])
  s[Speaker] --> b([UC-010 Submit talk])
` + "```" + `

## External systems

- **Email service**: invitations

## Use case dependencies

` + "```mermaid" + `
flowchart LR
  UC-001["Plan meetup"]
  UC-055["Not in an area"]
  UC-001 -->|"needs a meetup"| UC-055
` + "```" + `

## Use case priorities

| Use case | Title | Priority | Why |
|---|---|---|---|
| UC-066 | Not in the table | 1 | x |
`

func names(d UseCaseDiagram, area bool) string {
	var out []string
	for _, s := range d.Sections {
		if s.IsArea() == area {
			out = append(out, s.Name+"="+strings.Join(append(s.Listed, s.Drawn...), "+"))
		}
	}
	return strings.Join(out, ", ")
}

func TestParseUseCaseDiagramReadsAllAreasAndNotTheDependencies(t *testing.T) {
	for _, content := range []string{areasFile, strings.ReplaceAll(areasFile, "\n", "\r\n")} {
		d := ParseUseCaseDiagram(content)
		if got := strings.Join(d.UseCases(), " "); got != "UC-001 UC-002 UC-010" {
			t.Errorf("use cases: %s", got)
		}
		if got := names(d, true); got != "Planning=UC-001, Speakers=UC-002+UC-010" {
			t.Errorf("areas: %s", got)
		}
		if got := names(d, false); got != "=UC-001+UC-002+UC-010, External systems=, Use case dependencies=, Use case priorities=" {
			t.Errorf("other sections: %s", got)
		}
		if p := d.Problems(); len(p) != 0 || !d.HasDiagram {
			t.Errorf("problems: %q, has a diagram: %v", p, d.HasDiagram)
		}
		var texts []string
		for _, s := range d.Sections {
			texts = append(texts, s.Text)
		}
		if strings.Join(texts, "\n") != areasFile {
			t.Error("the sections are not the whole file")
		}
	}
}

func TestUseCaseDiagramReportsAUseCaseInNoAreaOrInTwo(t *testing.T) {
	block := func(ids string) string { return "```mermaid\nflowchart LR\n  a([" + ids + "])\n```\n" }
	table := "| Use case | Who |\n|---|---|\n| UC-001 Plan | Organizer |\n"
	for name, c := range map[string]struct{ content, want string }{
		"only in the table":           {table + "\n## Talks\n\n" + block("UC-002 Talk"), "UC-001 is in no area"},
		"the diagram has no heading":  {"# Use cases\n\n" + block("UC-001 Plan"), "UC-001 is in no area"},
		"only in the dependencies":    {table + "\n" + UseCaseDependenciesHeading + "\n\n" + block("UC-001 Plan"), "UC-001 is in no area"},
		"in two areas":                {table + "\n## Planning\n" + block("UC-001 Plan") + "\n## Talks\n" + block("UC-001 Plan"), "UC-001 is in more than one area: Planning, Talks"},
		"two diagrams of one area":    {table + "\n## Planning\n" + block("UC-001 Plan") + block("UC-001 Plan"), ""},
		"a heading inside a block":    {table + "\n## Planning\n```mermaid\nflowchart LR\n## x\n  a([UC-001 Plan])\n```\n", ""},
		"a later table is not listed": {table + "\n## Planning\n" + block("UC-001 Plan") + "\n## Notes\n\n| UC-009 | later |\n", ""},
	} {
		got := strings.Join(ParseUseCaseDiagram(c.content).Problems(), "; ")
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: problems %q, want %q", name, got, c.want)
		}
	}
}
