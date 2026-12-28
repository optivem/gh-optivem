package kickoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The use cases of the user's own mockups that are used exactly as they are: an
// agent reads the mockups and writes RoutesFile, and nothing else. It runs by
// itself at the prototype step, once the system context whose users it names is
// approved. When it recognizes nothing, the mockups are reviewed without a list.

const (
	// notRecognized holds why the last search found no use case. The agent then
	// runs again only when the user asks for it.
	notRecognized = runDataDir + "/use-cases-not-recognized.txt"
	// mockupsBefore holds a copy of the prototype folder from before the agent
	// runs, and the hashes of the originals, which tell whether the copy is still
	// right. It is there only during a run, so one that is left behind belongs to
	// a run that was cut off; the next one puts the files back before anything
	// else. Both are made in mockupsCopying first, so they are never partial.
	mockupsBefore  = runDataDir + "/mockups-before"
	mockupsCopying = runDataDir + "/mockups-copying"
	copiedFiles    = "files"       // in both
	copiedHashes   = "hashes.json" // in both
	// copiedRun is in both when the run is for the mockup of one use case, see
	// mockupRun.
	copiedRun = "mockup-run.json"
)

var errNoUseCase = errors.New("it lists no use case")

// usedAsIs reports whether the prototype is the user's own, which no agent
// changed.
func (p *Progress) usedAsIs() bool { return p.PrototypeGenerated && !p.PrototypeByAgent }

// CanRecognize reports whether the agent can look for the use cases, again too:
// the prototype is the user's own, used as it is, and does not come with their
// own RoutesFile.
func CanRecognize(l Layout) (bool, error) {
	prog, err := LoadProgress(l)
	if err != nil || !prog.usedAsIs() {
		return false, err
	}
	if has, err := HasPrototype(l); err != nil || !has {
		return false, err
	}
	there, err := fileExists(l.Abs(RoutesFile))
	return !there || prog.UseCasesByAgent, err
}

// NotRecognized is why the last search for the use cases found none, "" when it
// did not fail or when an agent works on the prototype itself since.
func NotRecognized(l Layout) (string, error) {
	if prog, err := LoadProgress(l); err != nil || !prog.usedAsIs() {
		return "", err
	}
	data, err := os.ReadFile(l.Abs(notRecognized))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read why no use case was recognized: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// ScreensInNoUseCase are the screens of the user's own mockups that no use case
// of r goes through, relative to PrototypeDir. The screens the prototype agent
// makes are not looked at: its entry page and its list of screens are in none.
func ScreensInNoUseCase(l Layout, r *Routes) ([]string, error) {
	prog, err := LoadProgress(l)
	if err != nil || r == nil || !prog.usedAsIs() {
		return nil, err
	}
	used := map[string]bool{}
	for _, a := range r.Actors {
		for _, u := range a.UseCases {
			for _, s := range u.Route {
				used[screenFile(s.Screen)] = true
			}
		}
	}
	files, err := walkFiles(l.Abs(PrototypeDir))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		rel, err := filepath.Rel(l.Abs(PrototypeDir), f)
		if err != nil {
			return nil, err
		}
		if rel = filepath.ToSlash(rel); mockupExts[strings.ToLower(path.Ext(rel))] && !used[rel] {
			out = append(out, rel)
		}
	}
	return out, nil
}

// sayRecognized names, before the approval, the screens in no use case, and why
// another search failed.
func sayRecognized(o Options, r *Routes) error {
	if reason, err := NotRecognized(o.Layout); err != nil {
		return err
	} else if reason != "" {
		fmt.Fprintf(o.Stdout, "The last search for use cases failed, so the earlier list stays: %s\n", reason)
	}
	rest, err := ScreensInNoUseCase(o.Layout, r)
	if err == nil && len(rest) > 0 {
		fmt.Fprintf(o.Stdout, "Screens in no use case (%d): %s\n", len(rest), strings.Join(rest, ", "))
	}
	return err
}

