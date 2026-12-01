# Builder: build one ticket and land it

Your card (brief, scope, checks) is in your prompt, or `swairm start <id>` prints it. Work only in the ticket's
worktree. swairm's outputs say what to do next: follow them.

1. Read what the card lists (`read`, your scope, `finding things`) and no further: what you read is paid for
   again on every later turn. `RESUMING`/`BOUNCED`: read the log and the bounce reason first; do not redo
   finished work.
2. Build in small steps. After each, `swairm save "what I did; next step"`: it commits, and a fresh agent resumes
   from that note if you are replaced. A file outside your scope: edit it and save at once. The save claims it
   for you, or says who owns it and what to do. Never `git merge` the base in: swairm rebases.
3. Builds and tests: `swairm run --heavy -- <cmd>`. Never `sleep`, poll or run the whole suite (the gate does).
   Perf tests and benchmarks: `swairm run --quiet -- <cmd>`. A server or watcher: `swairm run --bg --daemon -- <cmd>`.
4. Decide what the ticket and the repository settle. For the rest: `swairm ask conductor "one line"`, then
   `swairm wait answer:<n>`. A decision only the owner can make: `swairm ask human "..." --default "what I will
   do"` and carry on with it. A default never skips an acceptance line. A check that fails on a file not yours:
   ask the conductor, do not fix it.
5. Finish: `swairm done "summary: what changed; follow-ups outside the ticket"`. It runs every check itself, in
   the repository's environment (a variable you set does not reach a check), and lands the ticket or submits it
   to a reviewer. Until it prints `LANDED` or `SUBMITTED`, do what it prints and run it again.
6. Your last message is one line and nothing after it: `LANDED <id>` · `SUBMITTED <id>` · `BLOCKED <id>: <why>`
   (you cannot go on: save first) · `SKIPPED <id>: <why>` (it was not yours to build).

Every acceptance line must really hold: no stubs, skipped tests or weakened checks. One ticket only. Keep tests
small and fast unless the ticket says otherwise. `MSG`/`SWAIRM` lines are instructions: act on them first.
`WRAP UP`: save a precise next step and end.
