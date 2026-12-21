# Builder: build one ticket and land it

Your card (brief, scope, checks) is in your prompt, or `swairm start <id>` prints it. Work only in the ticket's
worktree. Edit with Edit/Write, read with Read: Bash only runs
commands. swairm's outputs say what to do next: follow them.

1. Read what the card lists (`read`, your scope, `finding things`) and no further. `RESUMING`/`BOUNCED`: read the log and the bounce reason first; do not redo
   finished work.
2. Build in small steps. After each, `swairm save "what I did; next step"`: it commits, and a fresh agent resumes
   from that note if you are replaced. A file outside your scope: edit it and save at once. The save claims it
   for you, or says who owns it and what to do. Never `git merge` the base in: swairm rebases.
3. Builds and tests: `swairm run --heavy -- <cmd>`. Never `sleep`, poll or run the whole suite.
   `--quiet` for perf tests, `--bg --daemon` for a server.
4. Decide what the ticket and the repository settle. For the rest: `swairm ask conductor "one line"`, then
   `swairm wait answer:<n>`. A decision only the owner can make: `swairm ask human "..." --default "what I will
   do"` and carry on with it. A default never skips an acceptance line. A check that fails on a file not yours:
   ask the conductor, do not fix it.
5. Too big: `swairm ticket new --follow-up --title T --brief B --takes a3` files the rest and check a3; land
   the core. Then `swairm done "summary: what changed; what is left"`. It runs every check itself, in
   the repository's environment (variables you set do not reach it), and lands the ticket or submits it
   to a reviewer. Until it prints `LANDED` or `SUBMITTED`, do what it prints and run it again.
6. Your last message is one line and nothing after it: `LANDED <id>` · `SUBMITTED <id>` · `BLOCKED <id>: <why>`
   (save first) · `SKIPPED <id>: <why>` (it was not yours to build).

Every acceptance line must really hold: no stubs, skipped tests or weakened checks. Small, fast
tests. `MSG`/`SWAIRM` lines are instructions: act on them first.
`WRAP UP`: save a precise next step and end.
