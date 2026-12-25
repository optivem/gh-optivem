package kickoff

import (
	"archive/zip"
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// zipOf writes a zip with the given entries, in name=content pairs.
func zipOf(t *testing.T, edit func(*zip.FileHeader), pairs ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mine.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for i := 0; i < len(pairs); i += 2 {
		h := &zip.FileHeader{Name: pairs[i], Method: zip.Deflate}
		if edit != nil {
			edit(h)
		}
		e, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		e.Write([]byte(pairs[i+1]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return p
}

// treeOf lists the files under docs, with their content.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	files, err := walkFiles(filepath.Join(root, "docs"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		rel, _ := filepath.Rel(root, f)
		out[filepath.ToSlash(rel)] = string(data)
	}
	return out
}

func names(tree map[string]string, prefix string) string {
	var out []string
	for f := range tree {
		if rest, ok := strings.CutPrefix(f, prefix); ok {
			out = append(out, rest)
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func TestCaptureMockups_Zip(t *testing.T) {
	for name, tc := range map[string]struct{ zip, want string }{
		"flat":               {zipOf(t, nil, "index.html", "a", "img/x.png", "b"), "img/x.png index.html"},
		"one top folder":     {zipOf(t, nil, "Shop/", "", "Shop/index.html", "a", "Shop/img/x.png", "b"), "img/x.png index.html"},
		"system files":       {zipOf(t, nil, "Shop/index.html", "a", "__MACOSX/Shop/._index.html", "x", "Shop/.DS_Store", "x"), "index.html"},
		"windows separators": {zipOf(t, nil, `Shop\index.html`, "a"), "index.html"},
		"two folders":        {zipOf(t, nil, "a/1.html", "a", "b/2.html", "b"), "a/1.html b/2.html"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for i := 0; i < 2; i++ { // the second time it is already captured
				if err := CaptureMockups(Layout{Root: root}, tc.zip); err != nil {
					t.Fatal(err)
				}
			}
			tree := treeOf(t, root)
			if got := names(tree, PrototypeDir+"/"); got != tc.want || len(tree) != len(strings.Fields(tc.want)) {
				t.Errorf("files %q in %v, want %q", got, tree, tc.want)
			}
		})
	}
}

func TestStartOver_RefusedPrototypeChangeNothing(t *testing.T) {
	oldBytes, oldFiles := maxZipBytes, maxZipFiles
	maxZipBytes, maxZipFiles = 1000, 5
	t.Cleanup(func() { maxZipBytes, maxZipFiles = oldBytes, oldFiles })

	notZip := filepath.Join(t.TempDir(), "broken.zip")
	os.WriteFile(notZip, []byte("not a zip"), 0o644)
	// The content no longer matches its checksum.
	damaged := zipOf(t, func(h *zip.FileHeader) { h.Method = zip.Store }, "index.html", "hello prototype")
	data, _ := os.ReadFile(damaged)
	os.WriteFile(damaged, bytes.Replace(data, []byte("hello"), []byte("jello"), 1), 0o644)
	// The headers claim one byte, the content is far more.
	lying := zipOf(t, nil, "index.html", strings.Repeat("a", 5000))
	data, _ = os.ReadFile(lying)
	os.WriteFile(lying, bytes.ReplaceAll(data, []byte{0x88, 0x13, 0, 0}, []byte{1, 0, 0, 0}), 0o644)

	for name, tc := range map[string]struct{ src, want string }{
		"missing folder": {filepath.Join(t.TempDir(), "nope"), "nope"},
		"not a zip":      {notZip, "damaged"},
		"bad checksum":   {damaged, "checksum"},
		"password":       {zipOf(t, func(h *zip.FileHeader) { h.Flags |= 1 }, "index.html", "x"), "password"},
		"too large":      {zipOf(t, nil, "index.html", strings.Repeat("a", 5000)), "too large"},
		"lying headers":  {lying, "mine.zip"},
		"too many files": {zipOf(t, nil, "1.html", "", "2.html", "", "3.html", "", "4.html", "", "5.html", "", "6.html", ""), "too large"},
		"no prototype":   {zipOf(t, nil, "notes.txt", "x"), "no image"},
		"outside":        {zipOf(t, nil, "index.html", "x", "../evil.html", "x"), "outside"},
		"outside, back":  {zipOf(t, nil, "index.html", "x", `a\..\..\evil.html`, "x"), "outside"},
		"absolute":       {zipOf(t, nil, "/evil.html", "x"), "outside"},
		"drive":          {zipOf(t, nil, "C:/evil.html", "x"), "outside"},
		"link":           {zipOf(t, func(h *zip.FileHeader) { h.SetMode(os.ModeSymlink | 0o777) }, "index.html", "/etc"), "link"},
		"same name":      {zipOf(t, nil, "index.html", "x", "index.html", "y"), "index.html"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newStartOver(t, &out)
			before := treeOf(t, root)
			o.Mockups, o.Yes = tc.src, true
			err := Run(context.Background(), o)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was deleted") {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if got := treeOf(t, root); !maps.Equal(got, before) || len(fa.ran) != 0 {
				t.Errorf("something changed: %v, agents %v", got, fa.ran)
			}
			if prog := mustLoadProgress(t, o.Layout); len(prog.Approvals) != 3 {
				t.Errorf("approvals dropped: %v", prog.Approvals)
			}
		})
	}
}

// newStartOver is a flow where every step was approved and committed on
// generated prototype, plus one prototype never committed, started with
// --redo prototype --from-scratch.
func newStartOver(t *testing.T, out *bytes.Buffer) (Options, *fakeAgents, string) {
	t.Helper()
	o, fa, root := newCommitFlow(t, out, "")
	write(t, root, ProductFile, goodDescription)
	write(t, root, PrototypeDir+"/index.html", "old")
	write(t, root, PrototypeDir+"/list.html", "old list")
	write(t, root, Layout{}.DiagramFile(), "old diagram")
	write(t, root, "docs/use-cases/UC-001-book.md", narrative)
	write(t, root, "docs/use-cases/UC-002-old.md", "old use case")
	prog := approved(t, o.Layout, PhasePrototype, PhaseDiagram)
	if err := prog.ApproveUseCase(o.Layout, "UC-001", "docs/use-cases/UC-001-book.md", "tester", o.Now()); err != nil {
		t.Fatal(err)
	}
	prog.PrototypeGenerated = true
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", "docs", ProgressFile)
	gitRun(t, root, "commit", "-q", "-m", "kickoff", "--", "docs", ProgressFile)
	write(t, root, PrototypeDir+"/list.html", "changed list")
	write(t, root, PrototypeDir+"/own.png", "mine")
	if err := prog.Approve(o.Layout, PhasePrototype, "tester", o.Now()); err != nil {
		t.Fatal(err)
	}
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	o.Interactive, o.Redo, o.FromScratch = false, PhasePrototype, true
	return o, fa, root
}

// attended answers the yes/no questions in order and types lines at the rest.
func attended(o Options, out *bytes.Buffer, typed string, yesNo ...bool) Options {
	o.Interactive = true
	o.Stdin = strings.NewReader(typed)
	o.Confirm = func(prompt string) (bool, error) {
		out.WriteString(prompt + "\n")
		answer := yesNo[0]
		yesNo = yesNo[1:]
		return answer, nil
	}
	return o
}

func TestStartOver_GeneratesAgainAndRunsTheLaterAgents(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newStartOver(t, &out)
	write(t, root, useCaseDrafts("UC-001")+"/001-book.md", "a draft")
	seen := map[string]map[string]string{}
	var prototypeAtStart string
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		if name == AgentPrototyper {
			prototypeAtStart = names(treeOf(t, root), PrototypeDir+"/")
		}
		seen[name] = vars
		return fa.Run(context.Background(), name, vars)
	})
	// Delete: yes; own mockups: no. Then approve the prototype and the diagram.
	o = attended(o, &out, "y\ny\n", true, false)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fa.ran, ","); got != AgentPrototyper+","+AgentDiagramWriter {
		t.Fatalf("agents %s", got)
	}
	if prototypeAtStart != "" || seen[AgentPrototyper]["prototype-dir"] != "(none)" {
		t.Errorf("the prototype agent saw the old prototype: %q, %v", prototypeAtStart, seen[AgentPrototyper])
	}
	if !strings.Contains(seen[AgentDiagramWriter]["feedback"], "came from the old prototype") {
		t.Errorf("the diagram agent is not told that its input changed: %v", seen[AgentDiagramWriter])
	}
	for _, want := range []string{
		"  docs/prototype/index.html\n",
		"docs/prototype/own.png (never committed to git",
		"docs/prototype/list.html (has changes not committed",
		"Delete these files (3, of which 2 can't",
		"Check that they still fit the diagram: docs/use-cases/UC-001-book.md, docs/use-cases/UC-002-old.md",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	prog := mustLoadProgress(t, o.Layout)
	// What was written of the use cases is as it was: approved or not.
	if len(prog.Outdated) != 0 || len(prog.Approvals) != 3 || prog.UseCases["UC-001"].By != "tester" || !slices.Equal(prog.OldPrototype, []string{"UC-002"}) {
		t.Errorf("progress %+v", prog)
	}
	assertFiles(t, root, map[string]string{
		"docs/use-cases/UC-001-book.md":          narrative,
		"docs/use-cases/UC-002-old.md":           "old use case",
		useCaseDrafts("UC-001") + "/001-book.md": "a draft",
	})
	if got := names(treeOf(t, root), "docs/.prototype"); got != "" {
		t.Errorf("left behind: %s", got)
	}
}

