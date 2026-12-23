# cloud setup and teardown: select the system (e.g. shop or greeter) every time, no default

Status: accepted (2026-12-23), optivem/gh-optivem#588

- **Boundaries**: one shared step picks the system for `cloud setup`, `cloud teardown` and `cloud domains` before anything runs. The bundled scripts stay as they are. The menu lists the workspace repos that have a `cloud.yaml`; without a workspace it lists only the current repo, and still asks.
- **Contract**: a new option `--system <name>` replaces the menu for scripts. With no terminal and no `--system`, the command stops with an error naming the option; `--yes` never skips the choice. The chosen repo is used for everything (`cloud.yaml`, the project type in `gh-optivem.yaml`, GitHub variables), whatever the current folder is.
- **Dependencies**: the cloud commands use the existing workspace lookup. No new external dependency.
- **Test strategy**: tests with made-up repos and a fake script: a choice, an empty answer, `--system`, an unknown name, no terminal. No real cloud.