// sayNoUseCases says why the prototype has no list of use cases, and how to try
// again where nobody can be asked.
func sayNoUseCases(o Options) error {
	reason, err := NotRecognized(o.Layout)
	if err != nil {
		return err
	}
	if reason == "" {
		fmt.Fprintf(o.Stdout, "This prototype comes without a list of use cases (%s).\n", RoutesFile)
		return nil
	}
	fmt.Fprintf(o.Stdout, "No use cases were recognized in your mockups: %s\nYou can review and approve the mockups without them.\n", reason)
	if !o.canAsk() {
		fmt.Fprintln(o.Stdout, "To try again, give the same --mockups with --mockups-as-is again.")
	}
	return nil
}

// recognizeFirst runs the agent at the prototype step when mockups are used as
// they are and nobody looked for their use cases yet.
func recognizeFirst(ctx context.Context, o Options, prog *Progress, ph Phase) error {
	if ph != PhasePrototype || !prog.usedAsIs() {
		return nil
	}
	if there, err := fileExists(o.Layout.Abs(RoutesFile)); err != nil || there {
		return err
	}
	if reason, err := NotRecognized(o.Layout); err != nil || reason != "" {
		return err
	}
	return recognize(ctx, o, prog)
}

// recognize is search. When the whole run ends, nobody may read the error it
// returns, e.g. because the review page is gone, so it is said here too.
func recognize(ctx context.Context, o Options, prog *Progress) error {
	err := search(ctx, o, prog)
	if err != nil && ctx.Err() != nil {
		fmt.Fprintf(o.Stdout, "The search for use cases was ended: %v\n", err)
	}
	return err
}

// search runs the agent. That it fails is said and kept, and is no error: the
// mockups can be reviewed without the list. An error is that the mockups are not
// as they were, or that the whole run ends.
func search(ctx context.Context, o Options, prog *Progress) error {
	l := o.Layout
	hint, err := recognizeHint(l)
	if err != nil {
		return err
	}
	if err := removeFile(l, notRecognized); err != nil {
		return err
	}
	o.showProgress(ctx, prog, PhasePrototype, false)
	sayAgentRuns(o, AgentRecognizer, "")
	fmt.Fprintln(o.Stdout, "It looks for the use cases in your mockups. Your files stay as they are.")
	before, err := copyMockups(l, nil)
	if err != nil {
		return keepNotRecognized(o, fmt.Errorf("the agent did not run, because your mockups could not be copied first: %w", err))
	}
	failure := o.Agents.Run(withNotices(ctx, o.Stdout), AgentRecognizer, agentVars(l, hint))
	after, err := mockupStates(l.Abs(PrototypeDir))
	if err == nil {
		err = RefuseLinkedPrototype(l)
	}
	if err != nil {
		return errors.Join(failure, notPutBack(err, ""))
	}
	changed := slices.DeleteFunc(changedStates(before, after), func(f string) bool { return f == path.Base(RoutesFile) })
	switch {
	case len(changed) > 0:
		failure = errors.Join(fmt.Errorf("the agent changed files it must not change, so its list is refused: %s", strings.Join(changed, ", ")), failure)
	case failure == nil:
		failure = usableRoutes(l)
	}
	if failure == nil {
		prog.UseCasesByAgent = true
		list := path.Base(RoutesFile)
		if before[list] != after[list] { // the use cases written until now come from the list before that
			if err := prog.markOldPrototype(l); err != nil {
				return err
			}
		}
		return errors.Join(prog.Save(l), dropMockupsCopy(o))
	}
	_, aside, err := putBackMockups(l, before, true, nil)
	if err != nil {
		return errors.Join(failure, notPutBack(err, aside))
	}
	if aside != "" {
		failure = fmt.Errorf("%w. Your files were put back as they were; the changed ones are in %s", failure, aside)
	}
	if err := dropMockupsCopy(o); err != nil {
		return errors.Join(failure, err)
	}
	if ctx.Err() != nil { // the whole run ends, so nothing is known about the mockups
		return errors.Join(ctx.Err(), failure)
	}
	return keepNotRecognized(o, failure)
}

