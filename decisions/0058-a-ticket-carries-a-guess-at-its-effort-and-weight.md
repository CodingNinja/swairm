---
date: 2026-12-01
---

# A ticket carries a guess at its effort and weight

Status: Accepted

## Context

Builders start one per lane (three by default), whatever the tickets are. Many tickets are small: a docs fix, a
one-file change, a test. When the machine is quiet, several small, light tickets could run beside the full lanes
and the project would finish sooner. To do that later, swairm needs to know, before a ticket starts, roughly how
long it takes and how hard it works the machine. The owner asked for both fields now and the scheduling noted for
later.

## Decision

- Two optional keys on a ticket, set by the planner with `ticket new --effort --weight`, `ticket set` or in an
  imported file:
  - `effort`: how long it should take to build, as a duration (`20m`, `2h`; a bare number is minutes). Written in
    whole minutes (`1h30m`).
  - `weight`: the load it puts on the machine (CPU, memory, network): `light`, `medium` or `heavy`.
- Neither is required, and nothing reads them yet. A value that is not a duration, or not one of the three
  weights, is refused, so a scheduler can trust them later.
- The planner card asks for them when the planner can guess.

## Consequences

- Scheduling by them is an idea in IDEAS.md, not built.
- Tickets written before this have neither; some repositories use their own `size` key, which stays theirs.

## Options considered

- **A ticket's own key, with no checking.** Rejected: values would come in many forms (`S`, `small`, `3`), and a
  scheduler could not read them.
- **One size key for both.** Rejected: a long ticket can be light (writing docs) and a short one heavy (a full
  build); scheduling needs both.
- **Weight as numbers or per resource (CPU, memory, network apart).** Rejected for now: a planner cannot guess that
  finely before the work exists; three words are enough to tell a light ticket from a heavy one.
