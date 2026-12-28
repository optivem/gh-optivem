[![gh Commit Stage](https://github.com/optivem/gh-optivem/actions/workflows/gh-commit-stage.yml/badge.svg)](https://github.com/optivem/gh-optivem/actions/workflows/gh-commit-stage.yml)
[![gh Acceptance Stage](https://github.com/optivem/gh-optivem/actions/workflows/gh-acceptance-stage.yml/badge.svg)](https://github.com/optivem/gh-optivem/actions/workflows/gh-acceptance-stage.yml)
[![gh Release Stage](https://github.com/optivem/gh-optivem/actions/workflows/gh-release-stage.yml/badge.svg)](https://github.com/optivem/gh-optivem/actions/workflows/gh-release-stage.yml)

# gh-optivem

`gh-optivem` is a command line tool that helps you implement software in a reliable way using ATDD & AI.

# Why gh-optivem

I originally hand-rolled this as a single AI agent that owned the entire ATDD process end to end. It decided for itself when to run each step — and would sometimes skip straight to writing implementation code without ever writing the acceptance test it was meant to be red against first. It also ran up about $1,000 in extra usage on top of my Claude Pro plan, because nothing stopped it from re-exploring the whole codebase at every step. gh-optivem exists to fix both problems.

### What you get

1. **Ship AI-generated code you can trust, faster.** A fixed, auditable process — not an agent's own judgment — drives every change, with a human reviewing and approving before anything merges. ATDD discipline catches defects early, and narrow per-step context stops rework loops that eat into velocity.
2. **Full traceability from ticket to commit.** Every acceptance criterion maps to a test, every step lands as its own reviewed commit, and the GitHub board status updates itself — you always know exactly what shipped and why.
3. **Token-cost-optimized by design, and fully visible.** Each step runs in a narrow, focused context instead of handing an agent the whole ticket at once, which keeps token usage down — and per-agent, per-run cost accounting shows exactly what AI work costs as it happens, not as a line item you have to explain after the fact.
4. **Scales across teams and stacks, on your existing GitHub workflow.** One CLI to install; everything it drives — repos, boards, PRs, CI — is what your org already uses. Slice a ticket across API/UI/mobile teams and mix languages per tier without asking anyone to change how they work.
5. **One methodology, centrally maintained.** Update how every project on your team does ATDD with a single command — no per-repo drift to chase down as your repo count grows.

# Setup

One-time, before your first project: install `gh`, `gh-optivem` itself and your local tooling (`environment setup` does the latter), then set your credentials. Full walkthrough: **[docs/setup.md](docs/setup.md)**.

```bash
gh extension install optivem/gh-optivem
gh optivem environment setup
claude plugin marketplace add optivem/claude-skills
claude plugin install optivem@claude-skills
```

# Create your project

## Generate your project

`gh optivem init` creates your GitHub repository, applies the project template, sets up the pipeline and waits for it to pass.

Run it with your project's values. Which language flags you pass depends on `--arch`.

**Multitier** — separate `backend/` and `frontend/` trees, each with its own language:

```bash
gh optivem init --owner <owner> --repo <repo> --system-name "<system-name>" --repo-strategy <repo-strategy> --arch multitier --backend-lang <backend-lang> --frontend-lang <frontend-lang> --test-lang <test-lang>
```

**Monolith** — a single `system/` tree in one language, so there is no separate frontend flag:

```bash
gh optivem init --owner <owner> --repo <repo> --system-name "<system-name>" --repo-strategy <repo-strategy> --arch monolith --monolith-lang <monolith-lang> --test-lang <test-lang>
```

Either way, `--test-lang` is independent of the system language(s), and `--repo-strategy` works with both architectures.

Run `gh optivem init --help` for the full, current flag list and defaults, or see [docs/cli-reference.md](docs/cli-reference.md#scaffolding-init) for flag details plus how they interact.

For example:

```bash
gh optivem init --owner valentinajemuovic --repo book-shop --system-name "Book Shop" --repo-strategy monorepo --arch multitier --backend-lang dotnet --frontend-lang typescript --test-lang java
```

**Already have the repository?** By default `init` refuses to touch an existing repo. Pass `--overwrite` to scaffold into it: new files are added, files that clash with the template are replaced, and existing remote resources (environments, labels, variables, SonarCloud projects) are reused. `init` prints a preview of exactly what would change and asks for confirmation before writing; the scaffold is pushed straight to the default branch, which must be `main`. Run `gh optivem init --overwrite --dry-run ...` first to see the preview and exit without writing anything (add `--verbose` for full diffs). `--yes` skips the confirmation prompt only; it never implies `--overwrite`.

**Expect this to run for a long time** — `init` watches the generated pipelines on GitHub Actions until they go green, which takes tens of minutes, printing a heartbeat every 5 minutes. Leave it running until it reports success; interrupting it stops the watching, not the pipeline.

**Cloud stages need one-time setup.** The commit stage and the Docker Compose acceptance gates run out of the box. The cloud acceptance stage (`acceptance-stage.yml`, which creates the release candidates), QA (`qa-stage.yml`, `qa-signoff.yml`) and production (`prod-stage.yml`) deploy to Google Cloud Run, and `init` skips verifying them until the repo has the GCP variables. The scaffold's README "Pipeline" section explains the split. To set them up, follow [docs/cloud-setup.md](docs/cloud-setup.md): it uses `gh optivem cloud setup` / `gh optivem cloud teardown`, which run the GCP setup scripts gh-optivem bundles, so your repo carries no copy of them. It needs a GCP billing account and a Neon account, and costs about $0 a month with a billing kill-switch.

## Clone project repository

Clone your new repository to work on it locally:

```bash
gh repo clone valentinajemuovic/book-shop
cd book-shop
```

*With `--repo-strategy multirepo`, `init` creates several repositories — clone them all side by side in the same parent directory, so the cross-repo commands can find them (they act on the current repo by default; pass `--workspace` to operate on every repo of a `*.code-workspace` file).*

# Build your own product (kickoff)

`init` leaves a repo that runs green on the greeter sample. If you are building your own product rather than adapting the sample, `gh optivem kickoff` takes you from an idea to a use case diagram before any code, and `gh optivem use-case` goes on from there, one use case at a time. The path is:

`init` → describe → system context → use case diagram → (optional) full prototype → use case by use case: write it, create its stories, build them

Kickoff is one command that you re-run: it reads what is already done and continues at the next phase. Run it in your own terminal, from the root of your cloned repo.

It opens a page in your browser, where you review each step, send feedback and approve (see [the review page](#the-review-page) below). To answer the same questions in the terminal instead, run `gh optivem kickoff --no-ui`. If the page doesn't open in your browser, kickoff says why and goes on in the terminal.

**1. Start and describe your product**

```bash
gh optivem kickoff
```

It first asks once: **new product or existing system?** The steps and the review are the same for both. For an existing system, the first drafts come from its code: the description, the system context, the use cases, and later the narratives. Kickoff then asks you only what the code can't tell: why the system exists and what is out of scope. Use cases that are there already are marked as existing and keep their number, title, priority and dependencies.

For a new product it asks for a short, informal description:

- **Product name**: filled in with the `system-name` from `gh-optivem.yaml`. Another name is saved only in the description.
- **What is it, and what problem does it solve?**
- **Who uses it, and what do they want to achieve?** At least one kind of user, each with an informal goal, not with use cases.
- **What is out of scope?** You can leave this one empty.

For example, for the book shop:

> - **Product name**: Page Turner
> - **What is it, and what problem does it solve?** An online shop for a small independent bookstore. Currently, orders come in by phone and email, which is time-consuming.
> - **Who uses it, and what do they want to achieve?** *Customer*: finds a book, orders it and sees what they ordered before. *Shop owner*: keeps books, prices and stock up to date.
> - **What is out of scope?** Online payments, discounts and reviews.

Do you already have the idea as one text, such as a transcript? Give it with `--description-file idea.txt`: it is kept as it is, and the questions are skipped.

The description is saved in `docs/product.md`, and kickoff shows it to you. On the page you can still change the answers before you press **Approve**. In the terminal, answer `y` to approve it, or press Enter to stop, edit the file and run `gh optivem kickoff --no-ui` again.

Before you approve any step, kickoff lists the files that approving will commit. Approving commits them, with no second question. It never commits anything you haven't approved, and it never pushes. If you prefer to make the commits yourself, run `gh optivem kickoff --no-commit`: it only records your approvals.

**2. Review the system context**

An agent reads your description and lists who uses the product and which external systems it needs, such as a payment provider. It starts from the users in your description, and says which ones it added or left out. Kickoff draws a diagram from the two lists: your product as one box, with its users and the external systems around it. Check both in `docs/use-cases/system-context.md`: a missing one is cheapest to add now. Approve it, or say what to change.

The later steps take the names from these lists. When the use case diagram or the prototype names somebody who isn't there, kickoff tells you and doesn't let you approve it: add the name with `gh optivem kickoff --redo system-context`, or have it changed.

**3. Review the use case diagram**

The agent derives the list of use cases from your description and the system context: for each one its area of the product, who starts it, and which external systems it needs. Kickoff draws a diagram of each area from that list, so the two always match. Check both in `docs/use-cases/use-cases.md`. Then approve it on the page, or send feedback in the chat. In the terminal you answer this question:

```text
What do you think of the use case diagram?
  y            approve it, commit it and go to the next step
  any text     tell the agent what to change, then review again
  Enter        stop for now and continue later
>
```

- `y` (or `yes`) approves the diagram, commits it and goes on to the next step.
- Any text is feedback in plain language: type it straight after the `>`, e.g. `add a use case for returning a book`. The agent changes the list and kickoff asks again, as often as you like. A bare `ok`, `n` or `no` is not feedback: kickoff asks again.
- Enter stops, so you can review later. Run `gh optivem kickoff --no-ui` again to come back to the same question.

To change something, tell the agent or change the list: a change made in a diagram is replaced.

**4. Make a full prototype (optional)**

When the diagram is approved, kickoff asks whether to make a full prototype of every screen, for example to show a client the whole product early. Answer no, and kickoff is done and names the first use case to go on with. To add one later, run `gh optivem kickoff --redo prototype`.

If you want one, kickoff asks whether you already have mockups of your own. If you do, give it the folder or `.zip` file, and choose whether to use them exactly as they are or let an agent build on them.

Unless you use your own mockups exactly as they are, an agent builds a dynamic HTML prototype, which takes a few minutes. It is a throwaway prototype to agree on the screens, not the start of the product. When it stops, open `docs/prototype/index.html` in a browser and try the product as each kind of user: what you enter is saved in your browser and shows up on the other screens. `docs/prototype/screens.html` lists every screen, including the error and empty states. It is one prototype in which each screen exists once. The agent also lists the approved use cases of each kind of user in `docs/prototype/use-cases.json`, each with its route: the screens and what is clicked on each. On the page you can follow a use case click by click, with the next click marked in yellow, so you notice what is missing. All screens share one style (colours, fonts, spacing and common parts such as buttons and forms), which the agent checks before you review them. Approve it like the diagram, or say what to change.

If you use your own mockups exactly as they are, no agent changes them. An agent only reads them and lists the use cases it recognizes in `docs/prototype/use-cases.json`, so on the page you can follow those too. A click on a part without an `id`, or on an image, is then named in words instead of marked in yellow. If it recognizes none, kickoff says why: approve the mockups without the list, or answer `r` (**Try again** on the page) to let it look again.

**5. Write one use case and its stories**

Do this just before you build the use case, with its number from the diagram:

```bash
gh optivem use-case UC-001
```

You approve the use case three times, on the review page. First comes a short narrative: the goal, the main steps and what can go wrong, with no screens. Then comes a mockup of only its screens, added to the prototype in `docs/prototype/`; a use case that changes no screen skips it. Last comes the final narrative in `docs/use-cases/`, written from both, with its `UC-NNN.M` acceptance criteria. Check the criteria closely, because the tests are built from them. Each time, approve it or ask for a change.

Then, in the terminal, it writes the stories of that use case, one per slice, shows them, and asks before it creates them as tickets in your repo. Each names the criteria it covers. Stop whenever you like: the same command continues where it stopped. The approvals and the stories are also separate commands:

```bash
gh optivem use-case narrative UC-001   # the three approvals of the use case
gh optivem use-case stories UC-001     # write its stories and create the tickets
```

On GitHub the stories are grouped under an epic for the first version of the use case, like `UC-001 Place Order: V1`, which closes with its last story. To extend the use case later, start the next version with `gh optivem use-case UC-001 --feedback "..." --next-version`.

See [One use case at a time](docs/cli-reference.md#one-use-case-at-a-time-use-case) and [Versions of a use case](docs/cli-reference.md#versions-of-a-use-case).

**6. Push**

The commits from the earlier steps are only on your computer until you push them:

```bash
git push
```

**7. Build the stories**

Build them one at a time, in the order they were listed, as described in [Implement a ticket](#implement-a-ticket):

```bash
gh optivem implement <issue>
```

Then go on with the next use case, as in step 5.

In a project with a GitHub tracker, kickoff also shows its four steps on one ticket, so you can see from the board or your phone how far it is. See [kickoff in the CLI reference](docs/cli-reference.md#your-own-product-kickoff).

Useful at any point:

```bash
gh optivem kickoff                 # go on at the next step; with every step approved, look at them or change them
gh optivem kickoff --no-ui         # the same questions in the terminal
gh optivem kickoff --existing-system   # draft from the code of the system you have, and keep its use cases
gh optivem kickoff --status        # show progress
gh optivem kickoff --redo system-context   # change the users or the external systems
gh optivem kickoff --redo prototype   # make or improve the full prototype
gh optivem kickoff --redo prototype --from-scratch   # delete the prototype and start again, or switch to your own
```

Starting from scratch lists every file it will delete, points out the ones git can't restore, and asks first. The system context and the use case diagram stay approved. Use cases you already wrote are left as they are, and kickoff names them so you can check them.

#### The review page

The page looks the same at every step: on the left what there is to look at (the system context, the use cases of the diagram, or the prototype by kind of user), in the middle its content, on the right a chat with the agent, and at the bottom the project, the branch and whether the agent works. The description has no chat, because no agent writes it: you edit it in the middle. Only these panels scroll, and you can drag the edge of the chat to make it wider. Click a step at the top to open it, at any time, and click it again to see its history in this run: the agent runs, your messages, approvals, commits and errors.

To ask for a change, write in the chat and press Enter (Shift+Enter starts a new line). To say which part you mean, click it in the prototype or the diagram first; Ctrl+click adds more parts. Without a part, the message is about the whole page. In a prototype, switch with **Try it** and **Point at it**, or Ctrl+I, between using the prototype and pointing at it. You can write on while the agent works: it picks up your message during its work when it can, and otherwise in its next run. Until the agent has read a message you can take it back. Esc, or the stop button, stops the agent and keeps your message. If the agent fails, the chat shows why, with **Try again**.

When you are satisfied, press **Approve** at the top. It lists the files it commits and asks once more; nothing is pushed.

To save unfinished work in git, open **Stop or start again** at the top and choose **Commit and stop**, at any step after the description. It lists the files, commits them without an approval, and ends the command. Your messages and the agent's replies are committed too, also text you did not send yet, so in a public repo anyone can read them; the approval removes them from the files, but not from the git history. To continue on another computer, run `git push` here, get the commits there, and run `gh optivem kickoff` again. **Stop for now** in the same menu commits nothing.

To throw the prototype away and begin again, or to switch to your own, choose **Start the prototype again** in that menu, at the prototype or when every step is approved. Without a full prototype the entry is **Add a full prototype**. The page lists the files it will delete, marks the ones git can't restore, and asks first; you can go back at every question, and nothing is changed until you answered the last one. For your own mockups, **Browse** picks a `.zip` file. Zip a folder first, or give it with `--mockups` when you start kickoff.

Kickoff doesn't close after the last approval. Open a step at the top to look at it, or change it: send a message at the system context, the diagram or the prototype, or edit the description and press **Change the description**. The page first says which steps you have to approve again, and reopens them once you confirm. The agents don't change the later steps by themselves: ask for a change where they no longer fit. Use cases you already wrote stay as they are. When you are done, choose **Close kickoff** in the menu. Come back at any time, also months later, with `gh optivem kickoff`: with every step approved it opens this page, runs no agent and changes no file.

To begin from the start, choose **Redo everything** in the menu. It lists the files it will delete (the system context, the diagram, the prototype and your messages), marks the ones git can't restore, and asks first. The description stays for you to edit, and use cases you already wrote are not touched.

Kickoff's page ends at the diagram, or at the full prototype if you make one. `gh optivem use-case` opens the same page for one use case; its stories are approved in the terminal. Leave the command running while you use it. The page is served only on your computer. You can close it or stop the command at any time: approved steps are kept, and the same command continues at the same step.

The approvals are always yours: `--auto` never approves for you. The greeting sample stays: `use-case` renumbers it from UC-001 to UC-000 before your first use case is written, so your use cases start at UC-001. Once your first story is green, remove it with `gh optivem kickoff remove-sample` when you no longer need it as a reference. All phases, flags and files are in [docs/cli-reference.md](docs/cli-reference.md#your-own-product-kickoff).

# Baseline a legacy system (characterize)

For an existing system with few or no acceptance tests, `gh optivem characterize` writes a baseline before you change anything: tests that pin what the system does today, use case by use case, without touching the system code.

```bash
gh optivem characterize
```

It starts from the use cases you approved: `gh optivem kickoff --existing-system` lists them with their priorities, and `gh optivem use-case UC-001` takes one up to its final narrative. Each run then takes the approved use case with the highest priority that has no tests yet (one it depends on goes first), writes its tests until they pass against the running system, and opens a pull request with them. Merge it and run the command again for the next one. A use case without an approved final narrative is refused, and the message names the command to run first.

After every commit the run checks that no system code changed and no test assertion was removed, and halts if either did. Details in [docs/cli-reference.md](docs/cli-reference.md#legacy-baseline-characterize).

# ATDD AI Implementation

Setup and creating your project are one-offs. From here on, `gh optivem implement` is the day-to-day verb: it takes one GitHub issue — a User Story with Acceptance Criteria — and walks it through the ATDD pipeline, dispatching an AI agent at each step and running the real build, system, and test commands in between.

The pipeline follows the double-loop red-green-refactor cycle. Unless a step says otherwise, each step follows the same pattern: **AI writes · Human reviews · Commit**.

**RED** — write failing acceptance tests, DSL, and drivers:

Acceptance Tests are written at the product level — independent of UI/API/Mobile, and independent of teams.

```mermaid
flowchart TD
    A["<b>Write Acceptance Tests</b>"]
    B{"DSL Interface Changed?"}
    C["<b>Implement DSL</b>"]
    D{"External System Driver Interface Changed?"}
    E["<b>Implement External-System Drivers</b><br/><i> (using Contract Tests)</i>"]
    F{"System Driver Interface Changed?"}
    G["<b>Implement System Drivers</b>"]
    Z(("RED DONE"))

    A --> B
    B -->|Yes| C
    B -->|No| Z
    C --> D
    D -->|Yes| E
    D -->|No| F
    E --> F
    F -->|Yes| G
    F -->|No| Z
    G --> Z

    classDef step fill:#DAD1F7,stroke:#1a1a1a,stroke-width:2px,color:#1a1a1a
    class A,B,C,D,E,F,G,Z step
```

**GREEN** — implement, build, start, and verify the system:

```mermaid
flowchart TD
    A["<b>Implement System Changes</b>"]
    B["<b>Build the System</b>"]
    C["<b>Start the System</b>"]
    D["<b>Verify Tests Pass</b>"]
    Z(("GREEN DONE"))

    A --> B --> C --> D --> Z

    classDef step fill:#A9E8C7,stroke:#1a1a1a,stroke-width:2px,color:#1a1a1a
    class A,B,C,D,Z step
```

**REFACTOR** — refactor system and tests, then verify and commit:

AI and human decide together whether refactoring is needed; if so, AI refactors and human reviews.

```mermaid
flowchart TD
    A["<b>Refactor System / Tests</b>"]
    B["<b>Verify Tests Pass</b>"]
    Z(("REFACTOR DONE"))

    A --> B --> Z

    classDef step fill:#AED9F7,stroke:#1a1a1a,stroke-width:2px,color:#1a1a1a
    class A,B,Z step
```

The above is the short workflow. The full workflow is here: [docs/process-diagram.md](https://github.com/optivem/gh-optivem/blob/main/docs/process-diagram.md).

## Implement a ticket

First, create a ticket in your repository: **[docs/create-ticket.md](docs/create-ticket.md)**.

The ATDD and runner commands work on any repo that meets a small contract (`gh-optivem.yaml`, `systems.yaml` and its compose file, `tests.yaml`, optionally a `spec:` section and use cases, and a board: the repository's native issue statuses, or a markdown board directory). It is listed in **[docs/repo-contract.md](docs/repo-contract.md)**; `gh optivem doctor` reports what your repo is missing.

Then, from your project's repo root — `56` is an example, use your actual issue number:

```bash
gh optivem implement 56
```

If you approved a prototype in kickoff (`docs/prototype/`), new screens are built from it: the story decides what a screen does, the prototype how it looks. See [Implement a ticket](docs/cli-reference.md#implement-a-ticket).

Every confirmation prompts by default. For an unattended run, opt into `--auto` and pick how much human approval to keep:

```bash
gh optivem --auto implement 56 --headless                           # truly autonomous: prompt only on human-tier sites (STOPs, fix-agents, release)
gh optivem --auto --confirm=system-commit implement 56 --headless   # narrower: still confirm every commit
gh optivem --auto --confirm=system-agent implement 56 --headless    # narrower still: also confirm every production-agent dispatch
gh optivem --auto --confirm=command implement 56 --headless         # narrowest: confirm everything except cheap build/test commands
```

`--confirm=<tier>` sets the auto-approve floor: that tier and everything above it still prompts, everything below auto-yeses. Tiers, low to high stakes:

| Tier | Covers |
|---|---|
| `command` | execute-command workflow nodes (compile / build / start / test run). Cheap, no AI cost, no global state mutation. |
| `system-agent` | execute-agent for production code (`implement-*`, `update-*`, `refactor-system`). AI cost; produces reviewable diffs. |
| `test-agent` | execute-agent for tests (`write-*-tests`, `refactor-tests`) and for the business needs preparation (`find-open-questions`) and the acceptance criteria draft (`draft-acceptance-criteria`). Tests-as-contract — ranked above `system-agent` because broken tests mask regressions. |
| `system-commit` | commit node after a production-agent phase. Persistent git write. |
| `test-commit` | commit node after a test-agent phase. Persistent git write of the test contract. |
| `human` | fix-`*` agents, the business needs discovery and acceptance criteria review sessions, workflow STOP nodes, release. Top tier — always prompts, cannot be auto-yes'd at any reachable floor. |

Default when `--auto` is set and `--confirm` is omitted: `human`. See [Auto-approve](docs/cli-reference.md#auto-approve) for env-var overrides and more detail.

Several sessions or agents on one machine share one local Docker stack. `gh optivem system-test run` and `gh optivem system start` / `stop` / `clean` therefore take a lock per stack (per compose project), so a second one fails at once naming the command that holds it; add `--wait` to queue behind it instead. No wrapper script with its own lock file is needed. See [Stack lock](docs/cli-reference.md#stack-lock). A story worktree (`git worktree add`) gets a stack of its own, with its own compose project names and host ports, so two stories run their system tests at the same time; see [One stack per checkout](docs/cli-reference.md#one-stack-per-checkout).

## Stories, use cases and the merge step

Two artifacts, two roles. The **use cases** (`docs/use-cases/`) hold a narrative, the business rules and the `UC-NNN.M` acceptance criteria of behaviour not built yet. A **story** is an increment: a change request with Gherkin scenarios, living on the ticket.

Before ATDD builds a story, `implement` runs a **merge** step that folds the story into the use cases. The merge is one-way and one-time: only the use cases are edited, never the story, and the acceptance tests are then written against the merged `UC-NNN.M` criteria. Bugs and tasks skip the merge.

- **Behaviour change**: the `use-case-merger` agent proposes the narrative edit and the new or changed `UC-NNN.M` lines, and you approve the diff. This approval is `test-agent` tier, so `--auto` runs the merge unattended and you review the use case change in its commit. A repo with no use cases yet gets its first `UC-NNN` file this way.
- **No-op merge**: if the story has at least one scenario and every scenario names an existing criterion, the merge is skipped with no agent and no approval. Name the criterion with a `@UC-001.4` tag on the scenario (a comment line above it, the title or the steps also work). Stories generated by `kickoff` carry their ids this way.
- **Consistency check**: the run fails if a scenario contradicts an existing criterion, a scenario maps to no criterion, or the merged use cases do not validate.

Once a story's acceptance tests are green, `implement` deletes the story's criteria from the use cases and commits the deletion. A criterion and its test say the same thing, and only the test is guaranteed current because it must pass, so the tagged tests are the spec of built behaviour from then on. `gh optivem spec generate` renders them back as readable Gherkin per use case when a PO or customer needs to read them (stdout, or `--out <file>`; never committed). A later story that changes the behaviour adds the criterion back under the same id, and the acceptance-test writer edits the test with that tag.

# Spec-coverage gate

`gh optivem spec` turns use-case markdown (acceptance criteria with stable IDs like `UC-001.3`) and JUnit XML test results into a per-criterion lifecycle (Planned, In progress, Verified, Failing, Waived) and a "spec coverage" number, and can gate a pipeline on it. Tests link to criteria by tag (`@Tag("UC-001.3")`); the gate reads only the markdown and the XML. The convention is in [docs/spec-gate/convention.md](docs/spec-gate/convention.md).

```bash
gh optivem spec validate                      # check the use-case markdown only
gh optivem spec status                        # show states and coverage, never fails on the verdict
gh optivem spec check --mode lenient          # blocks on validation errors and Failing
gh optivem spec check --mode strict --threshold 95 --html spec-report.html   # also blocks on any criterion not Verified and coverage below the threshold
gh optivem spec generate --out criteria.feature   # render the criteria of built behaviour from the tagged tests
```

A scaffolded repo runs no permanent strict check per pipeline stage: the criteria are checked inside the story (see [docs/tbd.md](docs/tbd.md#spec-gating-inside-the-story)). Exit codes: `0` pass, `1` gate failed, `2` usage or configuration error. Configuration lives in the `spec:` section of the gh-optivem config (`-c`, default `gh-optivem.yaml`). See [docs/cli-reference.md](docs/cli-reference.md#spec-coverage-gate-spec) for flags.

# Reference

## Everything else

See the [full CLI reference](docs/cli-reference.md) — credentials, every `init` flag, the `implement` flags and team-handoff slices, the system and test runners, cross-repo ops, and cleanup.

## Upgrade

```bash
gh extension upgrade optivem
```

## Uninstall

```bash
gh extension remove optivem
```

## Support

Something went wrong? [Open an issue](https://github.com/optivem/gh-optivem/issues).

## Maintainer

Maintained by Valentina Jemuović at Optivem — [GitHub](https://github.com/valentinajemuovic) · [LinkedIn](https://www.linkedin.com/in/valentinajemuovic/).

## License

[AGPL-3.0](LICENSE) © Optivem

gh-optivem is free to use, including for commercial purposes. If you modify the source and distribute it, or run a modified version as a network service, AGPL-3.0 requires you to release the modified source under the same license. If you want to modify or embed gh-optivem in a proprietary product without that obligation, a commercial license is available — [open an issue](https://github.com/optivem/gh-optivem/issues) or contact Optivem to discuss.

Repos that `gh optivem init` generates are yours, under the license you pick with `--license`; AGPL-3.0 covers gh-optivem itself, not its output.
