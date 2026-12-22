package intake

import (
	"fmt"
	"regexp"
	"strings"
)

// Section is one extracted canonical section of the ticket body.
//
// Found is false when no heading matching Heading appears at H2-or-deeper
// depth, or when the heading exists but its body is empty after trimming.
// The latter case is treated identically to "absent" — an empty section
// carries no signal.
type Section struct {
	Heading string
	Body    string
	Found   bool
}

// ChecklistResult is the Checklist section with its `- [ ]` / `- [x]` items
// pre-parsed. Items is empty when the section is absent or has no checkbox
// lines; the embedded Section still carries the raw body so callers that
// only want the markdown (e.g. the prompt's ${checklist} substitution)
// keep working unchanged.
type ChecklistResult struct {
	Section
	Items []ChecklistItem
}

// ChecklistItem is one parsed `- [ ]` / `- [x]` line.
type ChecklistItem struct {
	Text    string
	Checked bool
}

// ESCCResult is the External System Contract Criteria section with its
// `External System: <name>` lines pre-parsed into Systems. The embedded
// Section carries the raw body verbatim so the contract-test writers receive
// the register bodies unaltered. The parser stays *semantically* dumb — it
// interprets only presence + the named systems, never the meaning of the
// Given/Then bodies — but it does validate the bodies' Gherkin *syntax* at
// intake (see gherkin.go: validateESCCGherkin), so a malformed step fails fast
// here rather than deep in a contract-test writer. Systems is empty when the
// section is absent or declares no `External System:` line.
type ESCCResult struct {
	Section
	Systems []string
}

// CheckedCount returns the number of items with Checked == true.
func (c ChecklistResult) CheckedCount() int {
	n := 0
	for _, it := range c.Items {
		if it.Checked {
			n++
		}
	}
	return n
}

// Result is the parsed shape of a ticket body. Every field corresponds to
// one canonical heading; absent or empty sections are reported with
// Found = false and an empty Body. The runtime decides which sections are
// load-bearing for a given dispatch via the load-bearing placeholder
// check in clauderun (e.g. write-acceptance-tests requires AC, the four
// structural cycles require Checklist) — the parser itself enforces only
// shape rules (see Parse / ParseSections).
type Result struct {
	Description                    Section
	AcceptanceCriteria             Section
	StepsToReproduce               Section
	Checklist                      ChecklistResult
	ExternalSystemContractCriteria ESCCResult
}

// CanonicalHeadings is the ordered list of section headings every ticket
// body may declare — the closed whitelist Parse enforces (no other heading
// is allowed) and the key set Parse extracts into the section map before
// running the shape rules in ParseSections.
var CanonicalHeadings = []string{
	SectionDescription,
	SectionAcceptanceCriteria,
	SectionStepsToReproduce,
	SectionChecklist,
	SectionExternalSystemContractCriteria,
	SectionUseCaseCriteria,
	SectionDecisions,
	SectionDesignNote,
}

