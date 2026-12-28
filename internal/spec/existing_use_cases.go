package spec

import (
	"fmt"
	"html"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// ExistingUseCase is a use case that was there before kickoff: what has to stay
// as it is.
type ExistingUseCase struct {
	Title    string `yaml:"title"`
	Priority string `yaml:"priority,omitempty"`
	// Needs are the use cases it depends on, by number.
	Needs []string `yaml:"needs,omitempty"`
}

// ExistingUseCases is what a use case file from before kickoff holds.
type ExistingUseCases struct {
	// UseCases are those with a title, by number.
	UseCases map[string]ExistingUseCase
	// Unread are the numbers the file names without a title that can be read.
	Unread []string
	// Conflicts say which use cases have two titles, one sentence each.
	Conflicts []string
	// Notes say what of the file kickoff's own form can't keep, or what could not
	// be read, one sentence each.
	Notes []string
}

// ParseExistingUseCases reads the use cases of UseCaseDiagramFile, whoever wrote
// it: from tables, headings, lists, lines and diagrams, with the priorities and
// dependencies of its tables and sections.
func ParseExistingUseCases(content string) ExistingUseCases {
	lines := readLines(content)
	out := ExistingUseCases{UseCases: map[string]ExistingUseCase{}}
	best := bestTitles(lines, &out.Conflicts)
	for id, t := range best {
		out.UseCases[id] = ExistingUseCase{Title: t.title}
	}
	for _, id := range sortedUseCases(useCaseRef.FindAllString(content, -1)) {
		if _, ok := best[id]; !ok {
			out.Unread = append(out.Unread, id)
		}
	}
	note := func(format string, args ...any) {
		if text := fmt.Sprintf(format, args...); !slices.Contains(out.Notes, text) {
			out.Notes = append(out.Notes, text)
		}
	}
	setPriority := func(id, priority string, section bool) {
		u, ok := out.UseCases[id]
		if !ok || priority == "" {
			return
		}
		if u.Priority != "" && u.Priority != priority {
			note("%s has the priorities %q and %q; the one of its section counts.", id, u.Priority, priority)
			if !section {
				return
			}
		}
		u.Priority = priority
		out.UseCases[id] = u
	}
	setNeeds := func(id string, needs []string) {
		u, ok := out.UseCases[id]
		if !ok {
			return
		}
		u.Needs = sortedUseCases(slices.Concat(u.Needs, needs))
		out.UseCases[id] = u
	}
	for _, l := range lines {
		id, _ := l.rowUseCase()
		if id == "" {
			continue
		}
		for i := range min(len(l.header), len(l.cells)) {
			if isPriorityColumn(l.header[i]) {
				setPriority(id, noneIsEmpty(l.cells[i]), l.section == keptPriorities)
			} else if isNeedsColumn(l.header[i]) {
				needs, unread := readNeeds(l.cells[i])
				setNeeds(id, needs)
				if unread != "" {
					note("The dependency %q of %s can't be read, because it names no number of a use case.", unread, id)
				}
			}
		}
	}
	unreadTable := 0
	for _, l := range lines {
		if l.unreadRow() && l.table != unreadTable { // said once per table
			unreadTable = l.table
			want := "Priorities go in a table with the columns Use case, Title, Priority and Why."
			if l.section == keptDependencies {
				want = "Write a dependency as `UC-001 -->|\"why\"| UC-002` when UC-002 depends on UC-001."
			}
			note("The table with this row can't be read, so no check keeps it: %q. %s", strings.TrimSpace(l.text), want)
		}
		switch {
		case l.section == keptPriorities && l.header == nil && l.level == 0 && useCaseRef.MatchString(l.plain):
			note("This line of the priorities can't be read, so no check keeps it: %q. A priority goes in a table with the columns Use case, Title, Priority and Why.", l.plain)
		case l.section == keptDependencies && l.header == nil && l.level == 0 && useCaseRef.MatchString(l.text):
			for id, needs := range l.edges() {
				if id == "" {
					note("This line of the dependencies can't be read, so no check keeps it: %q. Write it as `UC-001 -->|\"why\"| UC-002` when UC-002 depends on UC-001.", strings.TrimSpace(l.text))
				} else {
					setNeeds(id, needs)
				}
			}
		}
	}
	if gone := lostColumns(lines); len(gone) > 0 {
		note("The list of kickoff has no place for these columns of your table, so they are not kept: \"%s\".", strings.Join(gone, "\", \""))
	}
	return out
}

// unreadRow reports whether l is a row about a use case, in the section of the
// priorities or the dependencies, that says none in a form that is read.
func (l fileLine) unreadRow() bool {
	column := map[keptSection]func(string) bool{keptPriorities: isPriorityColumn, keptDependencies: isNeedsColumn}[l.section]
	if column == nil || l.header == nil || !useCaseRef.MatchString(l.plain) {
		return false
	}
	id, _ := l.rowUseCase()
	return id == "" || !slices.ContainsFunc(l.header, column)
}

// ParseListedUseCases reads what a list of kickoff holds, of any quality: the use
// cases of its table, with the priorities and dependencies of their sections in
// the form of kickoff.
func ParseListedUseCases(content string) map[string]ExistingUseCase {
	lines := readLines(content)
	own := lines[:0:0]
	for _, l := range lines {
		if l.section == noSection && l.header != nil {
			own = append(own, l)
		}
	}
	out := map[string]ExistingUseCase{}
	for id, t := range bestTitles(own, nil) {
		out[id] = ExistingUseCase{Title: t.title}
	}
	for _, l := range lines {
		if m := depEdge.FindStringSubmatch(strings.TrimSpace(l.text)); m != nil && l.section == keptDependencies {
			if u, ok := out[m[3]]; ok {
				u.Needs = sortedUseCases(append(u.Needs, m[1]))
				out[m[3]] = u
			}
		}
		if id, _ := l.rowUseCase(); id != "" && l.section == keptPriorities {
			at := slices.IndexFunc(l.header, isPriorityColumn)
			if u, ok := out[id]; ok && at >= 0 && at < len(l.cells) {
				u.Priority = noneIsEmpty(l.cells[at])
				out[id] = u
			}
		}
	}
	return out
}

// The sections kickoff keeps below its diagrams.
type keptSection int

const (
	noSection keptSection = iota
	keptPriorities
	keptDependencies
	keptOther // what is after otherMarker
)

// otherMarker starts what a file from before kickoff held besides use cases.
// Everything after it stays word for word.
const otherMarker = "<!-- From your file before kickoff, kept as it was -->"

// fileLine is a line of a use case file, with what is around it.
type fileLine struct {
	text  string // as it is in the file
	plain string // without markup, and without the mark of a list
	cut   string // plain without the text after a title in bold or a link
	// level is that of a heading, 0 for any other line.
	level   int
	item    bool // of a list
	fence   string
	section keptSection
	// header and cells are of a table row; header is empty, and not nil, in a
	// table without one.
	header, cells []string
	// table is the number of the table, from 1.
	table int
}

var (
	anyHeading = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	listMark   = regexp.MustCompile(`^(?:>\s*)*(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?`)
	// useCaseLine is a number and its title: UC-001 Title, UC-001: Title.
	useCaseLine = regexp.MustCompile(`^(UC-\d+)(?:[ \t]*[:.)][ \t]+|[ \t]*:|[ \t]+(?:[-–—][ \t]+)?)(\S.*)$`)
	startsWith  = regexp.MustCompile(`^UC-\d+\b`)
	// Labels of a diagram: a node of the use case, or a label with its number.
	quotedNode   = regexp.MustCompile(`\b(UC-\d+)\s*[\[({>/\\]+"([^"]+)"`)
	quotedLabel  = regexp.MustCompile(`"\s*(UC-\d+[ \t:<][^"]+)"`)
	bareNode     = regexp.MustCompile(`\b(UC-\d+)\s*[\[({]+([^"\[\](){}|]+)[\])}]`)
	bareLabel    = regexp.MustCompile(`[\[({]\s*(UC-\d+[ \t:][^"\[\](){}|]+)[\])}]`)
	leadingSpans = []*regexp.Regexp{regexp.MustCompile(`^\*\*(.+?)\*\*(.*)$`), regexp.MustCompile(`^__(.+?)__(.*)$`), regexp.MustCompile(`^\[([^\]]+)\]\([^)]*\)(.*)$`)}
	afterTitle   = regexp.MustCompile(`^\s*[:–—]|^\s+-\s`)
	flowchart    = regexp.MustCompile(`^\s*(flowchart|graph)\b`)

	markupLink  = regexp.MustCompile(`!?\[((?:[^\[\]]|\[[^\[\]]*\])*)\](?:\([^)]*\)|\[[^\]]*\])`)
	markupRef   = regexp.MustCompile(`\[(UC-\d+)\]`)
	markupTag   = regexp.MustCompile(`(?i)</?(?:a|b|i|u|em|strong|code|span|br|sub|sup|small)(?:\s[^<>]*)?/?>`)
	markupItal  = regexp.MustCompile(`(^|\W)_([^_]+)_(\W|$)`)
	markupSlash = regexp.MustCompile(`\\([\\*_\[\]()#.|-])`)
)

// withoutMarkup is the text of a line as a reader sees it.
func withoutMarkup(text string) string {
	text = markupTag.ReplaceAllString(markupLink.ReplaceAllString(text, "$1"), " ")
	text = markupRef.ReplaceAllString(text, "$1")
	text = strings.NewReplacer("`", "", "**", "", "__", "", "~~", "").Replace(text)
	text = markupItal.ReplaceAllString(text, "$1$2$3")
	text = strings.NewReplacer("\\*", "*", "*", "").Replace(text)
	return plainName(html.UnescapeString(markupSlash.ReplaceAllString(text, "$1")))
}

func readLines(content string) []fileLine {
	var out []fileLine
	section, sectionLevel, fence, other, table := noSection, 0, "", false, 0
	var header []string
	for _, text := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		l := fileLine{text: text, plain: withoutMarkup(text)}
		if fence != "" {
			l.fence = fence
			if fenceEnd.MatchString(text) {
				fence = ""
			}
		} else if m := fenceStart.FindStringSubmatch(text); m != nil {
			if fence = strings.ToLower(m[2]); fence == "" {
				fence = "text"
			}
			l.fence = fence
		} else if strings.TrimSpace(text) == otherMarker {
			other, section = true, keptOther
		} else if m := anyHeading.FindStringSubmatch(text); m != nil {
			l.level, l.plain = len(m[1]), withoutMarkup(m[2])
			if kept := keptSectionOf(l.plain); kept != noSection {
				section, sectionLevel = kept, l.level
			} else if other {
				section = keptOther
			} else if section != noSection && l.level <= sectionLevel {
				section = noSection
			}
		} else if tableRow.MatchString(text) {
			l.cells = tableCells(text)
			for i, c := range l.cells {
				l.cells[i] = withoutMarkup(c)
			}
			if header == nil {
				table++
				header = []string{}
				if id, _ := l.rowUseCase(); id == "" {
					header = l.cells
				}
			}
			l.header, l.table = header, table
		} else if mark := listMark.FindString(strings.TrimSpace(text)); mark != "" {
			rest := strings.TrimPrefix(strings.TrimSpace(text), mark)
			l.item, l.plain = true, withoutMarkup(rest)
			l.cut = titleSpan(rest)
		} else {
			l.cut = titleSpan(strings.TrimSpace(text))
		}
		if l.header == nil {
			header = nil
		}
		l.section = section
		out = append(out, l)
	}
	return out
}

