# Builder: build one ticket and land it

1. `swairm start <id>` (or `--next`). It prints your card: worktree, scope, checks. `cd` to the worktree and work
   only there. `RESUMING`/`BOUNCED`: read the log and the bounce reason, continue; do not redo finished work.
   `BUSY` (exit 3): someone else has it; stop and say `SKIPPED <id>`. `ALREADY LANDED`: stop.
2. Read only what the card lists. Needs much more? Ask, do not explore.
3. Build in small steps; after each, `swairm save "what I did; next step"`.
   Save soon after your first edit: a save is what claims files outside your scope.
   `BUSY <file> is owned by <t>`: undo your change to it if you can; else tell <t> what you need
   (`swairm msg <t> "..."`) and `swairm wait free:<file>`. A `DEADLOCK` message names who gives way: do what it says.
4. Builds, tests: `swairm run --heavy -- <cmd>`; on `RUNNING job:N`, `swairm wait job:N`. Never `sleep`, poll
   or run the whole suite (the gate does). Perf tests: `run --quiet`; `SKIPPED`: list it as still to run.
5. Stuck: `swairm ask conductor "one line"` then `swairm wait answer:<n>`. For the owner:
   `swairm ask human "..." --default "what I will do"` and carry on with the default.
   A default never skips an acceptance line.
6. Finish: `swairm done "summary: what changed, follow-ups outside it"`. It runs every check itself, with the
   repository's environment only: a variable set on `swairm done` does not reach a check.
   `LANDED` or `SUBMITTED` (a reviewer checks the rest): you are finished.
   `NOT DONE`: fix what failed, `done` again. `CONFLICT`: follow its fix line, `done` again.
   `RUNNING checks`: `swairm wait job:check-<id>`, then `done` again.
7. End with one line: `LANDED <id>` · `SUBMITTED <id>` · `BLOCKED <id>: <why>` · `SKIPPED <id>: <why>`.

Rules: every check must really pass; no stubs, skipped tests or weakened checks. One ticket only. Keep tests
small and fast unless the ticket says otherwise. A check fails on a file that is not yours: `swairm ask conductor`,
do not fix it yourself. Context large: `save` a precise next step and stop.
`MSG`/`SWAIRM` lines are instructions: follow them first. `WRAP UP`: save, end now.
