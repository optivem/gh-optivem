package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/spec"
)

// Approval records one user approval: who approved, when, and the fingerprint
// of the approved content. Content edited after approval no longer matches the
// fingerprint, which sends that phase and every later one back for re-approval.
type Approval struct {
	By          string `yaml:"by"`
	At          string `yaml:"at"`
	Fingerprint string `yaml:"fingerprint"`
}

// Progress is the committed gh-optivem-progress.yaml. It stores the approvals
// and the number of the progress ticket; every other fact about progress is
// derived from the files.
type Progress struct {
	Approvals map[string]Approval `yaml:"approvals,omitempty"`
	// ExistingSystem is the user's answer to StartQuestion: whether the system is
	// there already. nil until they answered.
	ExistingSystem *bool `yaml:"existing-system,omitempty"`
	// ExistingUseCases are the use cases that were there at that answer, by UC-NNN
	// id. The diagram keeps them as they are.
	ExistingUseCases map[string]spec.ExistingUseCase `yaml:"existing-use-cases,omitempty"`
	// UseCasesToDraft says that the diagram is from before that answer, and its
	// agent has not completed it from the code yet.
	UseCasesToDraft bool `yaml:"use-cases-to-draft,omitempty"`
	// ExistingNotes say what that diagram held that can't be kept, until the
	// approval of the diagram.
	ExistingNotes []string `yaml:"existing-notes,omitempty"`
	// Description records the approval of docs/product.md under --no-commit.
	// Otherwise committing it is its approval, and nothing is stored.
	Description *Approval `yaml:"description,omitempty"`
	// DescriptionReopened records that the user went back to the description: it
	// needs approval also when its text is as it was.
	DescriptionReopened bool `yaml:"description-reopened,omitempty"`
	// FullPrototype is the user's choice whether to make the prototype: nil until
	// they made it, after the approval of the use case diagram.
	FullPrototype *bool `yaml:"full-prototype,omitempty"`
	// PrototypeGenerated records that the prototype is ready for approval: the
	// prototype agent has produced output, or the user wants their own used as
	// they are. It is stored rather than derived from docs/prototype, which also
	// holds the user's own mockups the agent still has to build on.
	PrototypeGenerated bool `yaml:"prototype-generated,omitempty"`
	// PrototypeByAgent records that the prototype agent made or changed the prototype,
	// also in a run that failed, so they must have RoutesFile. The user's own
	// prototype used as they are need none.
	PrototypeByAgent bool `yaml:"prototype-by-agent,omitempty"`
	// UseCasesByAgent records that RoutesFile was recognized in the user's own
	// mockups, so the agent may write it again. Without it the file is the user's.
	UseCasesByAgent bool `yaml:"use-cases-by-agent,omitempty"`
	// UseCaseDrafts holds, by UC-NNN id, the steps before the final narrative.
	UseCaseDrafts map[string]UseCaseDraft `yaml:"use-case-drafts,omitempty"`
	// BeforeMockups is the approved full prototype while mockups of use cases that
	// are not approved change it.
	BeforeMockups *ApprovedPrototype `yaml:"full-prototype-before-mockups,omitempty"`
	// UseCases holds the approval of each use case on its own, by its UC-NNN
	// id; its fingerprint covers only that use case's final narrative.
	UseCases map[string]Approval `yaml:"use-cases,omitempty"`
	// OldPrototype lists the use cases that are not approved and were written
	// from a prototype that was changed since. Approving one, or writing it
	// again, takes it off the list.
	OldPrototype []string `yaml:"use-cases-from-old-prototype,omitempty"`
	// Ticket is the ticket that shows the progress, as owner/repo#number.
	Ticket string `yaml:"progress-ticket,omitempty"`
}

// ProgressFileError says that ProgressFile is there and this version can't use
// it: it can't be parsed, or has an entry this version doesn't know.
type ProgressFileError struct{ Reason string }

