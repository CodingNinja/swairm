---
date: 2026-12-07
---

# A builder told to wrap up is not told to hurry

Status: Accepted. Amends [ADR-0050](0050-a-ticket-held-back-hurries-what-holds-it.md).

## Context

A builder that reaches its context limit is told `WRAP UP`: save a precise next step and end now
([0010](0010-agents-hand-over-at-150k-context.md)). The hurry rule (ADR-0043, ADR-0050, ADR-0061) knew nothing of
that. A builder two minutes into its hand-over was told `HURRY focused` as well: write the core change, stop
writing tests, file the rest as follow-ups. It could do none of that, it was ending, and the message cost it a turn
with a full context. The owner asked for it to stop.

## Decision

A building ticket whose builder has been told to wrap up is told neither `HURRY` nor `BLOCKING`
([hurry.go](../internal/app/hurry.go)). Nothing is recorded as told, so once that builder has ended, the message
goes to the ticket as it would have, and the builder that takes over reads it.

## Consequences

- A hand-over is not interrupted. The ticket held up waits no longer than it would have: the builder was ending
  anyway.
- The builder that takes over hears the hurry at its start, with the wait's full length, because the ticket has
  been building for more than ten minutes.

## Options considered

- **Skip the builder that is wrapping up and tell the next one.** Chosen.
- **Tell it anyway.** Rejected: it can act on neither part of the message.
- **Record it as told and put it on the next builder's card.** Rejected: a second path for one message; the
  ticket's inbox already reaches the next builder.
