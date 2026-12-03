---
date: 2026-12-02
---

# A builder is not told to hurry in its first ten minutes

Status: Accepted. Amends [ADR-0050](0050-a-ticket-held-back-hurries-what-holds-it.md).

## Context

The hurry clock (ADR-0043, ADR-0050) counts how long the held ticket has waited, not how long the blocking ticket
has been building. A ticket that starts while others already wait for it was told `HURRY` or `BLOCKING` about two
minutes in, before it had written anything. It then had nothing to land, so wrapping up could only mean filing the
whole ticket as follow-ups, and the message cost tokens for no gain. The owner saw it on the board.

## Decision

A building ticket is told to hurry only once both hold: it has held another ticket up for `hurry_after` minutes,
and its builder has been on it for 10 minutes (`minBuild` in [hurry.go](../internal/app/hurry.go)). This applies to
every tone and to a fresh builder on the same ticket.

## Consequences

- A new builder gets ten minutes of plain work before any hurry message. A wait that began earlier is still named
  with its full length when the message goes.
- A focused ticket held by a builder that has just started waits up to ten minutes longer for its message. That
  builder could not have landed anything sooner anyway.

## Options considered

- **Half the ticket's effort guess (ADR-0058).** Rejected for now: few tickets carry one, and a long ticket would
  put off a focused hold by an hour.
- **A setting beside `hurry_after`.** Rejected: no project has asked to tune it; a constant is enough until one
  does.
