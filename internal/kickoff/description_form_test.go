package kickoff

import (
	"bufio"
	"bytes"
	"reflect"
	"strings"
	"testing"
)

var bookshop = Description{Name: "Page Turner", What: "An online shop for books.\n\nOrders come in by phone today.",
	Users: []DescribedUser{{"Customer", "finds a book: and gets it"}, {"Shop Owner", "spends less time on orders"}}, OutOfScope: "- payments"}

const bookshopText = `# Page Turner

## What is it, and what problem does it solve?

An online shop for books.

Orders come in by phone today.

## Who uses it, and what do they want to achieve?

- **Customer**: finds a book: and gets it
- **Shop Owner**: spends less time on orders

## What is out of scope?

- payments
`

func TestDescriptionIsReadableTextThatIsReadBack(t *testing.T) {
	text, err := bookshop.Text()
	if err != nil || text != bookshopText {
		t.Fatalf("text (%v):\n%s", err, text)
	}
	if got := ParseDescription(strings.ReplaceAll(text, "\n", "\r\n")); got == nil || !reflect.DeepEqual(*got, bookshop) {
		t.Errorf("read back: %+v", got)
	}
	byHand := ParseDescription("# Shop\n## What is it, and what problem does it solve?\nBooks.\n## Who uses it, and what do they want to achieve?\n* Customer: buys\n")
	if want := (Description{Name: "Shop", What: "Books.", Users: []DescribedUser{{"Customer", "buys"}}}); byHand == nil || !reflect.DeepEqual(*byHand, want) {
		t.Errorf("edited by hand: %+v", byHand)
	}
	for name, text := range map[string]string{
		"a text":                 goodDescription,
		"another title":          "# Notes\n\n" + goodDescription,
		"text before":            goodDescription + "\n" + bookshopText,
		"text between the users": strings.Replace(bookshopText, "- **Shop", "And also:\n- **Shop", 1),
		"a heading twice":        bookshopText + "\n## What is out of scope?\n",
	} {
		if got := ParseDescription(text); got != nil {
			t.Errorf("%s: want one text, got %+v", name, got)
		}
	}
}

func TestDescriptionNamesTheMissingAnswers(t *testing.T) {
	change := func(f func(d *Description)) Description {
		d := bookshop
		d.Users = append([]DescribedUser(nil), bookshop.Users...)
		f(&d)
		return d
	}
	for want, d := range map[string]Description{
		"the product name": change(func(d *Description) { d.Name = " " }),
		`the answer to "What is it, and what problem does it solve?"`:           change(func(d *Description) { d.What = "\n" }),
		`a user, for "Who uses it, and what do they want to achieve?"`:          change(func(d *Description) { d.Users = []DescribedUser{{}} }),
		`the name of the user who wants this: "finds a book: and gets it"`:      change(func(d *Description) { d.Users[0].Name = "" }),
		`what the user "Shop Owner" wants to achieve`:                           change(func(d *Description) { d.Users[1].Goal = "" }),
		`the product name; the answer to "What is it, and what problem does it`: {},
	} {
		text, err := d.Text()
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateDescription(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q named, got %v", want, err)
		}
	}
	optional := change(func(d *Description) { d.OutOfScope = "" })
	if text, err := optional.Text(); err != nil || strings.Contains(text, "scope") || ValidateDescription(text) != nil {
		t.Errorf("what is out of scope is optional (%v, %v):\n%s", err, ValidateDescription(text), text)
	}
	for want, d := range map[string]Description{
		"is a heading": change(func(d *Description) { d.What = "x\n## what is out of scope?" }),
		`"A**B"`:       change(func(d *Description) { d.Users[0].Name = "A**B" }),
	} {
		if _, err := d.Text(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("an answer that can't be read back: %v, want %q", err, want)
		}
	}
}

