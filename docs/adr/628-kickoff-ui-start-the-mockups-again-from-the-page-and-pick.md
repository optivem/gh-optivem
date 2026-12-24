# kickoff --ui: start the mockups again from the page, and pick your own zip with Browse

Status: accepted (2026-12-24), optivem/gh-optivem#628

- **Boundaries**: the button uses the same start-over steps as the terminal command, with the same list of files to delete and the same confirmation. Nothing is built twice.
- **Browse**: the browser's normal file dialog, for one `.zip`. It is sent only to the local kickoff server, saved in a temporary folder, checked with today's zip rules (size limit, no links, no paths outside the folder), and then removed.
- **Safety**: a bad zip is refused before anything is deleted. The upload needs the page's secret, like every other action.
- **Dependencies**: none new.
- **Test strategy**: good, refused and too large zips, and answering no to the deletion.
