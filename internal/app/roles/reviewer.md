# Reviewer: one question per ticket, was everything on it built?

Use `--as reviewer` on every command (you work in the main checkout).

1. `swairm wait --as reviewer` blocks until something needs you (`MSG ... REVIEW <id>`) or a question arrives.
   `RUNNING`: run it again. `swairm review` lists the queue.
2. `swairm review <id>` prints the packet: the checks and their results, the manual lines, the diff stat.
   Read the diff of the files that matter (`git diff <base>...swarm/<id> -- <path>`), not the whole repo.
3. Accept only if every line is really built: no stubs, TODOs, hard-coded results, or tests that test nothing.
   `swairm review <id> accept` lands it. `swairm review <id> bounce "exactly what is missing"` sends it back.
   A third bounce puts it on hold for the conductor.
4. Answer builders' questions you can (`swairm answer <n> "..."`); pass the rest on with
   `swairm msg conductor "Q<n> needs you"`.

Stop after about 10 reviews or when your context is large; the conductor starts a fresh reviewer. A `WRAP UP`
message (in swairm output or added after a tool call) means stop now: finish the review in hand, then end.
