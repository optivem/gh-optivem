package kickoff

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// The description as answers to four questions. docs/product.md holds them as
// readable text, and ParseDescription reads them back. A description the user
// gave as one text, such as a transcript, has no answers.

// The questions, which are also the headings of docs/product.md; the product
// name is its title.
const (
	questionWhat  = "What is it, and what problem does it solve?"
	questionUsers = "Who uses it, and what do they want to achieve?"
	questionScope = "What is out of scope?"
)

// Description is what the user answered.
type Description struct {
	Name       string          `json:"name"`
	What       string          `json:"what"`
	Users      []DescribedUser `json:"users"`
	OutOfScope string          `json:"outOfScope"`
	// Why is the answer to questionWhy. In the text it is the end of What.
	Why string `json:"why,omitempty"`
}

// DescribedUser is a kind of user with an informal goal.
type DescribedUser struct {
	Name string `json:"name"`
	Goal string `json:"goal"`
}

// describedUser is the line of a user: "- **Customer**: finds a book". The
// second form is one the user wrote by hand.
var describedUser = []*regexp.Regexp{
	regexp.MustCompile(`^[-*+]\s+\*\*(.*?)\*\*:\s*(.*)$`),
	regexp.MustCompile(`^[-*+]\s+([^:*]*):?\s*(.*)$`),
}

// tidy puts each answer in the form ParseDescription returns, without the users
// that were left empty.
func (d Description) tidy() Description {
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	text := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	out := Description{Name: line(d.Name), What: text(d.What + "\n\n" + text(d.Why)), OutOfScope: text(d.OutOfScope)}
	for _, u := range d.Users {
		if u = (DescribedUser{line(u.Name), line(u.Goal)}); u != (DescribedUser{}) {
			out.Users = append(out.Users, u)
		}
	}
	return out
}