// The terminal asks the same, and asks again for a required answer.
func TestPromptDescriptionAsksTheQuestions(t *testing.T) {
	var out bytes.Buffer
	ask := func(answers string) (string, error) {
		out.Reset()
		return PromptDescription(bufio.NewReader(strings.NewReader(answers)), &out, "Page Turner")
	}
	text, err := ask("\n\nAn online shop for books.\n \n\nCustomer\n\nfinds a book: and gets it\nShop Owner\nspends less time on orders\n\n- payments\n\n")
	want := strings.Replace(bookshopText, "\n\nOrders come in by phone today.", "", 1)
	if err != nil || text != want {
		t.Errorf("answers (%v):\n%s", err, text)
	}
	for _, q := range []string{`Product name (Enter for "Page Turner")`, questionWhat, questionUsers, questionScope, "not with use cases"} {
		if !strings.Contains(out.String(), q) {
			t.Errorf("not asked: %q", q)
		}
	}
	if got := strings.Count(out.String(), "Please answer again: this answer is required."); got != 3 { // what, the first user, its goal
		t.Errorf("asked again %d times:\n%s", got, out.String())
	}
	text, err = ask("Bookworm\nBooks.\n\nReader\nreads")
	if err != nil || !strings.HasPrefix(text, "# Bookworm\n") || ValidateDescription(text) != nil {
		t.Errorf("another name, and the end of the input (%v):\n%s", err, text)
	}
	if text, err = ask("Bookworm\n"); err != nil || ValidateDescription(text) == nil {
		t.Errorf("an input that ends too early (%v):\n%s", err, text)
	}
}

func TestADescriptionThatLostAnAnswerIsNotApproved(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	write(t, root, ProductFile, bookshopText)
	o.Stdin = &lineReader{lines: []string{"y\n", "\n"}, before: func(i int) {
		if i == 0 {
			write(t, root, ProductFile, strings.Replace(bookshopText, "# Page Turner", "#", 1))
		}
	}}
	run(t, o)
	if !strings.Contains(out.String(), "can't be approved: missing in the product description: the product name.") || strings.Contains(gitRun(t, root, "log", "--format=%s"), "approve description") {
		t.Errorf("approved without the name:\n%s", out.String())
	}
	if err := CaptureDescription(o.Layout, DescriptionInput{Text: goodDescription}); err == nil || !strings.Contains(err.Error(), "the product name") {
		t.Errorf("the next run has to name it too: %v", err)
	}
}

// The box in the middle of the system context has the name of the product.
func TestTheSystemContextNamesTheProduct(t *testing.T) {
	root := t.TempDir()
	l := Layout{Root: root}
	draw := func(product string) (string, string) {
		t.Helper()
		write(t, root, ProductFile, product)
		note, err := Redraw(l, PhaseContext)
		if err != nil {
			t.Fatal(err)
		}
		return fileOf(t, root, l.ContextFile()), note
	}
	write(t, root, l.ContextFile(), shopLists)
	if got, _ := draw(bookshopText); !strings.Contains(got, `  system[["Page Turner"]]`) {
		t.Errorf("the name:\n%s", got)
	}
	got, note := draw(strings.Replace(bookshopText, "Page Turner", `The "Turner"`, 1))
	if !strings.Contains(got, `  system[["The 'Turner'"]]`) || note != "" {
		t.Errorf("another name (note %q):\n%s", note, got)
	}
	if got, _ = draw(goodDescription); !strings.Contains(got, `  system[["The system"]]`) {
		t.Errorf("a description without a name:\n%s", got)
	}
}

// The agent starts from the users of the description, and lists only systems the
// product is connected to.
func TestSystemContextWriterPrompt(t *testing.T) {
	prompt, _, err := RenderAgent(AgentContextWriter, agentVars(Layout{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## " + questionUsers, "start from them", "every user you added or left out", "with the reason", "the product itself exchanges data with", "people use by hand", "only links to"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt does not have %q", want)
		}
	}
}