// Parse extracts canonical sections from issue-body markdown and runs
// shape-level validation. The parser enforces a *closed* section contract:
// the body may contain only the canonical sections (CanonicalHeadings), each
// in its required shape, with no unknown headings and no stray content outside
// a recognized section body. Returns an error when the body is malformed:
//   - a heading that is not one of the canonical sections (validateBodyStructure);
//   - non-blank content outside any canonical section body — preamble before the
//     first heading, or prose under no recognized heading (validateBodyStructure);
//   - declaring both Acceptance Criteria and Checklist (mutually exclusive at
//     intake regardless of ticket-kind);
//   - a Checklist whose body is not a bulleted/numbered list;
//   - an Acceptance Criteria / External System Contract Criteria section whose
//     step bodies are not well-formed Gherkin syntax (see gherkin.go). It
//     validates only syntax, never the pinned vocabulary — that stays the
//     test-writers' concern.
//
// The whitelist is the UNION across all ticket kinds (exactly the canonical
// sections), never per-kind: PARSE_TICKET runs before GATE_TICKET_KIND, so the
// parser cannot know the kind. Per-kind required-section enforcement (story →
// AC, the five task subtypes that consume ${checklist} → Checklist, etc.) does
// NOT live here. It is enforced by the load-bearing-placeholder check in
// clauderun.go: a prompt that references ${acceptance-criteria} or ${checklist}
// with no value fails dispatch fast. That keeps the parser ticket-kind-agnostic
// so a single PARSE_TICKET service-task can run before GATE_TICKET_KIND.
//
// Parse is the only entry point that sees the raw body, so it is the only one
// that can enforce the whitelist + stray-content rule; the production intake
// path (actions.parseTicket) feeds the raw body here via Tracker.ReadBody.
// ParseSections (the section-map counterpart) runs the shape checks that need
// only the extracted sections (XOR, Checklist-is-a-list, Gherkin).
func Parse(body string) (*Result, error) {
	if err := validateBodyStructure(body); err != nil {
		return nil, err
	}
	sections := map[string]string{
		SectionDescription:                    ExtractSection(body, SectionDescription).Body,
		SectionAcceptanceCriteria:             ExtractSection(body, SectionAcceptanceCriteria).Body,
		SectionStepsToReproduce:               ExtractSection(body, SectionStepsToReproduce).Body,
		SectionChecklist:                      ExtractSection(body, SectionChecklist).Body,
		SectionExternalSystemContractCriteria: ExtractSection(body, SectionExternalSystemContractCriteria).Body,
	}
	return ParseSections(sections)
}

