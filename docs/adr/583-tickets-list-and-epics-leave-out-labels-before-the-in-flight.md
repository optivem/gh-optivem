# tickets list and epics: leave out labels before the in-flight epic is picked

Status: accepted (2026-12-22), optivem/gh-optivem#583

- **Boundaries**: `gh optivem tickets list` and `tickets epics` get a repeatable `--ignore-label <label>` option (case-insensitive). The filtering happens in the ticket-status package (`internal/devworkflow/ticketstatus`), before the in-flight epic is picked and before the epic counts, also in `--json`. Nothing else changes.
- **Dependencies**: none new. The claude-skills plugin can later pass its `ignoreLabels` setting through.
- **Test strategy**: unit tests in the ticket-status package with a stubbed GitHub reader: an ignored epic, an ignored sub-issue in progress, and no option (output unchanged).