func (e ProgressFileError) Error() string {
	return fmt.Sprintf("%s doesn't fit this version of gh optivem: %s. Correct the file, or remove it to approve the steps again.", ProgressFile, e.Reason)
}

// LoadProgress reads the progress file. A missing file is an empty Progress;
// any other read or parse failure is returned.
func LoadProgress(l Layout) (*Progress, error) {
	data, err := os.ReadFile(l.Abs(ProgressFile))
	if errors.Is(err, fs.ErrNotExist) {
		return &Progress{Approvals: map[string]Approval{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", ProgressFile, err)
	}
	var p Progress
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, ProgressFileError{err.Error()}
	}
	if p.Approvals == nil {
		p.Approvals = map[string]Approval{}
	}
	for k := range p.Approvals {
		if k == legacyUseCases { // kept until every use case has its own
			continue
		}
		if ph, err := ParsePhase(k); err != nil || !NeedsApproval(ph) {
			return nil, ProgressFileError{fmt.Sprintf("%q is not an approval phase (valid: %s)", k, joinPhases(approvalPhases))}
		}
	}
	for id := range p.UseCases {
		if !useCaseIDRe.MatchString(id) {
			return nil, ProgressFileError{fmt.Sprintf("%q under use-cases is not a use case id (UC-NNN)", id)}
		}
	}
	for id := range p.ExistingUseCases {
		if !useCaseIDRe.MatchString(id) {
			return nil, ProgressFileError{fmt.Sprintf("%q under existing-use-cases is not a use case id (UC-NNN)", id)}
		}
	}
	for id := range p.UseCaseDrafts {
		if !useCaseIDRe.MatchString(id) {
			return nil, ProgressFileError{fmt.Sprintf("%q under use-case-drafts is not a use case id (UC-NNN)", id)}
		}
	}
	return &p, nil
}

// Save writes the progress file, or removes it when no approval remains.
func (p *Progress) Save(l Layout) error {
	path := l.Abs(ProgressFile)
	if len(p.Approvals) == 0 && p.ExistingSystem == nil && p.FullPrototype == nil && !p.PrototypeGenerated && !p.PrototypeByAgent && p.Description == nil && !p.DescriptionReopened && len(p.UseCases) == 0 && len(p.UseCaseDrafts) == 0 && p.BeforeMockups == nil && len(p.OldPrototype) == 0 && p.Ticket == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", ProgressFile, err)
		}
		return nil
	}
	data, err := yaml.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode %s: %w", ProgressFile, err)
	}
	header := "# Kickoff approvals recorded by `gh optivem kickoff`. Committed on purpose.\n# Editing approved content makes the matching phase (and every later one) need re-approval.\n"
	if err := replaceFile(path, append([]byte(header), data...)); err != nil {
		return fmt.Errorf("write %s: %w", ProgressFile, err)
	}
	return nil
}

