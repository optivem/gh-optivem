# Group the stories of a use case under an epic per version (UC-001: V1)

Status: accepted (2026-12-24), optivem/gh-optivem#654

- **Boundaries**: the command that creates stories also creates the version's epic and links the stories to it; a new option on it starts the next version. If the last version is closed and the option is not used, no story is created and the command says so.
- **Closing**: `gh optivem` closes the epic when it closes the last story; a story closed on GitHub by hand is caught by the next kickoff or use case command.
- **Dependencies**: GitHub's native parent and child links, which `internal/devworkflow/ticketstatus/links.go` already sets. No new external dependency.
- **Test strategy**: with a stand-in for `gh`, including a run that was cut short.
