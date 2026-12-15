# Create a ticket

Before running `gh optivem implement`, create the GitHub issue it will work from. See the [README](../README.md) for the actual day-to-day workflow — creating a project and running the ATDD loop on it.

Create a ticket in your repository. It needs a description and Acceptance Criteria written as Gherkin scenarios — copy [optivem/shop#72](https://github.com/optivem/shop/issues/72) as a worked example of the shape the agents expect.

Nothing else to set up: `implement` reads the issue's native status from the repository named by `project.url` in your repo's `gh-optivem.yaml` (the top-level `project:` key, shaped `https://github.com/<owner>/<repo>`; `init` writes the scaffolded repository's URL), and moves it through the statuses itself. There is no Projects board to create or add the issue to.

Once the ticket is created, head back to the [README](../README.md) to run `gh optivem implement`.
