package kickoff

import (
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"path"
	"path/filepath"

	"github.com/optivem/gh-optivem/internal/spec"
)

// Repo-relative locations the kickoff flow reads and writes, in slash form.
const (
	ProductFile = "docs/product.md"
	// UseCasesDir is the default use cases folder, used when the project
	// config does not set use-cases-path (see Layout.UseCases).
	UseCasesDir  = "docs/use-cases"
	ProgressFile = projectconfig.ProgressPath
	// StoriesDraft is gitignored local run data: a folder per use case with the
	// drafts of its stories, which are validated before they become tickets.
	StoriesDraft = ".gh-optivem/kickoff/stories"
	// PrototypeSession remembers the Claude session that made the prototype, so the
	// next feedback round continues it. Local run data, never committed.
	PrototypeSession = ".gh-optivem/kickoff/prototype-session.json"
	// ChatFile holds the review page's chat about the prototype and the diagram: the user's
	// messages and the agent's replies. It is the only copy: "Commit and stop" commits this very
	// file, so git itself keeps an older version from replacing a newer one. It
	// is outside PrototypeDir, so it doesn't change what an approval covers, and
	// the approval of a step removes the messages about it.
	ChatFile = "gh-optivem-chat.json"
	// ChatAside keeps a version of ChatFile that an agent or
	// something else wrote while the agent ran.
	ChatAside = ".gh-optivem/kickoff/chat-aside.json"
	// AgentReplies is where the agent of a step writes its replies to the
	// messages of one round. It is read and removed after the round.
	AgentReplies = ".gh-optivem/kickoff/replies.json"
	// DescriptionDraft is the description of an existing system as its agent
	// drafted it, until the user added what the code can't tell.
	DescriptionDraft = ".gh-optivem/kickoff/description-draft.md"
	// mockupsUploads holds a zip the user picked on the review page, until it
	// was unpacked or refused.
	mockupsUploads = ".gh-optivem/kickoff/mockups-upload"
	// runDataDir holds the local run data above; runDataIgnore is the content
	// of its .gitignore.
	runDataDir    = ".gh-optivem/kickoff"
	runDataIgnore = "*\n"
	// StoryLabel marks every story ticket, so they can be told from the
	// project's other tickets. The name is from the time kickoff created them.
	StoryLabel = "kickoff"

	// sampleUseCaseName is the file name of the shop sample's use case
	// narrative inside the use cases folder. Its id (UC-001) would collide
	// with the user's first use case, so it is deleted before that one is
	// written. The user's own file can have this name too: sampleFileOrigin
	// tells them apart.
	sampleUseCaseName = "UC-001-place-order.md"

	// greetingSampleFolder is the greeting sample's use case folder inside the
	// use cases folder. The sample is kept, but renumbered
	// to renumberedSampleFolder (UC-000) before a use case is written, so the product's use cases start at
	// UC-001.
	greetingSampleFolder   = "UC-001-greet-user"
	renumberedSampleFolder = "UC-000-greet-user"

	// SystemTestDir holds the system tests whose criterion tags follow the
	// greeting sample's renumbering.
	SystemTestDir = "system-test"
)

// Layout resolves repo-relative kickoff paths against a repo root.
type Layout struct {
	Root string
	// UseCases is the repo-relative, slash-form use cases folder (the
	// project config's use-cases-path). Empty means UseCasesDir.
	UseCases string
}

// UseCasesRel returns the repo-relative, slash-form use cases folder.
func (l Layout) UseCasesRel() string {
	if l.UseCases != "" {
		return l.UseCases
	}
	return UseCasesDir
}

// DiagramFile returns the repo-relative, slash-form path of the use case
// diagram: spec.UseCaseDiagramFile inside the use cases folder, so it moves
// with use-cases-path.
func (l Layout) DiagramFile() string { return path.Join(l.UseCasesRel(), spec.UseCaseDiagramFile) }

// ContextFile returns the repo-relative, slash-form path of the system context,
// beside the use case diagram.
func (l Layout) ContextFile() string { return path.Join(l.UseCasesRel(), spec.SystemContextFile) }

// sampleUseCaseFile returns the repo-relative path of the shop sample's use
// case narrative.
func (l Layout) sampleUseCaseFile() string { return path.Join(l.UseCasesRel(), sampleUseCaseName) }

// Abs joins a slash-form repo-relative path onto the repo root.
func (l Layout) Abs(rel string) string { return filepath.Join(l.Root, filepath.FromSlash(rel)) }
