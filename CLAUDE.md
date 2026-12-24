# gh-optivem: rules for Claude

## No backward compatibility

- Don't care about backward compatibility with earlier versions of `gh optivem`: its commands, options, file formats and the projects made with them. Change or remove them directly: no fallback for old files, no migration, no option kept only because it existed before, and no "still works with an earlier version" line in a ticket's Done when, a design or a test.
- What a current command still writes or reads is not backward compatibility: when a format changes, change every command that uses it.
- Never ask about it or offer it as an option.

Why: nobody else depends on an earlier version yet, so compatibility code is only cost (2026-12-24).