// titleSpan is the bold or linked start of a line that has more text after a
// separator, such as "**UC-001 Place Order**: every day"; "" for any other line.
func titleSpan(text string) string {
	for _, re := range leadingSpans {
		if m := re.FindStringSubmatch(text); m != nil && afterTitle.MatchString(m[2]) {
			if span := withoutMarkup(m[1]); useCaseLine.MatchString(span) {
				return span
			}
		}
	}
	return ""
}

func keptSectionOf(heading string) keptSection {
	switch {
	case strings.EqualFold("## "+heading, UseCasePrioritiesHeading):
		return keptPriorities
	case strings.EqualFold("## "+heading, UseCaseDependenciesHeading):
		return keptDependencies
	}
	return noSection
}

func isColumn(name string, names ...string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

func isTitleColumn(name string) bool    { return isColumn(name, "Title", "Name", "Use case") }
func isPriorityColumn(name string) bool { return isColumn(name, "Priority", "Prio") }
func isNeedsColumn(name string) bool {
	return isColumn(name, "Depends on", "Dependencies", "Dependency", "Needs", "Requires", "Prerequisites")
}

// noneIsEmpty is a cell, "" when it says that there is nothing.
func noneIsEmpty(cell string) string {
	if strings.Trim(cell, "-–— ") == "" || isColumn(cell, "none", "nothing", "n/a", "no") {
		return ""
	}
	return cell
}

// rowUseCase is the use case a table row is about, "" for none, and its title,
// "" when it can't be read.
func (l fileLine) rowUseCase() (id, title string) {
	for i, c := range l.cells {
		if i < len(l.header) && isNeedsColumn(l.header[i]) {
			continue
		}
		id := startsWith.FindString(c)
		if id == "" {
			continue
		}
		if c != id {
			_, title := titleIn(c)
			return id, title
		}
		if at := slices.IndexFunc(l.header, isTitleColumn); at >= 0 && at != i && at < len(l.cells) {
			return id, l.cells[at]
		}
		for at := i + 1; at < min(len(l.header), len(l.cells)); at++ {
			if isTitleColumn(l.header[at]) {
				return id, l.cells[at]
			}
		}
		return id, ""
	}
	return "", ""
}

// titleIn reads "UC-001 Place Order". A text that names another use case is no
// title.
func titleIn(text string) (id, title string) {
	m := useCaseLine.FindStringSubmatch(text)
	if m == nil || useCaseRef.MatchString(m[2]) {
		return "", ""
	}
	return m[1], plainName(m[2])
}

// foundTitle is a title and how sure its place is: the lowest rank counts.
type foundTitle struct {
	title string
	rank  int
}

// The places a title is read from.
const (
	inTable = iota
	inHeading
	inList
	inLine
	inDiagram
	inKept // in a section kickoff keeps
)

// titles are the use cases the line names with a title.
func (l fileLine) titles() (ids []string, found []foundTitle) {
	add := func(id, title string, rank int) {
		if title = plainName(title); id != "" && title != "" {
			if l.section != noSection {
				rank += inKept
			}
			ids, found = append(ids, id), append(found, foundTitle{title, rank})
		}
	}
	switch {
	case l.fence != "":
		if strings.HasPrefix(strings.TrimSpace(l.text), "%%") {
			return nil, nil
		}
		for _, re := range []*regexp.Regexp{quotedNode, bareNode} {
			for _, m := range re.FindAllStringSubmatch(l.text, -1) {
				label := withoutMarkup(m[2])
				if startsWith.FindString(label) == m[1] {
					_, label = titleIn(label)
				}
				add(m[1], label, inDiagram)
			}
		}
		for _, re := range []*regexp.Regexp{quotedLabel, bareLabel} {
			for _, m := range re.FindAllStringSubmatch(l.text, -1) {
				id, title := titleIn(withoutMarkup(m[1]))
				add(id, title, inDiagram)
			}
		}
	case l.header != nil:
		id, title := l.rowUseCase()
		add(id, title, inTable)
	case l.level > 0:
		id, title := titleIn(l.plain)
		add(id, title, inHeading)
	default:
		text, rank := l.plain, inLine
		if l.cut != "" {
			text = l.cut
		}
		if l.item {
			rank = inList
		}
		// A sentence or a row without its first bar is no title.
		if id, title := titleIn(text); !strings.HasSuffix(title, ".") && !strings.Contains(title, "|") {
			add(id, title, rank)
		}
	}
	return ids, found
}

// bestTitles is the title of each use case. conflicts gets the use cases with
// two different ones in places that are equally sure.
func bestTitles(lines []fileLine, conflicts *[]string) map[string]foundTitle {
	out := map[string]foundTitle{}
	second := map[string]string{}
	for _, l := range lines {
		ids, found := l.titles()
		for i, id := range ids {
			was, ok := out[id]
			switch t := found[i]; {
			case !ok || t.rank < was.rank:
				out[id] = t
				delete(second, id)
			case t.rank == was.rank && UsableTitle(t.title) != UsableTitle(was.title):
				second[id] = t.title
			}
		}
	}
	if conflicts != nil {
		for _, id := range slices.SortedFunc(maps.Keys(second), CompareUseCaseIDs) {
			*conflicts = append(*conflicts, fmt.Sprintf("%s has two titles, %q and %q.", id, out[id].title, second[id]))
		}
	}
	return out
}

var needsBetween = regexp.MustCompile(`(?i)[,;/+&]|\band\b`)

// readNeeds are the use cases a cell names; unread is the first part of it
// without any.
func readNeeds(cell string) (needs []string, unread string) {
	for _, part := range needsBetween.Split(cell, -1) {
		ids := useCaseRef.FindAllString(part, -1)
		if part = strings.TrimSpace(part); len(ids) == 0 && noneIsEmpty(part) != "" && unread == "" {
			unread = part
		}
		needs = append(needs, ids...)
	}
	return needs, unread
}

var (
	arrow      = regexp.MustCompile(`-->|==>|-\.->`)
	arrowText  = regexp.MustCompile(`\|[^|]*\||"[^"]*"|\[[^\]]*\]`)
	needsWords = regexp.MustCompile(`(?i)^(UC-\d+)\b.*?\b(?:depends on|needs|requires)\b(.*)$`)
)

// edges are the dependencies a line of their section has, by the use case that
// needs the others; "" as the use case stands for a line that can't be read.
func (l fileLine) edges() map[string][]string {
	text := strings.TrimSpace(l.text)
	unread := map[string][]string{"": nil}
	if l.fence == "" {
		m := needsWords.FindStringSubmatch(l.plain)
		if m == nil {
			return unread
		}
		needs := useCaseRef.FindAllString(m[2], -1)
		if len(needs) == 0 && noneIsEmpty(strings.Trim(m[2], ". ")) != "" || slices.Contains(needs, m[1]) {
			return unread
		}
		return map[string][]string{m[1]: needs}
	}
	if strings.HasPrefix(text, "%%") {
		return nil
	}
	if !arrow.MatchString(text) {
		if depNode.MatchString(text) || strings.HasPrefix(text, "UC-") && !strings.ContainsAny(text, "-<=.&") {
			return nil
		}
		if ids := useCaseRef.FindAllString(arrowText.ReplaceAllString(text, ""), -1); len(ids) < 2 {
			return nil // a node
		}
		return unread
	}
	parts := arrow.Split(arrowText.ReplaceAllString(text, ""), -1)
	out := map[string][]string{}
	for i, part := range parts {
		ids := useCaseRef.FindAllString(part, -1)
		if len(ids) != 1 || strings.Contains(part, "<") {
			return unread
		}
		if parts[i] = ids[0]; i > 0 {
			out[ids[0]] = append(out[ids[0]], parts[i-1])
		}
	}
	return out
}

// hasPlace reports whether the list of kickoff, or its sections, take the column.
func hasPlace(name string) bool {
	return isTitleColumn(name) || isPriorityColumn(name) || isNeedsColumn(name) ||
		isColumn(name, slices.Concat(useCaseColumns, []string{"", "#", "ID", "No", "No.", "Number"})...)
}

// listTables are the tables that become the list of kickoff: the first one with
// use cases, and any other of which no column is lost.
func listTables(lines []fileLine) (first int, all map[int]bool) {
	all = map[int]bool{}
	for _, l := range lines {
		if _, title := l.rowUseCase(); title == "" || l.section != noSection {
			continue
		}
		if first == 0 {
			first = l.table
		}
		if l.table == first || !slices.ContainsFunc(l.header, func(c string) bool { return !hasPlace(c) }) {
			all[l.table] = true
		}
	}
	return first, all
}

// lostColumns are the columns of the first use case table that have no place.
func lostColumns(lines []fileLine) []string {
	first, _ := listTables(lines)
	for _, l := range lines {
		if first > 0 && l.table == first {
			return slices.DeleteFunc(slices.Clone(l.header), hasPlace)
		}
	}
	return nil
}

// OtherContent is what a use case file holds besides its use cases, their
// priorities, their dependencies and their diagrams: its other sections and text.
func OtherContent(content string) string {
	lines := readLines(content)
	for i, l := range lines {
		if strings.TrimSpace(l.text) == otherMarker {
			_, _, other := splitKept(lines[i:])
			return other
		}
	}
	best := bestTitles(lines, nil)
	_, tables := listTables(lines)
	var out, block []string
	text := false // block has more than headings
	flush := func() {
		if text {
			out = append(out, strings.Trim(strings.Join(block, "\n"), "\n"))
		}
		block, text = nil, false
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if l.level == 1 || l.level == 2 {
			flush()
		}
		if l.section != noSection {
			continue
		}
		if l.fence != "" { // a whole block of code or a diagram
			end := i
			for end+1 < len(lines) && lines[end+1].fence != "" && !fenceEnd.MatchString(lines[end].text) {
				end++
			}
			if !isUseCaseDiagram(lines[i : end+1]) {
				for _, in := range lines[i : end+1] {
					block = append(block, in.text)
				}
				text = true
			}
			i = end
			continue
		}
		if l.level == 1 || tables[l.table] || strings.HasPrefix(l.text, drawnFrom) {
			continue
		}
		if ids, found := l.titles(); l.level == 0 && l.header == nil && l.cut == "" && len(ids) == 1 && best[ids[0]] == found[0] {
			continue // this line is where the use case itself is
		}
		block = append(block, l.text)
		text = text || l.level == 0 && strings.TrimSpace(l.text) != ""
	}
	flush()
	return strings.Join(out, "\n\n")
}

func isUseCaseDiagram(lines []fileLine) bool {
	at := slices.IndexFunc(lines[1:], func(l fileLine) bool { return strings.TrimSpace(l.text) != "" })
	return lines[0].fence == "mermaid" && at >= 0 && flowchart.MatchString(lines[1+at].text) &&
		slices.ContainsFunc(lines, func(l fileLine) bool { return useCaseRef.MatchString(l.text) })
}

// WithOtherContent is a use case file with other as its OtherContent.
func WithOtherContent(content, other string) string {
	rest, named, _ := splitKept(readLines(content))
	return strings.TrimSpace(strings.Join(rest, "\n")) + "\n" + joinKept(named, other)
}

// joinKept is what is below the diagrams, "" for nothing.
func joinKept(named, other string) string {
	out := ""
	if named != "" {
		out += "\n" + named + "\n"
	}
	if other != "" {
		out += "\n" + otherMarker + "\n\n" + other + "\n"
	}
	return out
}

// Changed says what differs in now from the use case as it was, "" when all of it
// was kept. A priority it had not, and a dependency found since, are no change.
func (u ExistingUseCase) Changed(now ExistingUseCase) string {
	var what []string
	if UsableTitle(u.Title) != UsableTitle(now.Title) {
		what = append(what, "its title \""+u.Title+"\" is now \""+now.Title+"\"")
	}
	if u.Priority != "" && u.Priority != now.Priority {
		if now.Priority == "" {
			what = append(what, "its priority "+u.Priority+" is gone")
		} else {
			what = append(what, "its priority "+u.Priority+" is now "+now.Priority)
		}
	}
	for _, id := range u.Needs {
		if !slices.Contains(now.Needs, id) {
			what = append(what, "its dependency on "+id+" is gone")
		}
	}
	return strings.Join(what, ", ")
}

// UsableTitle is the title without the characters the list can't have.
func UsableTitle(title string) string {
	return plainName(strings.Map(func(r rune) rune {
		if strings.ContainsRune(unusableInText, r) {
			return -1
		}
		return r
	}, title))
}

// splitKept takes the sections with the priorities and the dependencies out of a
// use case file, with their headings as kickoff writes them, and what is after
// otherMarker.
func splitKept(lines []fileLine) (rest []string, named, other string) {
	var inNamed, inOther []string
	for _, l := range lines {
		switch {
		case strings.TrimSpace(l.text) == otherMarker:
		case l.section == noSection:
			rest = append(rest, l.text)
		case l.section == keptOther:
			inOther = append(inOther, l.text)
		case l.level > 0 && keptSectionOf(l.plain) == keptPriorities:
			inNamed = append(inNamed, UseCasePrioritiesHeading)
		case l.level > 0 && keptSectionOf(l.plain) == keptDependencies:
			inNamed = append(inNamed, UseCaseDependenciesHeading)
		default:
			inNamed = append(inNamed, l.text)
		}
	}
	return rest, strings.TrimSpace(strings.Join(inNamed, "\n")), strings.Trim(strings.Join(inOther, "\n"), "\n")
}