// Text is the content of docs/product.md for the answers, also when one is
// missing. It refuses an answer that could not be read back.
func (d Description) Text() (string, error) {
	d = d.tidy()
	var b strings.Builder
	b.WriteString(strings.TrimSpace("# "+d.Name) + "\n")
	section := func(heading, text string) error {
		fmt.Fprintf(&b, "\n## %s\n", heading)
		if text != "" {
			fmt.Fprintf(&b, "\n%s\n", text)
		}
		return usableText(heading, text)
	}
	users := make([]string, len(d.Users))
	for i, u := range d.Users {
		if err := usableUser(u.Name); err != nil {
			return "", err
		}
		users[i] = strings.TrimSpace(fmt.Sprintf("- **%s**: %s", u.Name, u.Goal))
	}
	if err := errors.Join(section(questionWhat, d.What), section(questionUsers, strings.Join(users, "\n"))); err != nil {
		return "", err
	}
	if d.OutOfScope != "" {
		if err := section(questionScope, d.OutOfScope); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// usableText refuses a line that is one of the headings of docs/product.md.
func usableText(question, text string) error {
	for _, line := range strings.Split(text, "\n") {
		if descriptionHeading(line) != "" {
			return fmt.Errorf("the answer to %q can't have the line %q, because it is a heading of %s", question, strings.TrimSpace(line), ProductFile)
		}
	}
	return nil
}

func usableUser(name string) error {
	if strings.Contains(name, "**") {
		return fmt.Errorf("the name of the user %q can't have \"**\" in it", name)
	}
	return nil
}

// descriptionHeading is the question whose heading line is, "" when it is none.
func descriptionHeading(line string) string {
	heading, ok := strings.CutPrefix(strings.TrimSpace(line), "## ")
	for _, q := range []string{questionWhat, questionUsers, questionScope} {
		if ok && strings.EqualFold(strings.TrimSpace(heading), q) {
			return q
		}
	}
	return ""
}

// ParseDescription reads the answers from the content of docs/product.md. It
// returns nil for a text without them, and for one with something that is no
// answer, which would be lost.
func ParseDescription(content string) *Description {
	var d Description
	texts := map[string][]string{}
	at, titled := "", false
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if q := descriptionHeading(line); q != "" {
			if texts[q] != nil {
				return nil
			}
			at, texts[q] = q, []string{}
			continue
		}
		text := strings.TrimSpace(line)
		switch {
		case at != "" && at != questionUsers:
			texts[at] = append(texts[at], line)
		case text == "":
		case at == questionUsers:
			u, ok := parseDescribedUser(text)
			if !ok {
				return nil
			}
			d.Users = append(d.Users, u)
		case !titled && (text == "#" || strings.HasPrefix(text, "# ")):
			d.Name, titled = text[1:], true
		default:
			return nil
		}
	}
	if at == "" {
		return nil
	}
	d.What, d.OutOfScope = strings.Join(texts[questionWhat], "\n"), strings.Join(texts[questionScope], "\n")
	d = d.tidy()
	return &d
}

func parseDescribedUser(text string) (DescribedUser, bool) {
	for _, form := range describedUser {
		if m := form.FindStringSubmatch(text); m != nil {
			return DescribedUser{m[1], m[2]}, true
		}
	}
	return DescribedUser{}, false
}

// complete names the required answers that are missing.
func (d Description) complete() error {
	var missing []string
	if d.Name == "" {
		missing = append(missing, "the product name")
	}
	if d.What == "" {
		missing = append(missing, fmt.Sprintf("the answer to %q", questionWhat))
	}
	if len(d.Users) == 0 {
		missing = append(missing, fmt.Sprintf("a user, for %q", questionUsers))
	}
	for _, u := range d.Users {
		if u.Name == "" {
			missing = append(missing, fmt.Sprintf("the name of the user who wants this: %q", u.Goal))
		}
		if u.Goal == "" {
			missing = append(missing, fmt.Sprintf("what the user %q wants to achieve", u.Name))
		}
	}
	if len(missing) > 0 {
		return errors.New("missing in the product description: " + strings.Join(missing, "; "))
	}
	return nil
}

// productName is the name in docs/product.md, "" when it has none.
func productName(l Layout) (string, error) {
	text, there, err := readDescription(l)
	if err != nil || !there {
		return "", err
	}
	if d := ParseDescription(text); d != nil {
		return d.Name, nil
	}
	return "", nil
}

// PromptDescription asks the questions of the description one by one. name is
// the product name an empty answer stands for. A required answer that is
// missing is asked for again.
func PromptDescription(in *bufio.Reader, w io.Writer, name string) (string, error) {
	p := prompter{in: in, w: w}
	var d Description
	fmt.Fprintln(w, "Describe your product in a few short answers.")
	label := "\nProduct name: "
	if name != "" {
		label = fmt.Sprintf("\nProduct name (Enter for %q): ", name)
	}
	d.Name = p.until(func() (string, error) {
		if answer := strings.TrimSpace(p.line(label)); answer != "" {
			return answer, nil
		}
		return name, required(name)
	})
	d.What = p.until(func() (string, error) {
		answer := p.text("\n" + questionWhat + " (finish with an empty line)\n")
		return answer, errors.Join(required(answer), usableText(questionWhat, answer))
	})
	fmt.Fprintf(w, "\n%s\nName each kind of user with an informal goal, not with use cases. Finish with an empty name.\n", questionUsers)
	for !p.ended {
		user := p.until(func() (string, error) {
			answer := strings.TrimSpace(p.line(fmt.Sprintf("  User %d: ", len(d.Users)+1)))
			if len(d.Users) > 0 {
				return answer, usableUser(answer)
			}
			return answer, errors.Join(required(answer), usableUser(answer))
		})
		if user == "" {
			break
		}
		goal := p.until(func() (string, error) {
			answer := strings.TrimSpace(p.line("  What do they want to achieve? "))
			return answer, required(answer)
		})
		d.Users = append(d.Users, DescribedUser{user, goal})
	}
	d.OutOfScope = p.until(func() (string, error) {
		answer := p.text("\n" + questionScope + " (optional; finish with an empty line)\n")
		return answer, usableText(questionScope, answer)
	})
	if p.err != nil {
		return "", fmt.Errorf("read description: %w", p.err)
	}
	return d.Text()
}

func required(answer string) error {
	if answer == "" {
		return errors.New("this answer is required")
	}
	return nil
}

// prompter asks on a terminal. After the end of the input every answer is
// empty.
type prompter struct {
	in    *bufio.Reader
	w     io.Writer
	ended bool
	err   error
}

// until asks until the answer can be used, or the input ended.
func (p *prompter) until(ask func() (string, error)) string {
	for {
		answer, err := ask()
		if err == nil || p.ended {
			return answer
		}
		fmt.Fprintf(p.w, "Please answer again: %v.\n", err)
	}
}

func (p *prompter) line(label string) string {
	if p.ended {
		return ""
	}
	fmt.Fprint(p.w, label)
	text, err := p.in.ReadString('\n')
	if err != nil {
		p.ended = true
		if !errors.Is(err, io.EOF) {
			p.err = err
		}
	}
	return strings.TrimRight(text, "\r\n")
}

// text reads lines until an empty one.
func (p *prompter) text(label string) string {
	var lines []string
	for {
		line := p.line(label)
		if strings.TrimSpace(line) == "" {
			return strings.TrimSpace(strings.Join(lines, "\n"))
		}
		lines, label = append(lines, line), ""
	}
}
