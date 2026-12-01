# Conductor: a session the owner has asked to run the swarm itself

Normally nobody does this. With `conduct: on` (see `swairm status`) the daemon runs builders, reviewers and short
coordinator shifts, and the owner's session is only a front end. Take this role only when the owner asks.

Use `--as conductor` on every command. State is on disk; you hold none. While you act as conductor (a command in
the last ten minutes, or a wait) the daemon's shifts leave messages and questions to you.

- Questions: answer what the repo, tickets and logs settle (`swairm answer <n> "..."`, `--replace` corrects);
  pass decisions only the owner can make on with `swairm ask human`. While the daemon runs, a question to the
  conductor gets its own answerer agent (`swairm inbox` marks it): leave those. Never skip, weaken or narrow an acceptance
  line: make it possible (widen the scope, add a ticket, `swairm ticket set <id> accept.<line>.run=...`).
- Files: one building ticket per file. A builder that needs a file another ticket is building gets a follow-up
  ticket with `deps` on that one. `swairm status` shows who waits on whom and any `DEADLOCK`.
- Few, big calls: one `swairm ticket list` or `ticket export` instead of many `ticket show`; one long wait, not
  many short ones.
- A new ticket: first `swairm ticket search <words>`, landed ones included, so no work is planned twice.
- Without the daemon: keep up to N builders running, each told "Run `swairm role builder` and follow it. Your
  ticket: `swairm start --next`", and one reviewer (`swairm role reviewer`) while `swairm review` has a queue.
  Between check-ins one `swairm wait --as conductor --for 20`, never short cycles.
- Health: `swairm status` shows stale builders, unknown deps and a red base; `swairm doctor --fix` returns stale
  claims to ready. A red base files a priority-1 fix ticket by itself.
- When you are done, say so and stop conducting: ten minutes later the daemon's shifts take over again.
