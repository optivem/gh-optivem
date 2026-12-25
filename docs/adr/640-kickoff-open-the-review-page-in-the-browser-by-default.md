# kickoff: open the review page in the browser by default, with --no-ui for the terminal

Status: accepted (2026-12-24), optivem/gh-optivem#640

- **Boundaries**: the kickoff command alone picks page or terminal, from the options and the terminal check. The page only reports that the browser did not open; the command then goes on in the terminal at the same step.
- **A browser that did not open**: the opener fails, or the page is not loaded within about 10 seconds.
- **Options**: new `--no-ui`. `--ui` stays only for its own uses: opening the page with `--feedback`, and printing the address when no browser can open. Without a terminal no browser opens, because nobody can answer.
- **Dependencies**: none new.
- **Test strategy**: the choice for each combination of options, and the fallback, with a stand-in browser and terminal; no real browser.