// usableRoutes says why the list the agent left can't be used, nil when it can.
func usableRoutes(l Layout) error {
	_, err := ReadRoutes(l)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("the agent wrote no list of use cases")
	case errors.Is(err, errNoUseCase):
		return errors.New("the agent found no use case in them")
	}
	return err
}

func keepNotRecognized(o Options, why error) error {
	reason := strings.TrimRight(strings.Join(strings.Fields(why.Error()), " "), ".") + "."
	if err := WriteRunData(o.Layout, notRecognized, []byte(reason+"\n")); err != nil {
		return errors.Join(why, fmt.Errorf("keep why no use case was recognized: %w", err))
	}
	return nil // said with the review, see sayNoUseCases
}

// recognizeHint tells the agent what was wrong with the last list, "" the first
// time.
func recognizeHint(l Layout) (string, error) {
	reason, err := NotRecognized(l)
	if err != nil {
		return "", err
	}
	if reason != "" {
		return "The last try gave no list: " + reason, nil
	}
	r, wrong, err := CheckedRoutes(l)
	if err != nil || r == nil && len(wrong) == 0 {
		return "", err
	}
	check, err := CheckContext(l, PhasePrototype)
	if err != nil {
		return "", err
	}
	if check != nil && len(check.Missing) > 0 {
		wrong = append(wrong, "The system context does not have "+joinNames(check.Missing)+".")
	}
	hint := "The reviewer wants another list than the one that is there. Read the mockups again and write the whole list again."
	if len(wrong) > 0 {
		hint += " This was wrong in it:\n\n- " + strings.Join(wrong, "\n- ")
	}
	return hint, nil
}

// forgetRecognition drops what is known about the use cases of the mockups that
// were there, because others took their place. There is no copy of them then:
// every run of kickoff begins with putBackLeftOver.
func forgetRecognition(l Layout) error { return removeFile(l, notRecognized) }

// copyMockups copies the prototype folder to mockupsBefore, with the state of its
// files, which it returns. run is nil for the search for use cases.
func copyMockups(l Layout, run *mockupRun) (map[string]string, error) {
	if err := makeRunDataDir(l); err != nil {
		return nil, err
	}
	before, err := mockupStates(l.Abs(PrototypeDir))
	if err != nil {
		return nil, err
	}
	to := l.Abs(mockupsCopying)
	if err := os.RemoveAll(to); err != nil {
		return nil, err
	}
	files := filepath.Join(to, copiedFiles)
	if err := os.MkdirAll(files, 0o755); err != nil { // also when there is no file yet
		return nil, err
	}
	for rel := range before {
		if err := copyMockup(l.Abs(PrototypeDir), files, rel); err != nil {
			return nil, errors.Join(err, os.RemoveAll(to))
		}
	}
	copied, err := mockupStates(files)
	if err == nil && !maps.Equal(before, copied) {
		err = errors.New("a file changed while it was copied")
	}
	if err == nil {
		var data []byte
		if data, err = json.MarshalIndent(before, "", "  "); err == nil {
			err = os.WriteFile(filepath.Join(to, copiedHashes), append(data, '\n'), 0o644)
		}
	}
	if err == nil && run != nil {
		var data []byte
		if data, err = json.MarshalIndent(run, "", "  "); err == nil {
			err = os.WriteFile(filepath.Join(to, copiedRun), append(data, '\n'), 0o644)
		}
	}
	if err == nil {
		err = os.Rename(to, l.Abs(mockupsBefore))
	}
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(to))
	}
	return before, nil
}

