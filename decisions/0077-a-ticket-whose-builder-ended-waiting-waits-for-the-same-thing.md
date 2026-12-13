---
date: 2026-12-14
---

# A ticket whose builder ended waiting waits for the same thing

Status: Accepted.

## Context

A builder that cannot go on until another ticket lands, or until a file another ticket holds is free, waits in
`swairm wait`. When that wait runs long, the builder (or whoever runs the swarm) saves and ends it `BLOCKED`, so the
lane goes to other work. Swairm treated that end as a failed try: the ticket went back open with a two-minute
back-off, a new builder started on it, re-read the ticket and went straight back to the same wait. In one swarm, two
tickets did this for over two hours each, holding two of six lanes while a priority-1 fix for a red base could not
start. The same end counted towards `max_tries`, so a ticket that waited long enough would have ended on hold for
something that was never its own fault.

The scope check that keeps a ready ticket off files a building ticket owns had a second fault: it compared globs by
the text before their first wildcard, so `apps/*/config/steps/*.yaml` overlapped every file under `apps/`. The fix
ticket was held back for files the other ticket never touched.

## Decision

- When a builder ends, swairm looks for a `swairm wait` it had not finished: one cut off when it ended, or one that
  ended unmet (at its deadline, or woken by a message) in the last ten minutes (`waits/<ticket>.last`). Its
  `landed:`, `free:`, `answer:` and `job:` conditions that still do not hold go on the ticket as `awaits`. A new
  builder cannot get past those any sooner.
- Such a ticket goes back open with no try counted and no back-off. `start --next` skips it until one of the
  conditions holds, and `swairm start <id>` refuses it without `--force`. Starting it clears `awaits`.
- While it waits, it counts as a waiter everywhere a live wait does: status's `waiting:` line, the board's waiting
  pill, the awaited tickets that start first, and the deadlock check.
- Scope entries overlap when they may name a common file, compared a directory at a time. A plain segment meets a
  glob segment it matches. Two glob segments meet unless the text before or after their wildcards differs. `**`
  meets anything from there on. An entry that ends first may name a directory holding the other.

## Consequences

- A lane is not spent re-waiting for work that cannot move. The work it waited on is ranked as awaited, so it
  starts sooner.
- A builder that ends within ten minutes of an unmet wait for an unrelated reason also leaves its ticket waiting.
  The wait was on real work, so the ticket starts once that work moves. `start --force` starts it at once.
- A `ticket:` wait (any change of state) is not carried over, because the state it started from is not kept.
- Scope overlap still errs towards overlap where it cannot tell, such as two character classes.

## Considered options

- Turn the builder's `wait landed:` into a dep. Rejected: deps are the plan, and a `free:` wait has no ticket to
  depend on once the file is free.
- Have the builder record what it waits on when it ends. Rejected: it depends on every builder doing it, and swairm
  already knows from its own wait records.
- Match two globs exactly. Rejected: segment-by-segment matching catches the real cases without a glob
  intersection algorithm.
