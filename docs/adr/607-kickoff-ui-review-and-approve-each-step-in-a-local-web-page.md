# kickoff --ui: review and approve each step in a local web page

Status: accepted (2026-12-24), optivem/gh-optivem#607

- **Boundaries**: kickoff's flow (`internal/kickoff`) asks one reviewer interface for its answer: approve, feedback or stop. The terminal is one implementation, the page another. The flow, the approvals and the commits stay in one place and know nothing about web pages. The server and the page live in their own package.
- **Safety**: the server listens only on this computer (localhost), on a random free port, and accepts actions only with a secret made for that run, so no other website can approve for the user. Mockups contain scripts, so they are served from a separate address (origin) and can't press the buttons.
- **Dependencies**: the page's package depends on kickoff, never the other way round. No new external library: Go's standard web server, with the page embedded in the binary.
- **Test strategy**: approve, feedback, a failed agent and resuming are tested over real local HTTP requests with a fake agent. The terminal's existing tests stay unchanged.