func copyMockup(from, to, rel string) error {
	src := filepath.Join(from, filepath.FromSlash(rel))
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is a link or another special file", rel)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	dst := filepath.Join(to, filepath.FromSlash(rel))
	if _, err := writeNew(dst, in); err != nil {
		return err
	}
	return os.Chmod(dst, info.Mode().Perm())
}

// dropMockupsCopy removes the copy. It is renamed first: a copy that is only
// partly removed must never be put back.
func dropMockupsCopy(o Options) error {
	copying := o.Layout.Abs(mockupsCopying)
	if err := os.RemoveAll(copying); err != nil {
		return fmt.Errorf("remove the copy of your mockups: %w", err)
	}
	if err := os.Rename(o.Layout.Abs(mockupsBefore), copying); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("remove the copy of your mockups: %w", err)
	}
	if err := os.RemoveAll(copying); err != nil {
		fmt.Fprintf(o.Stdout, "Warning: a copy of your mockups is still in %s: %v.\n", mockupsCopying, err)
	}
	return nil
}

// putBackLeftOver finishes a run of the agent that was cut off, e.g. by Ctrl+C:
// what it changed in the mockups is put back. Kickoff does this before anything
// else, so that no agent, approval or commit takes half-changed files, and so do
// the steps of a use case. A run for a mockup is finishMockupRun's.
func putBackLeftOver(o Options) error {
	l := o.Layout
	if there, err := fileExists(l.Abs(mockupsBefore)); err != nil || !there {
		return err
	}
	prog, err := LoadProgress(l)
	if err != nil {
		return err
	}
	mockup, err := os.ReadFile(filepath.Join(l.Abs(mockupsBefore), copiedRun))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	forMockup := err == nil
	if !forMockup && !prog.usedAsIs() { // e.g. another git branch: they would replace another prototype
		return fmt.Errorf("a search for use cases was cut off, and %s/%s holds the mockups from before it, but %s/ does not hold mockups used exactly as they are any more. Nothing was changed: copy what you need from it, delete %s, then run kickoff again", mockupsBefore, copiedFiles, PrototypeDir, mockupsBefore)
	}
	if err := RefuseLinkedPrototype(l); err != nil {
		if forMockup {
			return err
		}
		return notPutBack(err, "")
	}
	data, err := os.ReadFile(filepath.Join(l.Abs(mockupsBefore), copiedHashes))
	var before map[string]string
	if err == nil {
		err = json.Unmarshal(data, &before)
	}
	if forMockup {
		if err != nil {
			before = nil // so the copy is damaged for it
		}
		return finishMockupRun(o, prog, before, mockup)
	}
	if err == nil && len(before) == 0 {
		err = errors.New("it names no file")
	}
	if err != nil {
		return notPutBack(damagedCopy{fmt.Errorf("the list of its hashes (%s) can't be used: %w", copiedHashes, err)}, "")
	}
	changed, aside, err := putBackMockups(l, before, false, nil)
	if err != nil {
		return notPutBack(err, aside)
	}
	if len(changed) > 0 {
		kept := ""
		if aside != "" {
			kept = " What was in their place is in " + aside + "."
		}
		fmt.Fprintf(o.Stdout, "The last search for use cases was cut off. These files in %s/ are again as they were before it: %s.%s\n", PrototypeDir, strings.Join(changed, ", "), kept)
	}
	return dropMockupsCopy(o)
}

// damagedCopy is why the copy of the mockups can't be used.
type damagedCopy struct{ error }

// notPutBack is the error for mockups that may not be as they were. aside is
// where changed files were moved already.
func notPutBack(err error, aside string) error {
	what := fmt.Sprintf("The files as they were are in %s/%s: run `gh optivem kickoff` again to put them back, or copy them yourself", mockupsBefore, copiedFiles)
	if errors.As(err, &damagedCopy{}) {
		what = fmt.Sprintf("Nothing was moved or deleted, and kickoff does not go on until this is solved: put your own files in %s/ yourself, then delete %s", PrototypeDir, mockupsBefore)
	}
	if aside != "" {
		what += ". Changed files that were moved out of the way are in " + aside
	}
	return fmt.Errorf("YOUR MOCKUPS MAY NOT BE AS YOU IMPORTED THEM: files in %s/ that changed while the agent worked could not be put back: %w. %s", PrototypeDir, err, what)
}