// replaceFile writes a temporary file next to path and renames it into place,
// so a failed write leaves the old file as it was.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Chmod(0o644), tmp.Close())
	if err == nil {
		err = renameOver(tmp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

// replaceWait is how long renameOver waits for a reader.
var replaceWait = 2 * time.Second

// renameOver renames a file onto path. Windows refuses that while a program has
// path open, and the review page reads the files as kickoff saves them, so it
// waits until the reader is done.
func renameOver(from, path string) error {
	for deadline := time.Now().Add(replaceWait); ; time.Sleep(10 * time.Millisecond) {
		err := os.Rename(from, path)
		if err == nil || !openElsewhere(err) || time.Now().After(deadline) {
			return err
		}
	}
}

// openElsewhere reports whether err can come from a program that has the file
// open: ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION.
func openElsewhere(err error) bool {
	var code syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &code) && (code == 5 || code == 32)
}

// useCaseApproval returns the recorded approval of the use case, nil when there
// is none, and whether its narrative (a repo-relative file) is still as it was
// approved.
func (p *Progress) useCaseApproval(l Layout, id, file string) (*Approval, bool, error) {
	a, ok := p.UseCases[id]
	if !ok {
		return nil, false, nil
	}
	fp, err := hashFiles(l, []string{l.Abs(file)})
	return &a, err == nil && fp == a.Fingerprint, err
}

// ApproveUseCase records an approval of the use case's narrative as it is now.
// An approval over all use cases that no longer holds goes once every use case
// has its own.
func (p *Progress) ApproveUseCase(l Layout, id, file, by string, now time.Time) error {
	fp, err := hashFiles(l, []string{l.Abs(file)})
	if err != nil {
		return err
	}
	p.setUseCase(id, Approval{By: by, At: now.UTC().Format(time.RFC3339), Fingerprint: fp})
	if _, ok := p.Approvals[legacyUseCases]; !ok {
		return nil
	}
	files, err := narrativeFiles(l)
	if err != nil {
		return err
	}
	for _, f := range files {
		rel := l.narrativeRel(f)
		if _, ok, err := p.useCaseApproval(l, narrativeID(rel), rel); err != nil || !ok {
			return err
		}
	}
	delete(p.Approvals, legacyUseCases)
	return nil
}

func (p *Progress) setUseCase(id string, a Approval) {
	if p.UseCases == nil {
		p.UseCases = map[string]Approval{}
	}
	p.UseCases[id] = a
	p.clearOldPrototype(id)
}

func (p *Progress) clearOldPrototype(id string) {
	p.OldPrototype = slices.DeleteFunc(p.OldPrototype, func(old string) bool { return old == id })
}

// markOldPrototype notes every written use case that is not approved as made
// from a prototype that was changed since.
func (p *Progress) markOldPrototype(l Layout) error {
	files, err := narrativeFiles(l)
	if err != nil {
		return err
	}
	for _, f := range files {
		rel := l.narrativeRel(f)
		id := narrativeID(rel)
		if _, ok, err := p.useCaseApproval(l, id, rel); err != nil {
			return err
		} else if !ok && !slices.Contains(p.OldPrototype, id) {
			p.OldPrototype = append(p.OldPrototype, id)
		}
	}
	return nil
}

// kickoffApprovalGone says why kickoff's one approval over all use cases does
// not count for a use case without an approval of its own; "" when there is no
// such approval. One that still holds was already split.
func (p *Progress) kickoffApprovalGone() string {
	a, ok := p.Approvals[legacyUseCases]
	if !ok {
		return ""
	}
	return fmt.Sprintf("kickoff's approval of the use cases by %s at %s no longer counts, because files changed since", a.By, a.At)
}

// splitUseCases turns an earlier kickoff's one approval over all use cases,
// while it still holds, into an approval of each: a later change to one use
// case then leaves the others approved. It reports whether it did.
func (p *Progress) splitUseCases(l Layout) (bool, error) {
	all, ok := p.Approvals[legacyUseCases]
	if !ok {
		return false, nil
	}
	files, err := narrativeFiles(l)
	if err != nil || len(files) == 0 {
		return false, err
	}
	if fp, err := legacyUseCasesFingerprint(l); err != nil || fp != all.Fingerprint {
		return false, err
	}
	for _, f := range files {
		rel := l.narrativeRel(f)
		id := narrativeID(rel)
		if _, ok, err := p.useCaseApproval(l, id, rel); err != nil {
			return false, err
		} else if ok {
			continue
		}
		fp, err := hashFiles(l, []string{f})
		if err != nil {
			return false, err
		}
		p.setUseCase(id, Approval{By: all.By, At: all.At, Fingerprint: fp})
	}
	delete(p.Approvals, legacyUseCases)
	return true, nil
}

// Approve records an approval of ph over the current content.
func (p *Progress) Approve(l Layout, ph Phase, by string, now time.Time) error {
	if !NeedsApproval(ph) {
		return fmt.Errorf("phase %s has no approval", ph)
	}
	fp, err := Fingerprint(l, ph)
	if err != nil {
		return err
	}
	p.Approvals[string(ph)] = Approval{By: by, At: now.UTC().Format(time.RFC3339), Fingerprint: fp}
	return nil
}

// ApproveDescription records an approval of the current docs/product.md.
func (p *Progress) ApproveDescription(l Layout, by string, now time.Time) error {
	fp, err := hashFiles(l, []string{l.Abs(ProductFile)})
	if err != nil {
		return err
	}
	p.Description = &Approval{By: by, At: now.UTC().Format(time.RFC3339), Fingerprint: fp}
	return nil
}

// Approved is the recorded approval of a phase that is done, or nil when none
// is recorded: a committed description is approved by its commit.
func (p *Progress) Approved(l Layout, ph Phase) (*Approval, error) {
	if ph == PhaseDescription {
		if ok, err := p.descriptionApproved(l); err != nil || !ok {
			return nil, err
		}
		return p.Description, nil
	}
	if a, ok := p.Approvals[string(ph)]; ok {
		return &a, nil
	}
	return nil, nil
}

// descriptionApproved reports whether docs/product.md is still as it was when
// its approval was recorded.
func (p *Progress) descriptionApproved(l Layout) (bool, error) {
	if p.Description == nil {
		return false, nil
	}
	fp, err := hashFiles(l, []string{l.Abs(ProductFile)})
	return err == nil && fp == p.Description.Fingerprint, err
}

// stillApproved reports whether the output of an approval phase is there and as
// it was when it was approved.
func (p *Progress) stillApproved(l Layout, ph Phase) (bool, error) {
	a, ok := p.Approvals[string(ph)]
	if !ok {
		return false, nil
	}
	made, err := HasPrototype(l)
	if ph != PhasePrototype {
		made, err = fileExists(l.Abs(ReviewFiles(l, ph)[0]))
	}
	if err != nil || !made {
		return false, err
	}
	fp, err := Fingerprint(l, ph)
	return err == nil && fp == a.Fingerprint, err
}

// chooseFullPrototype records whether the user wants the prototype.
func (p *Progress) chooseFullPrototype(l Layout, yes bool) error {
	if p.FullPrototype != nil && *p.FullPrototype == yes {
		return nil
	}
	p.FullPrototype = &yes
	return p.Save(l)
}

// withNewPrototype is the progress after a new prototype took the place of none or
// of the old one: it needs approval again. The approved steps before it stay, and
// so do the use cases: their approvals hold as long as their files are the same.
func (p *Progress) withNewPrototype(l Layout, ready bool) (Progress, error) {
	full := true
	next := Progress{Approvals: map[string]Approval{}, FullPrototype: &full, Description: p.Description, DescriptionReopened: p.DescriptionReopened, PrototypeGenerated: ready,
		UseCases: maps.Clone(p.UseCases), UseCaseDrafts: p.draftsWithoutMockups(), OldPrototype: slices.Clone(p.OldPrototype), Ticket: p.Ticket,
		ExistingSystem: p.ExistingSystem, ExistingUseCases: p.ExistingUseCases, UseCasesToDraft: p.UseCasesToDraft, ExistingNotes: p.ExistingNotes}
	for _, stays := range []string{legacyUseCases, string(PhaseContext), string(PhaseDiagram)} {
		if a, ok := p.Approvals[stays]; ok {
			next.Approvals[stays] = a
		}
	}
	return next, next.markOldPrototype(l)
}

// Invalidate drops the approval of ph and of every later approval phase. The
// use cases are not kickoff's: their approvals stay.
func (p *Progress) Invalidate(ph Phase) {
	delete(p.Approvals, string(ph))
	for _, later := range laterApprovalPhases(ph) {
		delete(p.Approvals, string(later))
	}
}
