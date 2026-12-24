# kickoff --ui: pin comments on the mockups and see a reply to each

Status: accepted (2026-12-24), optivem/gh-optivem#627

- **Boundaries**: the local mockup server adds a small comment script to each HTML page as it serves it; the files in `docs/mockups` never change. The review page keeps the comment list.
- **Safety**: mockups stay on their own address and can't press Approve or Send. The review page accepts only comment text, position, page address and scroll position from them, and treats all of it as plain text.
- **Data**: each comment holds its page, element and text. Comments and the agent's replies are kept in kickoff's own working folder (`.gh-optivem/kickoff/`), so they survive a reload or a restart. If an element is gone after an update, its comment stays in the list without a pin.
- **Dependencies**: none new.
- **Test strategy**: comments, replies and refused messages over real local requests, with a fake agent.