func TestStartOver_LaterAgentsStillRunInALaterRun(t *testing.T) {
	var out bytes.Buffer
	o, fa, _ := newStartOver(t, &out)
	o.Yes = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	st, err := Detect(o.Layout, mustLoadProgress(t, o.Layout))
	if err != nil || !strings.Contains(st.Describe(), "[ ] use-case-diagram (made from an earlier prototype") {
		t.Errorf("status (err %v):\n%s", err, st.Describe())
	}
	o.Redo, o.FromScratch, o.Yes, o.Approve = "", false, false, true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fa.ran, ","); got != AgentPrototyper+","+AgentDiagramWriter {
		t.Fatalf("agents %s", got)
	}
}

func TestStartOver_SwitchesToOwnMockups(t *testing.T) {
	own := zipOf(t, nil, "Shop/home.png", "img")
	t.Run("question", func(t *testing.T) {
		var out bytes.Buffer
		o, fa, root := newStartOver(t, &out)
		// A wrong path is asked again; quotes come from dragging the file in.
		o = attended(o, &out, "nope\n\""+own+"\"\n\n", true, true, true)
		if err := Run(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		if got := names(treeOf(t, root), PrototypeDir+"/"); got != "home.png" || strings.Join(fa.ran, ",") != AgentRecognizer {
			t.Fatalf("prototype %q, agents %v", got, fa.ran)
		}
		for _, want := range []string{"can't be used", "Review the prototype in docs/prototype/.", "What do you think of the prototype?"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("output lacks %q:\n%s", want, out.String())
			}
		}
	})
	t.Run("flags, build on them", func(t *testing.T) {
		var out bytes.Buffer
		o, fa, _ := newStartOver(t, &out)
		o.Mockups, o.Yes = own, true
		if err := Run(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(fa.ran, ","); got != AgentPrototyper {
			t.Fatalf("agents %s", got)
		}
	})
}

func TestStartOver_NothingChangesWithoutAYes(t *testing.T) {
	for name, run := range map[string]func(o Options, out *bytes.Buffer) (Options, string){
		"answered no":     func(o Options, out *bytes.Buffer) (Options, string) { return attended(o, out, "", false), "" },
		"stopped at path": func(o Options, out *bytes.Buffer) (Options, string) { return attended(o, out, "\n", true, true), "" },
		"no terminal":     func(o Options, _ *bytes.Buffer) (Options, string) { return o, "--yes" },
		"another step": func(o Options, _ *bytes.Buffer) (Options, string) {
			o.Redo = PhaseDiagram
			return o, "--redo prototype"
		},
		"without redo":     func(o Options, _ *bytes.Buffer) (Options, string) { o.Redo = ""; return o, "--redo prototype" },
		"as is, no folder": func(o Options, _ *bytes.Buffer) (Options, string) { o.MockupsAsIs = true; return o, "--mockups" },
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newStartOver(t, &out)
			before, status := treeOf(t, root), gitRun(t, root, "status", "--porcelain")
			o, want := run(o, &out)
			err := Run(context.Background(), o)
			if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
				t.Fatalf("error %v, want %q", err, want)
			}
			if got := treeOf(t, root); !maps.Equal(got, before) || gitRun(t, root, "status", "--porcelain") != status || len(fa.ran) != 0 {
				t.Errorf("something changed: %v, agents %v", got, fa.ran)
			}
		})
	}
}

