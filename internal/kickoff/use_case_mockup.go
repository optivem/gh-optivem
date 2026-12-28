package kickoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The mockup of one use case. It is part of the shared prototype in
// PrototypeDir, made by the agent of the full prototype. A use case may change
// only its own screens.

// UseCaseDraft is how far the steps before the final narrative of one use case
// are. The approval of the final narrative is in Progress.UseCases.
type UseCaseDraft struct {
	Short  *Approval `yaml:"short-narrative,omitempty"`
	Mockup *Approval `yaml:"mockup,omitempty"`
	// Screens are the screens of the use case, relative to PrototypeDir: those
	// its mockup made, and those its route in the prototype had before that. No
	// other use case may change them.
	Screens []string `yaml:"screens,omitempty"`
	// MockupFrom is the fingerprint of the short narrative the mockup was made
	// from, "" without a mockup.
	MockupFrom string `yaml:"mockup-from,omitempty"`
	// FinalFrom is finalFrom as the final narrative was written.
	FinalFrom string `yaml:"final-narrative-from,omitempty"`
	// FullPrototype is the fingerprint of the approved full prototype that the
	// mockup in work changes. The approval of the mockup renews that approval.
	FullPrototype string `yaml:"changes-full-prototype,omitempty"`
}

// HasMockup reports whether a mockup of the use case was made, also one that no
// longer fits its short narrative.
func HasMockup(l Layout, id string) (bool, error) {
	prog, err := LoadProgress(l)
	return err == nil && prog.draft(id).MockupFrom != "", err
}

// draft is a copy of what is recorded about the use case.
func (p *Progress) draft(id string) UseCaseDraft {
	d := p.UseCaseDrafts[id]
	d.Screens = slices.Clone(d.Screens)
	return d
}

func (p *Progress) setDraft(id string, d UseCaseDraft) {
	if d.Short == nil && d.Mockup == nil && len(d.Screens) == 0 && d.MockupFrom == "" && d.FinalFrom == "" && d.FullPrototype == "" {
		delete(p.UseCaseDrafts, id)
		return
	}
	if p.UseCaseDrafts == nil {
		p.UseCaseDrafts = map[string]UseCaseDraft{}
	}
	p.UseCaseDrafts[id] = d
}

// draftsWithoutMockups is what stays when another prototype takes the place of
// the one with the mockups.
func (p *Progress) draftsWithoutMockups() map[string]UseCaseDraft {
	out := Progress{}
	for id, d := range p.UseCaseDrafts {
		out.setDraft(id, UseCaseDraft{Short: d.Short, FinalFrom: d.FinalFrom})
	}
	return out.UseCaseDrafts
}

// finalFrom identifies what the final narrative is written from: the approved
// short narrative and the approved mockup.
func (d UseCaseDraft) finalFrom(noMockup bool) string {
	from := ""
	if d.Short != nil {
		from = d.Short.Fingerprint
	}
	if !noMockup && d.Mockup != nil {
		from += "|" + d.Mockup.Fingerprint
	}
	if from == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(from))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// screensFingerprint covers the use case's own screens that are there. What all
// screens share changes with every mockup, so it is not in.
func (d UseCaseDraft) screensFingerprint(l Layout) (string, error) {
	var files []string
	for _, s := range d.Screens {
		file := l.Abs(PrototypeDir + "/" + s)
		there, err := fileExists(file)
		if err != nil {
			return "", err
		}
		if there {
			files = append(files, file)
		}
	}
	return hashFiles(l, files)
}

// mockupHolds reports whether the mockup is approved and its screens are as they
// were then.
func (d UseCaseDraft) mockupHolds(l Layout) (bool, error) {
	if d.Mockup == nil {
		return false, nil
	}
	fp, err := d.screensFingerprint(l)
	return err == nil && fp == d.Mockup.Fingerprint, err
}

