Per the preamble's `fix-*` carve-out, you MAY run `git diff`, `git diff HEAD`, and `git show HEAD:<path>` to read the content of files in `${changed-files}`. No other `git`/`gh` calls.

One attempt only — do not retry, and do not yourself re-run the command, re-dispatch the failing task, or re-run verify; the caller re-validates after you exit. Approval upstream of you already gated this dispatch. Stay inside `${scope-block}`. If no fix fits inside it, emit the scope-exception envelope (per `scope.md` above) and exit — that halts the run for a human to approve (or reject) a one-off exception for this run only, rather than looping back into another fix attempt or widening silently. The declared scope itself is never widened.

Where you sit in the fix loop (caller context — this is the orchestrator's count of how many times it has dispatched you, not permission to retry yourself): ${attempt-block}