func TestStartOver_RefusesALinkedPrototypeFolder(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newStartOver(t, &out)
	elsewhere := t.TempDir()
	write(t, elsewhere, "keep.html", "x")
	if err := os.RemoveAll(filepath.Join(root, PrototypeDir)); err != nil {
		t.Fatal(err)
	}
	linkDir(t, elsewhere, filepath.Join(root, PrototypeDir))
	o.Yes = true
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("got %v", err)
	}
}

func TestMockupStep_AsksAboutOwnMockups(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "home.png", "img")
	for name, tc := range map[string]struct {
		yesNo  []bool
		typed  string
		agents string
	}{
		"none":     {[]bool{false}, "y\n\n", AgentContextWriter + "," + AgentPrototyper},
		"as is":    {[]bool{true, true}, folder + "\ny\n\n", AgentContextWriter + "," + AgentRecognizer},
		"build on": {[]bool{true, false}, folder + "\ny\n\n", AgentContextWriter + "," + AgentPrototyper},
		"stop":     {[]bool{true}, "\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newCommitFlow(t, &out, "")
			withoutContext(t, root)
			write(t, root, ProductFile, goodDescription)
			o = attended(o, &out, "y\n"+tc.typed, tc.yesNo...)
			if err := Run(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(fa.ran, ","); got != tc.agents {
				t.Errorf("agents %q, want %q", got, tc.agents)
			}
			if name != "stop" && !strings.Contains(out.String(), "What do you think of the prototype?") {
				t.Errorf("no approval question:\n%s", out.String())
			}
		})
	}
}