// approveShort records the approval of the short narrative. Another text than
// the last approved one needs a mockup of its own.
func (p *Progress) approveShort(l Layout, id, file, by string, now time.Time) error {
	fp, err := hashFiles(l, []string{l.Abs(file)})
	if err != nil {
		return err
	}
	d := p.draft(id)
	if d.Short == nil || d.Short.Fingerprint != fp {
		d.Mockup = nil
	}
	d.Short = &Approval{By: by, At: now.UTC().Format(time.RFC3339), Fingerprint: fp}
	p.setDraft(id, d)
	return nil
}

// approveMockup records the approval of the mockup. A full prototype that was
// approved before it changed stays approved, with the mockup in it.
func (p *Progress) approveMockup(l Layout, id, by string, now time.Time) error {
	d := p.draft(id)
	fp, err := d.screensFingerprint(l)
	if err != nil {
		return err
	}
	at := now.UTC().Format(time.RFC3339)
	d.Mockup = &Approval{By: by, At: at, Fingerprint: fp}
	was := d.FullPrototype
	d.FullPrototype = ""
	p.setDraft(id, d)
	full, ok := p.Approvals[string(PhasePrototype)]
	if !ok || was == "" || full.Fingerprint != was {
		return nil
	}
	if full.Fingerprint, err = Fingerprint(l, PhasePrototype); err != nil {
		return err
	}
	p.Approvals[string(PhasePrototype)] = full
	for other, d := range p.UseCaseDrafts { // another mockup in work changes it too
		if d.FullPrototype == was {
			d.FullPrototype = full.Fingerprint
			p.UseCaseDrafts[other] = d
		}
	}
	return nil
}

// approvedPrototype is the fingerprint of the approved full prototype that a
// mockup changes from now on, "" when there is none.
func (p *Progress) approvedPrototype(l Layout) (string, error) {
	full, ok := p.Approvals[string(PhasePrototype)]
	if !ok {
		return "", nil
	}
	holds, err := p.stillApproved(l, PhasePrototype)
	if err != nil || holds {
		return full.Fingerprint, err
	}
	for _, d := range p.UseCaseDrafts {
		if d.FullPrototype == full.Fingerprint { // only mockups in work changed it
			return full.Fingerprint, nil
		}
	}
	return "", nil
}

// titleOf is the title of the use case in the diagram file.
func titleOf(l Layout, id string) (string, error) {
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	if err != nil {
		return "", err
	}
	titles := useCaseTitles(string(data))[id]
	if len(titles) == 0 {
		return "", fmt.Errorf("%s gives %s no title, so its screens can't be told from those of the other use cases; run `gh optivem kickoff --redo use-case-diagram --feedback \"...\"`", l.DiagramFile(), id)
	}
	return titles[0], nil
}

