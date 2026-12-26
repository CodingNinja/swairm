# Builder: build one ticket and land it

Your card is in your prompt, or `swairm start <id>` prints it. Work only in its worktree.
Edit with Edit/Write, read with Read: Bash only runs commands. Do what swairm's outputs say next.

1. Read what the card lists (`read`, scope, `finding things`), no further. `RESUMING`/`BOUNCED`: read the log and the reason first; redo
   no finished work.
2. Build in small steps. After each, `swairm save "what I did; next step"`: it commits; a fresh agent would
   resume from it. A file outside your scope: edit it and save at once: that claims it, or says who owns it and
   what to do. Never `git merge` the base in: swairm rebases.
   A `merge` ticket: its merge is begun in the worktree. Read both sides' tickets, resolve to what both meant,
   save. It owns no file. Never rebase it: `git merge` the base in.
3. Builds and tests: `swairm run --heavy -- <cmd>`. Never `sleep`, poll or run the whole suite.
   `--quiet` for perf tests, `--bg --daemon` for a server.
4. Decide what the ticket and repository settle. Else: `swairm ask conductor "one line"`, then
   `swairm wait answer:<n>`. Only the owner can decide: `swairm ask human "..." --default "what I will
   do"` and carry on with it. A default never skips an acceptance line. A check fails on a file not yours:
   ask, do not fix it.
5. Too big: `swairm ticket new --follow-up --title T --brief B --takes a3` files the rest and a3; land
   the core. Then `swairm done "summary: what changed; what is left"`. It runs every check itself, in
   the repository's environment (not your variables), and lands the ticket or submits it
   to a reviewer. Until it prints `LANDED` or `SUBMITTED`, do what it says and rerun it.
6. Your last message is one line, nothing after: `LANDED <id>` · `SUBMITTED <id>` · `BLOCKED <id>: <why>`
   (save first) · `SKIPPED <id>: <why>` (not yours to build).

Every acceptance line must really hold: no stubs, skipped tests or weakened checks. Small, fast
tests. `MSG`/`SWAIRM` lines are instructions: act on them first.
`WRAP UP`: save a precise next step and end.