func TestMockupsAsIs_WithoutATerminal(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "")
	o.Interactive = false
	o.Description = DescriptionInput{Text: goodDescription}
	o.Mockups, o.MockupsAsIs = zipOf(t, nil, "index.html", "mine"), true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := treeOf(t, root)[PrototypeDir+"/index.html"]; got != "mine" || strings.Join(fa.ran, ",") != AgentRecognizer {
		t.Fatalf("prototype %q, agents %v", got, fa.ran)
	}
}

// linkDir links a folder, with a junction where Windows allows no symlink.
func linkDir(t *testing.T, target, link string) {
	t.Helper()
	if os.Symlink(target, link) == nil {
		return
	}
	if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, target).Run() != nil {
		t.Skip("no links here")
	}
}

func TestCaptureMockups_RefusesAFolderWithALink(t *testing.T) {
	root, src, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, src, "home.png", "img")
	write(t, elsewhere, "more.png", "img")
	linkDir(t, elsewhere, filepath.Join(src, "linked"))
	err := CaptureMockups(Layout{Root: root}, src)
	if err == nil || !strings.Contains(err.Error(), `"linked"`) {
		t.Fatalf("got %v", err)
	}
	if got := treeOf(t, root); len(got) != 0 {
		t.Errorf("something was copied: %v", got)
	}
}

// Prototype put where there were none make the steps after them outdated too:
// here the user emptied docs/prototype by hand.
func TestPrototypePlacedByHandOrFlag_MarkLaterStepsOutdated(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "home.png", "img")
	for name, asked := range map[string]bool{"question": true, "flag": false} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newStartOver(t, &out)
			o.Redo, o.FromScratch = "", false
			if err := os.RemoveAll(filepath.Join(root, PrototypeDir)); err != nil {
				t.Fatal(err)
			}
			prog := mustLoadProgress(t, o.Layout)
			if asked { // the question comes before the system context is made
				if err := os.Remove(o.Layout.Abs(o.Layout.ContextFile())); err != nil {
					t.Fatal(err)
				}
				prog.Invalidate(PhaseContext)
				prog.PrototypeGenerated = false
				o = attended(o, &out, folder+"\ny\n\n", true, true)
			} else {
				o.Mockups, o.MockupsAsIs = folder, true
			}
			if err := prog.Save(o.Layout); err != nil {
				t.Fatal(err)
			}
			if err := Run(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			prog = mustLoadProgress(t, o.Layout)
			if !slices.Equal(prog.Outdated, []Phase{PhaseDiagram}) || len(prog.Approvals) != 1 || !prog.PrototypeGenerated || slices.Contains(fa.ran, AgentPrototyper) {
				t.Errorf("progress %+v, agents %v", prog, fa.ran)
			}
		})
	}
}

func TestProgressSave_ReplacesTheFileWhole(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	prog := &Progress{PrototypeGenerated: true}
	for i := 0; i < 2; i++ {
		if err := prog.Save(l); err != nil {
			t.Fatal(err)
		}
	}
	if !mustLoadProgress(t, l).PrototypeGenerated {
		t.Error("not saved")
	}
	// A folder in its place makes the last step fail: the error is reported
	// and no temporary file stays.
	os.Remove(l.Abs(ProgressFile))
	write(t, l.Root, ProgressFile+"/x", "")
	if err := prog.Save(l); err == nil {
		t.Error("want an error")
	}
	if entries, _ := os.ReadDir(l.Root); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}