// putBackMockups makes the prototype folder again as it was before the agent
// ran, and returns which files changed. It deletes nothing the user could miss:
// what is in the way goes to the new folder aside, "" when there is none. A copy
// that is not as before says is never used: then nothing is moved. With dropList a changed
// RoutesFile is the agent's own and is not kept. pick chooses the files, nil is
// all of them.
func putBackMockups(l Layout, before map[string]string, dropList bool, pick func(string) bool) (changed []string, aside string, err error) {
	dir, copied := l.Abs(PrototypeDir), filepath.Join(l.Abs(mockupsBefore), copiedFiles)
	kept, err := mockupStates(copied)
	if err != nil {
		return changed, "", err
	}
	if !maps.Equal(kept, before) {
		return nil, "", damagedCopy{fmt.Errorf("the copy in %s/%s is damaged or incomplete: %s", mockupsBefore, copiedFiles, strings.Join(changedStates(before, kept), ", "))}
	}
	now, err := mockupStates(dir)
	if err != nil {
		return changed, "", err
	}
	different := func(now map[string]string) []string {
		return slices.DeleteFunc(changedStates(before, now), func(f string) bool { return pick != nil && !pick(f) })
	}
	changed = different(now)
	for _, rel := range changed {
		if _, there := now[rel]; !there {
			continue
		}
		at := filepath.Join(dir, filepath.FromSlash(rel))
		if dropList && rel == path.Base(RoutesFile) {
			if err := os.Remove(at); err != nil {
				return changed, aside, err
			}
			continue
		}
		if aside == "" {
			made, err := os.MkdirTemp(l.Abs(runDataDir), "mockups-changed-")
			if err != nil {
				return changed, "", err
			}
			aside = runDataDir + "/" + filepath.Base(made)
		}
		to := filepath.Join(l.Abs(aside), filepath.FromSlash(rel))
		if err := errors.Join(os.MkdirAll(filepath.Dir(to), 0o755), os.Rename(at, to)); err != nil {
			return changed, aside, err
		}
	}
	for _, rel := range changed {
		if _, was := before[rel]; !was {
			continue
		}
		at := filepath.Join(dir, filepath.FromSlash(rel))
		// A folder the agent made in its place is empty now.
		if info, err := os.Lstat(at); err == nil && info.IsDir() {
			if err := os.Remove(at); err != nil {
				return changed, aside, err
			}
		}
		if err := copyMockup(copied, dir, rel); err != nil {
			return changed, aside, err
		}
	}
	if now, err = mockupStates(dir); err == nil {
		if still := different(now); len(still) > 0 {
			err = fmt.Errorf("these are still different: %s", strings.Join(still, ", "))
		}
	}
	return changed, aside, err
}

// mockupStates maps every file under dir, by its relative path, to a hash of its
// exact content. What the system adds by itself, such as .DS_Store, is left out.
func mockupStates(dir string) (map[string]string, error) {
	files, err := walkFiles(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range files {
		rel, err := filepath.Rel(dir, f)
		if err != nil {
			return nil, err
		}
		if rel = filepath.ToSlash(rel); isSystemFile(rel) {
			continue
		}
		if out[rel], err = contentState(f); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// changedStates names the files that differ, or are in one only, sorted.
func changedStates(before, after map[string]string) []string {
	var out []string
	for f, state := range before {
		if after[f] != state {
			out = append(out, f)
		}
	}
	for f := range after {
		if _, was := before[f]; !was {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}
