package kickoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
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
	// other use case may change them. One that the mockup deleted stays in the
	// list, so that its deletion is approved and committed too.
	Screens []string `yaml:"screens,omitempty"`
	// Started says that the first mockup was begun: from then on Screens is all
	// that is its own, whatever the routes say.
	Started bool `yaml:"mockup-started,omitempty"`
	// MockupFrom is the fingerprint of the short narrative the mockup was made
	// from, "" without a mockup.
	MockupFrom string `yaml:"mockup-from,omitempty"`
	// FinalFrom is finalFrom as the final narrative was written.
	FinalFrom string `yaml:"final-narrative-from,omitempty"`
}

// ApprovedPrototype is the full prototype as it was approved, from before the
// mockups in work changed it.
type ApprovedPrototype struct {
	Fingerprint string            `yaml:"fingerprint"` // of its approval
	Files       map[string]string `yaml:"files"`       // hashes, by repo-relative path
}

// inWork reports whether the use case has a mockup, or a part of one, that is not
// approved.
func (d UseCaseDraft) inWork() bool {
	return d.Mockup == nil && (d.MockupFrom != "" || len(d.Screens) > 0)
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
	if d.Short == nil && d.Mockup == nil && len(d.Screens) == 0 && !d.Started && d.MockupFrom == "" && d.FinalFrom == "" {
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

// screensThere are the use case's own screens without the deleted ones.
func (d UseCaseDraft) screensThere(l Layout) ([]string, error) {
	var out []string
	for _, s := range d.Screens {
		there, err := fileExists(l.Abs(PrototypeDir + "/" + s))
		if err != nil {
			return nil, err
		}
		if there {
			out = append(out, s)
		}
	}
	return out, nil
}

// screensFingerprint covers the use case's own screens: it changes when one is
// changed or deleted, and when a deleted one is back. What all screens share
// changes with every mockup, so it is not in.
func (d UseCaseDraft) screensFingerprint(l Layout) (string, error) {
	files, err := d.screensThere(l)
	if err != nil {
		return "", err
	}
	for i, s := range files {
		files[i] = l.Abs(PrototypeDir + "/" + s)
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

// approveMockup records the approval of the mockup. With the last mockup in work
// approved, an approved full prototype stays approved, with the mockups in it.
func (p *Progress) approveMockup(l Layout, id, by string, now time.Time) error {
	d := p.draft(id)
	fp, err := d.screensFingerprint(l)
	if err != nil {
		return err
	}
	d.Mockup = &Approval{By: by, At: now.UTC().Format(time.RFC3339), Fingerprint: fp}
	p.setDraft(id, d)
	for _, other := range p.UseCaseDrafts {
		if other.inWork() { // never approve its screens with these
			return nil
		}
	}
	only, err := p.onlyMockupsChanged(l)
	if err != nil {
		return err
	}
	if only {
		full := p.Approvals[string(PhasePrototype)]
		if full.Fingerprint, err = Fingerprint(l, PhasePrototype); err != nil {
			return err
		}
		p.Approvals[string(PhasePrototype)] = full
	}
	p.BeforeMockups = nil
	return nil
}

// noteApprovedPrototype keeps what is approved of the full prototype before a
// mockup changes it.
func (p *Progress) noteApprovedPrototype(l Layout) error {
	holds, err := p.stillApproved(l, PhasePrototype)
	if err != nil || !holds {
		return err
	}
	files, err := prototypeHashes(l)
	if err != nil {
		return err
	}
	p.BeforeMockups = &ApprovedPrototype{Fingerprint: p.Approvals[string(PhasePrototype)].Fingerprint, Files: files}
	return nil
}

// onlyMockupsChanged reports whether every screen of the full prototype that is
// not as it was approved is one of a mockup: one in work, which gets its own
// approval, or an approved one.
func (p *Progress) onlyMockupsChanged(l Layout) (bool, error) {
	full, ok := p.Approvals[string(PhasePrototype)]
	if !ok || p.BeforeMockups == nil || p.BeforeMockups.Fingerprint != full.Fingerprint {
		return false, nil
	}
	now, err := prototypeHashes(l)
	if err != nil {
		return false, err
	}
	known := map[string]bool{}
	for _, d := range p.UseCaseDrafts {
		holds, err := d.mockupHolds(l)
		if err != nil {
			return false, err
		}
		if holds || d.inWork() {
			for _, s := range d.Screens {
				known[s] = true
			}
		}
	}
	for _, f := range changedStates(p.BeforeMockups.Files, now) {
		if rel := strings.TrimPrefix(f, PrototypeDir+"/"); isScreen(rel) && !known[rel] {
			return false, nil
		}
	}
	return true, nil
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

// firstOnRoute maps the screens on the routes to the first use case in the list
// that goes through each and is not one of skip.
func (r *Routes) firstOnRoute(skip []string) map[string]string {
	out := map[string]string{}
	if r == nil {
		return out
	}
	for _, a := range r.Actors {
		for _, u := range a.UseCases {
			if slices.ContainsFunc(skip, func(t string) bool { return sameTitle(t, u.Title) }) {
				continue
			}
			for _, step := range u.Route {
				s := path.Clean(screenFile(step.Screen))
				if _, taken := out[s]; !taken && isScreen(s) {
					out[s] = u.Title
				}
			}
		}
	}
	return out
}

// claimedByOthers maps the screens of the other use cases' mockups to those.
func (p *Progress) claimedByOthers(id string) map[string]string {
	out := map[string]string{}
	for other, d := range p.UseCaseDrafts {
		if other != id {
			for _, s := range d.Screens {
				out[s] = other
			}
		}
	}
	return out
}

// othersScreens maps the screens the use case may not change to the use case
// each belongs to: the one whose mockup claimed it, or else another one that goes
// through it. What is not in own is not its own, whatever the order of the list.
func (p *Progress) othersScreens(id, title string, own []string, routes *Routes) map[string]string {
	out := p.claimedByOthers(id)
	for s, first := range routes.firstOnRoute([]string{title}) {
		if _, claimed := out[s]; !claimed && !slices.Contains(own, s) {
			out[s] = first
		}
	}
	return out
}

// firstScreens are the use case's screens before its first mockup: those on its
// route that no other mockup claimed, and that it is the first in the list to go
// through. A use case that began its mockup had its choice, so it does not count.
func (p *Progress) firstScreens(id, title string, routes *Routes, titles map[string][]string) []string {
	var begun []string
	for other, d := range p.UseCaseDrafts {
		if other != id && d.Started {
			begun = append(begun, titles[other]...)
		}
	}
	claimed, first := p.claimedByOthers(id), routes.firstOnRoute(begun)
	var out []string
	for _, s := range routes.screensOf(title) {
		if _, taken := claimed[s]; !taken && isScreen(s) && sameTitle(first[s], title) {
			out = append(out, s)
		}
	}
	return out
}

// claim adds the screens that a run of this use case changed to its own, also
// when the run failed, and those it deleted. One of another use case never becomes
// its own.
func (d *UseCaseDraft) claim(changed []string, others map[string]string) {
	for _, f := range changed {
		if _, theirs := others[f]; isScreen(f) && !theirs && !slices.Contains(d.Screens, f) {
			d.Screens = append(d.Screens, f)
		}
	}
	slices.Sort(d.Screens)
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
	if err := RefuseLinkedPrototype(l); err != nil {
		return err
	}
	if r.prog, err = LoadProgress(l); err != nil { // a run that was cut off is noted there
		return err
	}
	d := r.prog.draft(r.id)
	if !d.Started {
		diagram, err := os.ReadFile(l.Abs(l.DiagramFile()))
		if err != nil {
			return err
		}
		d.Screens = r.prog.firstScreens(r.id, title, routes, useCaseTitles(string(diagram)))
		if d.Screens, err = d.screensThere(l); err != nil { // a route can name one that is not made
			return err
		}
		d.Started = true
	}
	own, err := d.screensThere(l)
	if err != nil {
		return err
	}
	others := r.prog.othersScreens(r.id, title, d.Screens, routes)
	claimed := r.prog.claimedByOthers(r.id)
	for s := range others { // one that is only named on a route is nobody's yet
		there, err := fileExists(l.Abs(PrototypeDir + "/" + s))
		if err != nil {
			return err
		}
		if owner, ok := claimed[s]; !there && ok {
			others[s] = owner + " deleted it"
		} else if !there {
			delete(others, s)
		}
	}
	if err := r.prog.noteApprovedPrototype(l); err != nil {
		return err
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
	vars["prototype-scope"] = mockupScope(r.id, title, vars["short-path"], own, others)
	before, err := copyMockups(l, &mockupRun{UseCase: r.id, Draft: d, Others: others})
	if err != nil {
		return fmt.Errorf("the agent did not run, because %s could not be copied first: %w", PrototypeDir, err)
	}
	sayAgentRuns(r.Options, AgentPrototyper, feedback)
	return notingTheAgent(l, r.prog, func() error {
		failure := r.Agents.Run(withNotices(ctx, r.Stdout), AgentPrototyper, vars)
		if err := RefuseLinkedPrototype(l); err != nil {
			return errors.Join(failure, err)
		}
		after, err := mockupStates(l.Abs(PrototypeDir))
		if err != nil {
			return errors.Join(failure, err)
		}
		changed := changedStates(before, after)
		refused := refuseOthersScreens(r.id, changed, others)
		if refused == nil && failure == nil {
			refused = refuseNoRoute(l, r.id, title)
		}
		if refused != nil {
			_, aside, err := putBackMockups(l, before, false, nil)
			if err != nil { // the copy stays, and the next run tries again
				return errors.Join(failure, fmt.Errorf("%w. %s could not be put back as it was before the run: %w. The files as they were are in %s/%s", refused, PrototypeDir, err, mockupsBefore, copiedFiles))
			}
			refused = fmt.Errorf("%w. The run is refused, and %s is again as it was before it", refused, PrototypeDir)
			if aside != "" {
				refused = fmt.Errorf("%w; what the run made is in %s", refused, aside)
			}
			return errors.Join(failure, refused, dropMockupsCopy(r.Options))
		}
		d := r.prog.draft(r.id)
		d.claim(changed, others)
		if failure == nil {
			d.MockupFrom = d.Short.Fingerprint
		}
		r.prog.setDraft(r.id, d)
		if err := r.prog.Save(l); err != nil {
			return errors.Join(failure, err)
		}
		return errors.Join(failure, dropMockupsCopy(r.Options))
	})()
}

// mockupRun is what is kept with the copy of the prototype during a run for one
// use case, to check a run that was cut off.
type mockupRun struct {
	UseCase string            `json:"use_case"`
	Draft   UseCaseDraft      `json:"draft"`  // as it was recorded when the run began
	Others  map[string]string `json:"others"` // the screens it may not change
}

// finishMockupRun checks a run for the mockup of one use case that was cut off.
// The screens of other use cases are put back; what the run made for its own use
// case stays, and is its own. Nothing is changed when the copy can't be used.
func finishMockupRun(o Options, prog *Progress, before map[string]string, data []byte) error {
	l := o.Layout
	unusable := func(why error) error {
		return fmt.Errorf("the last run for the mockup of a use case was cut off, and it can't be checked whether it changed screens of other use cases: %w. Nothing was changed: %s/%s holds the prototype from before that run. Copy what you need from it, delete %s, then run the command again", why, mockupsBefore, copiedFiles, mockupsBefore)
	}
	var run mockupRun
	if err := json.Unmarshal(data, &run); err != nil {
		return unusable(fmt.Errorf("%s: %w", copiedRun, err))
	}
	d := prog.draft(run.UseCase)
	was, err := json.Marshal(run.Draft)
	if err != nil {
		return err
	}
	if now, err := json.Marshal(d); err != nil {
		return err
	} else if !bytes.Equal(was, now) { // e.g. another git branch
		return unusable(fmt.Errorf("%s does not say any more that the mockup of %s is being made", ProgressFile, run.UseCase))
	}
	now, err := mockupStates(l.Abs(PrototypeDir))
	if err != nil {
		return err
	}
	brokenList := usableRoutes(l) != nil // half of it was written
	changed, aside, err := putBackMockups(l, before, false, func(f string) bool {
		_, theirs := run.Others[f]
		return theirs || brokenList && f == path.Base(RoutesFile)
	})
	if errors.As(err, &damagedCopy{}) {
		return unusable(err)
	}
	if err != nil {
		return fmt.Errorf("the last run for the mockup of %s was cut off, and the screens of other use cases could not be put back: %w. The files as they were are in %s/%s", run.UseCase, err, mockupsBefore, copiedFiles)
	}
	d.claim(changedStates(before, now), run.Others)
	d.MockupFrom = "" // the mockup is not finished
	prog.setDraft(run.UseCase, d)
	if err := prog.Save(l); err != nil {
		return err
	}
	said := "No screen of another use case was changed."
	if len(changed) > 0 {
		said = fmt.Sprintf("These files in %s/ are again as they were before it: %s.", PrototypeDir, strings.Join(changed, ", "))
	}
	if aside != "" {
		said += " What was in their place is in " + aside + "."
	}
	fmt.Fprintf(o.Stdout, "The last run for the mockup of %s was cut off. %s What it made for %s stays.\n", run.UseCase, said, run.UseCase)
	return dropMockupsCopy(o)
}

// refuseOthersScreens names the screens of other use cases that a run changed.
func refuseOthersScreens(id string, changed []string, others map[string]string) error {
	var theirs []string
	for _, f := range changed {
		if owner, ok := others[f]; ok {
			theirs = append(theirs, fmt.Sprintf("%s/%s (%s)", PrototypeDir, f, owner))
		}
	}
	if len(theirs) == 0 {
		return nil
	}
	return fmt.Errorf("the mockup of %s changed screens of other use cases: %s", id, strings.Join(theirs, ", "))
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
- Screens of other use cases, also where the route of this one goes through them: %[5]s. Never change, rename or delete one of them, also not to make the style consistent: the command compares every file and refuses the whole run. The route of this use case may go through them as they are. When the use case needs a change of one, say so in your final message.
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
	own, err := d.screensThere(r.Layout)
	if err != nil {
		return "", err
	}
	var screens []string
	for _, s := range append(routes.screensOf(title), own...) {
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
		inWork = inWork || !holds[id] && d.inWork()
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
