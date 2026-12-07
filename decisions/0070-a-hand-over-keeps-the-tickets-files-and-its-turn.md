---
date: 2026-12-07
---

# A hand-over keeps the ticket's files and its turn

Status: Accepted. Amends [0010](0010-agents-hand-over-at-150k-context.md).

## Context

A builder that reaches its context limit saves and ends, and a fresh one carries on
([0010](0010-agents-hand-over-at-150k-context.md)). The supervisor treated that ending like any other that did not
land the ticket: the ticket went back to ready with a back-off of two minutes, then four, then eight, and its file
locks were released, because a ticket that keeps failing must not hold others up.

A ticket that is ready owns no files. In one repository a review ticket was told to wrap up one command before
`swairm done`. Ten seconds after its builder ended, a ticket that had waited for one of its files started. By the
time its four-minute back-off was over it could not start, and three more tickets took its files in turn. It sat
ready for an hour, and the tickets that needed it landed waited with it. Nothing in the terminal said why.

## Decision

- A builder that ends after `WRAP UP`, by itself or stopped at `stop_context`, has handed its ticket over. That is
  the same work going on, not a failed try.
- The ticket goes back to ready with no back-off. Until its next builder starts it keeps its files, by its scope and
  by its locks, as a building ticket does, and it starts before any other ticket.
- The run still counts as one of the ticket's `max_tries`, so a ticket four agents could not finish is still put on
  hold to split or rewrite.
- If no builder takes it up for 30 minutes (the agents are off, or it cannot start), its files are free again.
- A change of its state by hand ends the hand-over.
- `swairm status` names each ready ticket that waits for files: the ticket that holds one, and the file.

A builder that ends in any other way is a failed try as before: back-off, and its files are free.

## Consequences

- The lane a hand-over frees goes back to the same ticket, ahead of a red base's fix and the focus. It was that
  ticket's lane a moment earlier.
- A ticket created while its parent is handed over cannot start on the parent's files. Leftover work is still best
  filed with `ticket new --follow-up`, which waits for the parent whatever its files.
- With the agents turned off, a handed-over ticket holds its files for up to 30 minutes against a start by hand.

## Options considered

- **Keep the files and the turn through a hand-over.** Chosen.
- **Only drop the back-off.** Rejected: the files were taken within ten seconds, before any back-off mattered.
- **Leave the ticket building with no builder.** Rejected: a building ticket with no builder is one whose builder
  went quiet, taken over only after `stale_minutes`.
- **Never count a hand-over as a try.** Rejected: a ticket that fills one context after another is too big, and
  `max_tries` is what sets it aside.