// ParseSections is the section-keyed counterpart to Parse. It takes the
// already-resolved sections (keyed by CanonicalHeadings) and runs the shape
// validation that needs only the extracted section bodies: AC-XOR-Checklist,
// Checklist-is-a-list, and Gherkin syntax for AC / ESCC. Missing keys, empty
// values, and absent headings are treated identically as "section not present"
// — the same as Parse's body-input path, where an empty extracted body
// collapses to Section.Found = false.
//
// It does NOT enforce the section whitelist or the no-stray-content rule: those
// need the raw body (an already-split section map has discarded any unknown
// heading or out-of-section content). Parse runs them before delegating here.
func ParseSections(sections map[string]string) (*Result, error) {
	section := func(name string) Section {
		body := strings.Trim(sections[name], "\n")
		return Section{Heading: name, Body: body, Found: body != ""}
	}
	checklistSec := section(SectionChecklist)
	checklist := ChecklistResult{Section: checklistSec}
	if checklistSec.Found {
		for line := range strings.SplitSeq(checklistSec.Body, "\n") {
			if it, ok := parseChecklistLine(line); ok {
				checklist.Items = append(checklist.Items, it)
			}
		}
	}
	esccSec := section(SectionExternalSystemContractCriteria)
	escc := ESCCResult{Section: esccSec, Systems: externalSystemNames(esccSec.Body)}
	r := &Result{
		Description:                    section(SectionDescription),
		AcceptanceCriteria:             section(SectionAcceptanceCriteria),
		StepsToReproduce:               section(SectionStepsToReproduce),
		Checklist:                      checklist,
		ExternalSystemContractCriteria: escc,
	}
	if r.AcceptanceCriteria.Found && r.Checklist.Found {
		return nil, fmt.Errorf("ticket body declares both Acceptance Criteria and Checklist; pick one matching the ticket-kind")
	}
	// The Checklist must be a bulleted/numbered list — prose under a Checklist
	// heading is malformed. This is a format gate only; item *parsing* into
	// ChecklistResult.Items stays checkbox-only (checklistLineRE), so a
	// plain-bullet list passes here but yields zero typed Items. No production
	// consumer branches on Items/CheckedCount (the raw body flows to the agent
	// via ${checklist}), so that is intentional, not a regression.
	if r.Checklist.Found {
		if err := validateChecklistIsList(r.Checklist.Body); err != nil {
			return nil, err
		}
	}
	// Syntax-validate the Gherkin step bodies (presence only is checked above;
	// these gate well-formedness so a typo'd keyword fails fast here rather than
	// deep in a run, in the test-writer agents). See gherkin.go.
	if r.AcceptanceCriteria.Found {
		if err := validateAcceptanceCriteriaGherkin(r.AcceptanceCriteria.Body); err != nil {
			return nil, err
		}
	}
	if r.ExternalSystemContractCriteria.Found {
		if err := validateESCCGherkin(r.ExternalSystemContractCriteria.Body); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// ExtractSection scans body for an H2-or-deeper markdown heading whose
// text matches name (case-insensitive, exact after dropping leading hashes
// and surrounding whitespace), and returns the section body — every line
// from the next line to (but not including) the next heading at the same
// or shallower depth, with surrounding blank lines trimmed.
//
// Found is true only when the heading is present AND its body is non-empty
// after trimming. An empty section is reported the same as a missing one
// because a downstream consumer cannot do anything with an empty body.
func ExtractSection(body, name string) Section {
	start, end, _ := sectionBounds(body, name)
	if start < 0 {
		return Section{Heading: name}
	}
	lines := strings.Split(body, "\n")
	body2 := strings.Trim(strings.Join(lines[start:end], "\n"), "\n")
	return Section{Heading: name, Body: body2, Found: body2 != ""}
}

// sectionBounds locates the first H2-or-deeper heading matching name
// (case-insensitively) and returns the line range [start, end) of its body.
// start is -1 when the heading is absent. The body runs until the next
// heading at the same or a shallower depth.
func sectionBounds(body, name string) (start, end, depth int) {
	lines := strings.Split(body, "\n")
	start = -1
	for i, line := range lines {
		d, text, ok := headingDepthAndText(line)
		if ok && d >= 2 && strings.EqualFold(text, name) {
			start, depth = i+1, d
			break
		}
	}
	if start < 0 {
		return -1, -1, 0
	}
	end = len(lines)
	for i := start; i < len(lines); i++ {
		if d, _, ok := headingDepthAndText(lines[i]); ok && d <= depth {
			end = i
			break
		}
	}
	return start, end, depth
}

// ReplaceSection returns body with the section named name holding content.
// An existing section keeps its heading line and gets its body replaced; a
// missing one is appended as a `## name` section at the end. Running it twice
// with the same content gives the same body, so a caller that writes the
// result back to the tracker stays idempotent across re-runs.
func ReplaceSection(body, name, content string) string {
	content = strings.Trim(content, "\n")
	start, end, _ := sectionBounds(body, name)
	if start < 0 {
		trimmed := strings.TrimRight(body, "\n")
		if trimmed == "" {
			return "## " + name + "\n\n" + content + "\n"
		}
		return trimmed + "\n\n## " + name + "\n\n" + content + "\n"
	}
	lines := strings.Split(body, "\n")
	var b strings.Builder
	b.WriteString(strings.Join(lines[:start], "\n"))
	b.WriteString("\n\n" + content + "\n")
	if end < len(lines) {
		b.WriteString("\n" + strings.Join(lines[end:], "\n"))
	}
	return b.String()
}

// HasSection reports whether body has the section named name, empty or not.
func HasSection(body, name string) bool {
	start, _, _ := sectionBounds(body, name)
	return start >= 0
}

// RemoveSection returns body without the section named name, its heading
// included; a body without it is returned as it is.
func RemoveSection(body, name string) string {
	start, end, _ := sectionBounds(body, name)
	if start < 0 {
		return body
	}
	lines := strings.Split(body, "\n")
	return strings.Join(append(lines[:start-1:start-1], lines[end:]...), "\n")
}

// ExtractChecklist extracts the Checklist section and pre-parses every
// `- [ ]` / `- [x]` line into a typed item. The embedded Section still
// carries the raw body so callers that only need the markdown (e.g. the
// prompt's ${checklist} substitution) are unaffected.
func ExtractChecklist(body string) ChecklistResult {
	sec := ExtractSection(body, SectionChecklist)
	res := ChecklistResult{Section: sec}
	if !sec.Found {
		return res
	}
	for line := range strings.SplitSeq(sec.Body, "\n") {
		if it, ok := parseChecklistLine(line); ok {
			res.Items = append(res.Items, it)
		}
	}
	return res
}

// ExtractESCC extracts the External System Contract Criteria section and
// pre-parses every `External System: <name>` line into Systems. The embedded
// Section carries the raw body verbatim so the contract-test writers receive
// the register bodies unaltered. The parser interprets only presence + the
// named systems — never the *meaning* of the Given/Then register bodies —
// though ParseSections does syntax-validate those bodies as Gherkin (gherkin.go).
func ExtractESCC(body string) ESCCResult {
	sec := ExtractSection(body, SectionExternalSystemContractCriteria)
	return ESCCResult{Section: sec, Systems: externalSystemNames(sec.Body)}
}

// externalSystemNamesRE matches an `External System: <name>` line (optional
// leading indent, case-insensitive label). The captured name is trimmed; the
// register bodies on surrounding lines are ignored — the parser stays dumb.
var externalSystemNamesRE = regexp.MustCompile(`(?i)^\s*External System:\s*(.+?)\s*$`)

// externalSystemNames returns the names declared by every `External System:`
// line in an ESCC body, in declaration order. Returns nil when the body
// declares none (an absent or register-only section).
func externalSystemNames(body string) []string {
	if body == "" {
		return nil
	}
	var names []string
	for line := range strings.SplitSeq(body, "\n") {
		if m := externalSystemNamesRE.FindStringSubmatch(line); m != nil {
			names = append(names, m[1])
		}
	}
	return names
}

// isCanonicalHeading reports whether text matches one of CanonicalHeadings,
// case-insensitively — the same comparison ExtractSection uses to locate a
// section, so the whitelist accepts exactly the set extraction recognizes.
func isCanonicalHeading(text string) bool {
	for _, h := range CanonicalHeadings {
		if strings.EqualFold(text, h) {
			return true
		}
	}
	return false
}

// blankHTMLComments returns body with every HTML comment span (`<!-- ... -->`,
// including multi-line and unterminated) replaced by spaces, preserving
// newlines so line numbers are unchanged. validateBodyStructure scans the
// result so a `## Heading`-looking line or stray prose *inside* a comment is
// neither whitelisted nor flagged as stray content.
func blankHTMLComments(body string) string {
	b := []byte(body)
	for i := 0; i < len(b); {
		if strings.HasPrefix(string(b[i:]), "<!--") {
			stop := len(b)
			if rel := strings.Index(string(b[i:]), "-->"); rel >= 0 {
				stop = i + rel + len("-->")
			}
			for j := i; j < stop; j++ {
				if b[j] != '\n' {
					b[j] = ' '
				}
			}
			i = stop
			continue
		}
		i++
	}
	return string(b)
}

// frontmatterRE matches a `---`-fenced YAML frontmatter block at the very top of
// the body (the markdown tracker writes type/subtype/blocked-by there).
var frontmatterRE = regexp.MustCompile(`(?s)\A---[ \t]*\r?\n.*?\r?\n---[ \t]*(\r?\n|\z)`)

// blankFrontmatter returns body with a leading frontmatter block replaced by
// blank lines (newlines preserved, so line numbers are unchanged). Frontmatter
// is tracker metadata, not ticket content, so it is not stray content.
func blankFrontmatter(body string) string {
	loc := frontmatterRE.FindStringIndex(body)
	if loc == nil {
		return body
	}
	return strings.Repeat("\n", strings.Count(body[:loc[1]], "\n")) + body[loc[1]:]
}

// validateBodyStructure enforces the closed-section contract on a raw ticket
// body: every H2-or-deeper heading must be one of CanonicalHeadings, and every
// non-blank line of content must sit inside a canonical section body. Tolerated
// outside a section: blank/whitespace-only lines, HTML comments (blanked
// above), and a depth-1 H1 line — the markdown-board ticket title the file
// backend prepends (the GitHub backend never emits an H1 in the issue body).
//
// It mirrors ExtractSection's depth model: a canonical heading at depth d owns
// every following line until the next heading at depth <= d, so a deeper
// subheading nested under a canonical section is part of that section's body,
// not a separate heading to whitelist.
func validateBodyStructure(body string) error {
	lines := strings.Split(blankHTMLComments(blankFrontmatter(body)), "\n")
	inSection, sectionDepth := false, 0
	for i, line := range lines {
		depth, text, isHeading := headingDepthAndText(line)
		// A nested subheading is part of the current section body (it falls
		// through to the inSection skip below).
		nested := inSection && depth > sectionDepth
		if isHeading && depth >= 2 && !nested {
			if err := requireCanonicalHeading(i, text); err != nil {
				return err
			}
			inSection, sectionDepth = true, depth
			continue
		}
		if inSection || isHeading { // section body, or a tolerated H1 title/divider
			continue
		}
		if err := strayContentError(i, line); err != nil {
			return err
		}
	}
	return nil
}

// requireCanonicalHeading errors when the heading text (at 0-based line i) is
// not one of CanonicalHeadings.
func requireCanonicalHeading(i int, text string) error {
	if isCanonicalHeading(text) {
		return nil
	}
	return fmt.Errorf("line %d: section %q is not an allowed heading; a ticket body may contain only: %s",
		i+1, text, strings.Join(CanonicalHeadings, ", "))
}

// strayContentError reports non-blank content outside any canonical section;
// blank / whitespace-only / blanked-comment lines are tolerated (nil).
func strayContentError(i int, line string) error {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	return fmt.Errorf("line %d: stray content %q sits outside any canonical section; "+
		"every line must be blank, an HTML comment, or inside one of: %s",
		i+1, strings.TrimSpace(line), strings.Join(CanonicalHeadings, ", "))
}

// checklistItemRE matches any markdown list item: a bullet (`-`, `*`, `+`) or
// an ordered marker (`1.`, `1)`), optional leading indent, with or without a
// `[ ]`/`[x]` checkbox. It is the *format* gate for validateChecklistIsList;
// item parsing into ChecklistResult.Items stays checkbox-only (checklistLineRE).
var checklistItemRE = regexp.MustCompile(`^\s*([-*+]|\d+[.)])\s+\S`)

// validateChecklistIsList asserts every non-blank line of a Checklist body is a
// list item, allowing indented continuation lines under an item (wrapped text
// or sub-bullets). Reports the first offending line (section-body-relative, the
// same convention the Gherkin checks use) so a Checklist holding prose fails.
func validateChecklistIsList(body string) error {
	sawItem := false
	for i, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if checklistItemRE.MatchString(line) {
			sawItem = true
			continue
		}
		if sawItem && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			continue // indented continuation under the preceding item
		}
		return fmt.Errorf("%s: line %d: %q is not a list item; the Checklist must be a bulleted or numbered list",
			SectionChecklist, i+1, strings.TrimSpace(line))
	}
	return nil
}

// checklistLineRE matches a markdown task-list line: optional indent, a
// list marker (`-`, `*`, or `+`), `[ ]` / `[x]` / `[X]`, and the text.
var checklistLineRE = regexp.MustCompile(`^\s*[-*+]\s+\[([ xX])\]\s*(.*)$`)

func parseChecklistLine(line string) (ChecklistItem, bool) {
	m := checklistLineRE.FindStringSubmatch(line)
	if m == nil {
		return ChecklistItem{}, false
	}
	return ChecklistItem{
		Text:    strings.TrimRight(m[2], " \t"),
		Checked: m[1] == "x" || m[1] == "X",
	}, true
}

// headingDepthAndText returns (depth, text, true) when line is a markdown
// heading (`#` followed optionally by more `#` then whitespace then text).
// Depth is the count of leading `#` characters; text is the trimmed
// remainder. Non-heading lines return ok=false.
func headingDepthAndText(line string) (int, string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	depth := 0
	for depth < len(trimmed) && trimmed[depth] == '#' {
		depth++
	}
	return depth, strings.TrimSpace(trimmed[depth:]), true
}
