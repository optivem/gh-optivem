# kickoff: continue the same Claude session for each round of mockup feedback

Status: accepted (2026-12-24), optivem/gh-optivem#629

- **Boundaries**: kickoff remembers the Claude session that made the mockups. The next feedback round continues that session, so the agent already knows the screens and reads again only what changed.
- **Fallback**: if the session can't be continued, kickoff says so and starts a new one, as today.
- **Limits**: the agent may still write only to the mockups, and to its replies.
- **Dependencies**: none new; gh optivem already continues Claude sessions elsewhere (`internal/atdd/humansession/ai.go`).
- **Test strategy**: the second round continues, the fallback is reported, starting over begins a new session.
