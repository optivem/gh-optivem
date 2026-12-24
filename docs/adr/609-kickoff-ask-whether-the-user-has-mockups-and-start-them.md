# kickoff: ask whether the user has mockups, and start them again from scratch

Status: accepted (2026-12-24), optivem/gh-optivem#609

- **Boundaries**: only `internal/kickoff`, its command file and the mockup agent's instructions change. One question ("Do you already have mockups?") is used in both places: at the mockup step and after starting over. The user's folder or zip is checked before anything is deleted, and answering no to the deletion changes nothing.
- **Safety**: deletes only inside `docs/mockups` and points out files never committed to git, because they can't be restored. Without a terminal nothing is asked: every choice has a flag, and deleting needs an explicit yes.
- **Dependencies**: nothing new; zip files are read with Go's standard library.
- **Test strategy**: unit tests in `internal/kickoff` with a fake agent: each answer, starting over with generated and with own mockups, a wrong folder, a good and a refused zip, and no terminal.
