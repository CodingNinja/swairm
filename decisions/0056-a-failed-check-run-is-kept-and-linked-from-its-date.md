---
date: 2026-12-01
---

# A failed check run is kept, and linked from its date

Status: Accepted

## Context

The board said "a check failed" and nothing more: a check's log is run over by the next run, so why it failed was
only in the builder's own command output. The owner wants every failed run of a ticket's checks on record, why each
failed, and to reach it from the card, the card's timeline and the agent's transcript.

## Decision

- Each run of a ticket's check step that fails is one `CheckRun` on the ticket (`check_fails`): when, the commit, and
  each failed check with the last 30 lines (at most 2,500 bytes) of its output. The newest 12 are kept. A run that
  passes adds nothing. The results the board polls carry no output; the runs come with the one ticket opened.
- A failed run is a `checks failed` date whose note is each failed check's id, exit and last line.
- A date can link to the object it is about: `link: {kind, ref}`. The first kind is `check` (ref: the run's time in
  unix milliseconds). The board opens the kinds it knows from the card's timeline: a click on the dot opens the
  ticket at that run; the dot's popover says so. Other kinds can be added without changing the date's shape.
- The card has a button with the number of failed runs that opens the ticket at them, newest open. The agent's
  transcript shows each failed run during its life at its time, with Show output in place, and the same count.

## Consequences

- A ticket file grows by at most 12 runs of output; most tickets never fail a check.
- Tickets whose checks failed before this show their latest failed results as one run, with what the logs still
  hold.
- The popover is not clickable (it follows the pointer); the dot is.

## Options considered

- **A clickable popover.** Rejected: it would have to stay open while the pointer moves into it; clicking the dot
  is one step shorter.
- **Only the latest results' output.** Rejected: the owner wants each failed run, and a later run overwrites the log.