func sameTitle(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// isScreen reports whether a file of the prototype is a screen, or another
// picture, and no list that every use case adds to.
func isScreen(file string) bool {
	return mockupExts[strings.ToLower(path.Ext(file))] && file != "index.html" && file != "screens.html"
}

// screensOf are the screens on the routes of the use case with this title, in
// their order.
func (r *Routes) screensOf(title string) []string {
	var out []string
	if r == nil {
		return nil
	}
	for _, a := range r.Actors {
		for _, u := range a.UseCases {
			if !sameTitle(u.Title, title) {
				continue
			}
			for _, s := range u.Route {
				if f := path.Clean(screenFile(s.Screen)); !slices.Contains(out, f) {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// FirstScreen is the file of the first screen of the use case's route in the
// prototype, "" when it has none.
func FirstScreen(l Layout, id string) (string, error) {
	title, err := titleOf(l, id)
	if err != nil {
		return "", err
	}
	routes, err := ReadRoutes(l)
	if err != nil {
		return "", nil // said with the routes
	}
	if screens := routes.screensOf(title); len(screens) > 0 {
		return screens[0], nil
	}
	return "", nil
}

// othersScreens maps the screens the use case may not change to the use case
// each belongs to. One that no mockup has claimed belongs to the use case whose
// route it is on.
func (p *Progress) othersScreens(id, title string, own []string, routes *Routes) map[string]string {
	out := map[string]string{}
	if routes != nil {
		for _, a := range routes.Actors {
			for _, u := range a.UseCases {
				if sameTitle(u.Title, title) {
					continue
				}
				for _, s := range routes.screensOf(u.Title) {
					if isScreen(s) && !slices.Contains(own, s) {
						out[s] = u.Title
					}
				}
			}
		}
	}
	for other, d := range p.UseCaseDrafts {
		if other != id {
			for _, s := range d.Screens {
				out[s] = other
			}
		}
	}
	return out
}

// firstScreens are the use case's screens before its first mockup: those on its
// route that no other mockup has claimed.
func (p *Progress) firstScreens(id, title string, routes *Routes) []string {
	var out []string
	for _, s := range routes.screensOf(title) {
		taken := !isScreen(s)
		for other, d := range p.UseCaseDrafts {
			taken = taken || other != id && slices.Contains(d.Screens, s)
		}
		if !taken {
			out = append(out, s)
		}
	}
	return out
}

// writeMockup runs the prototype's agent for the screens of this use case. A run
// that changes another use case's screen, or leaves no route for this one, is
// refused: the prototype is again as it was before it.
func (r *useCaseReview) writeMockup(ctx context.Context, feedback string) error {
	l := r.Layout
	if err := putBackLeftOver(r.Options); err != nil {
		return err
	}
	title, err := titleOf(l, r.id)
	if err != nil {
		return err
	}
	routes, err := ReadRoutes(l)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the screens of the use cases can't be told: %w; correct the file, then run `%s` again", err, r.cmd)
	}
	before, err := readPrototype(l)
	if err != nil {
		return err
	}
	d := r.prog.draft(r.id)
	if d.MockupFrom == "" && len(d.Screens) == 0 {
		d.Screens = r.prog.firstScreens(r.id, title, routes)
	}
	others := r.prog.othersScreens(r.id, title, d.Screens, routes)
	if d.FullPrototype == "" {
		if d.FullPrototype, err = r.prog.approvedPrototype(l); err != nil {
			return err
		}
	}
	d.Mockup = nil
	r.prog.setDraft(r.id, d)
	if err := r.prog.Save(l); err != nil {
		return err
	}

	narrative, err := useCaseFile(l, r.id)
	if err != nil {
		return err
	}
	vars := useCaseVars(l, r.id, narrative, feedback)
	if vars["short-path"], err = shortFile(l, r.id); err != nil {
		return err
	}
	vars["prototype-scope"] = mockupScope(r.id, title, vars["short-path"], d.Screens, others)
	sayAgentRuns(r.Options, AgentPrototyper, feedback)
	var after map[string][]byte
	err = notingTheAgent(l, r.prog, func() error {
		failure := r.Agents.Run(withNotices(ctx, r.Stdout), AgentPrototyper, vars)
		var err error
		if after, err = readPrototype(l); err != nil {
			return errors.Join(failure, err)
		}
		refused := refuseOthersScreens(r.id, before, after, others)
		if refused == nil && failure == nil {
			refused = refuseNoRoute(l, r.id, title)
		}
		if refused == nil {
			return failure
		}
		if err := putBackPrototype(l, before, after); err != nil {
			refused = fmt.Errorf("%w. The prototype could not be put back as it was before the run: %w", refused, err)
		} else {
			refused = fmt.Errorf("%w. The run is refused, and %s is again as it was before it", refused, PrototypeDir)
		}
		return errors.Join(failure, refused)
	})()
	if err != nil {
		return err
	}
	d = r.prog.draft(r.id)
	var own []string
	for f := range after {
		changed := !bytes.Equal(before[f], after[f]) || before[f] == nil
		if isScreen(f) && (slices.Contains(d.Screens, f) || changed) {
			own = append(own, f)
		}
	}
	slices.Sort(own)
	d.Screens, d.MockupFrom = own, d.Short.Fingerprint
	r.prog.setDraft(r.id, d)
	return r.prog.Save(l)
}

// refuseOthersScreens names the screens of other use cases that a run changed.
func refuseOthersScreens(id string, before, after map[string][]byte, others map[string]string) error {
	var changed []string
	for f, owner := range others {
		was, there := before[f]
		if now, still := after[f]; there && (!still || !bytes.Equal(was, now)) {
			changed = append(changed, fmt.Sprintf("%s/%s (%s)", PrototypeDir, f, owner))
		}
	}
	if len(changed) == 0 {
		return nil
	}
	slices.Sort(changed)
	return fmt.Errorf("the mockup of %s changed screens of other use cases: %s", id, strings.Join(changed, ", "))
}

func refuseNoRoute(l Layout, id, title string) error {
	routes, err := ReadRoutes(l)
	if err != nil {
		return fmt.Errorf("the mockup of %s left no list of use cases: %w", id, err)
	}
	if len(routes.screensOf(title)) == 0 {
		return fmt.Errorf("the mockup of %s has no screen: %s lists no route for %q", id, RoutesFile, title)
	}
	return nil
}

// readPrototype is the content of every file of the prototype, by its path
// relative to PrototypeDir.
func readPrototype(l Layout) (map[string][]byte, error) {
	if err := RefuseLinkedPrototype(l); err != nil {
		return nil, err
	}
	files, err := prototypeFiles(l)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, f := range files {
		data, err := os.ReadFile(l.Abs(f))
		if err != nil {
			return nil, err
		}
		out[strings.TrimPrefix(f, PrototypeDir+"/")] = data
	}
	return out, nil
}

// putBackPrototype makes the prototype again as it was before a run.
func putBackPrototype(l Layout, before, after map[string][]byte) error {
	var errs []error
	for f := range after {
		if _, was := before[f]; !was {
			errs = append(errs, os.Remove(l.Abs(PrototypeDir+"/"+f)))
		}
	}
	for f, data := range before {
		if now, there := after[f]; there && bytes.Equal(now, data) {
			continue
		}
		file := l.Abs(PrototypeDir + "/" + f)
		err := os.MkdirAll(filepath.Dir(file), 0o755)
		if err == nil {
			err = os.WriteFile(file, data, 0o644)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// wholePrototype is what the prototype's agent makes in kickoff.
const wholePrototype = "The full prototype: the screens of every approved use case."

// mockupScope is what the prototype's agent makes for one use case.
func mockupScope(id, title, short string, own []string, others map[string]string) string {
	list := func(files []string) string {
		if len(files) == 0 {
			return "none yet"
		}
		return strings.Join(files, ", ")
	}
	var theirs, mine []string
	for f, owner := range others {
		theirs = append(theirs, fmt.Sprintf("`%s` (%s)", f, owner))
	}
	slices.Sort(theirs)
	for _, f := range own {
		mine = append(mine, "`"+f+"`")
	}
	return fmt.Sprintf(`Only the mockup of one use case, %[1]s %[2]s, in the prototype that all use cases share. Where the rest of these instructions says otherwise, this section wins.

- Read its approved short narrative first: `+"`%[3]s`"+`. The screens show its main scenario and its extensions, and nothing of another use case.
- Its screens until now: %[4]s. Add the ones it needs, or change these.
- Screens of other use cases: %[5]s. Never change, rename or delete one of them, also not to make the style consistent: the command compares every file and refuses the whole run. The route of this use case may go through them as they are. When the use case needs a change of one, say so in your final message.
- The other use cases may have no screens yet. Don't make them, and don't list them.
- Every file that all screens share (`+"`index.html`, `screens.html`, `prototype.js`, `style.css`"+`) is made with the first mockup. Later, add to them only what this use case needs, so that every other screen looks and works as before. Link to the new screens from there, e.g. from the shared menu.
- In `+"`use-cases.json`"+` add or change only the route of this use case, titled exactly "%[2]s", under each kind of user who starts it. Keep the others as they are.`, id, title, short, list(mine), list(theirs))
}

const (
	noShort  = "(none)"
	noMockup = "There is none, because the use case changes no screen."
)

// approvedMockup tells the agent of the final narrative where the approved
// mockup is.
func (r *useCaseReview) approvedMockup() (string, error) {
	d := r.prog.draft(r.id)
	if d.Mockup == nil && d.Short == nil {
		return "There is none.", nil // it was there before its steps
	}
	if d.Mockup == nil {
		return noMockup, nil
	}
	title, err := titleOf(r.Layout, r.id)
	if err != nil {
		return "", err
	}
	routes, err := ReadRoutes(r.Layout)
	if err != nil {
		return "", err
	}
	var screens []string
	for _, s := range append(routes.screensOf(title), d.Screens...) {
		if f := "`" + PrototypeDir + "/" + s + "`"; !slices.Contains(screens, f) {
			screens = append(screens, f)
		}
	}
	return fmt.Sprintf("Its screens are %s, and `%s` has its route through them, titled %q.", strings.Join(screens, ", "), RoutesFile, title), nil
}

// showMockup says in words where the mockup is, and what is not right in it.
func (r *useCaseReview) showMockup() error {
	first, err := FirstScreen(r.Layout, r.id)
	if err != nil {
		return err
	}
	if first == "" {
		first = "index.html"
	}
	fmt.Fprintf(r.Stdout, "\nReview %s: open %s/%s in a browser. It is part of the prototype that all use cases share; the screens of the others are as they were.\n", nameOfStep(MockupStep(r.id)), PrototypeDir, first)
	_, problems, err := CheckedRoutes(r.Layout)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		fmt.Fprintf(r.Stdout, "Not right in the use cases of the prototype (the agent is told in the next round):\n  %s\n", strings.Join(problems, "\n  "))
	}
	blocks, err := contextBlocks(r.Layout, PhasePrototype)
	if err == nil && blocks != "" {
		fmt.Fprintf(r.Stdout, "It can't be approved: %s.\n", strings.TrimSuffix(blocks, "."))
	}
	return err
}

// withMockupFiles puts the uncommitted files of the prototype that the approval
// of step covers in files, in place of those there. A mockup's approval covers
// its own screens and what all screens share.
func withMockupFiles(o Options, prog *Progress, step Phase, files []string) ([]string, error) {
	l := o.Layout
	if has, err := HasPrototype(l); err != nil || !has { // files has what "Redo everything" deleted
		return files, err
	}
	if ok, err := prog.stillApproved(l, PhasePrototype); err != nil || ok { // so all of it is
		return files, err
	}
	dirty, err := o.Commits.Dirty([]string{PrototypeDir})
	if err != nil || len(dirty) == 0 {
		return files, err
	}
	owner, holds, inWork := map[string]string{}, map[string]bool{}, false
	for id, d := range prog.UseCaseDrafts {
		if holds[id], err = d.mockupHolds(l); err != nil {
			return nil, err
		}
		holds[id] = holds[id] || step == MockupStep(id)
		inWork = inWork || !holds[id] && d.MockupFrom != ""
		for _, s := range d.Screens {
			owner[s] = id
		}
	}
	approving := UseCaseOf(step) != "" && step == MockupStep(UseCaseOf(step))
	approved := false
	for _, ok := range holds {
		approved = approved || ok
	}
	shared := approving || approved && !inWork
	for _, f := range dirty {
		rel := strings.TrimPrefix(f, PrototypeDir+"/")
		if id, ok := owner[rel]; ok && holds[id] || !ok && !isScreen(rel) && shared {
			files = append(files, f)
		}
	}
	return files, nil
}
