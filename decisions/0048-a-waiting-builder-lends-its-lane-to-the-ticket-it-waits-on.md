---
date: 2026-12-01
---

# A waiting builder lends its lane to the ticket it waits on

Status: Accepted

Adds to the lanes the supervisor keeps full, and to how a ticket someone waits on starts first.

## Context

A ticket someone waits on already starts before other ready work, but only when a lane is free. In a live
swarm, every lane was held by a builder waiting on another ticket that had not started. The ticket they waited on,
a fix the whole board needed, sat ready for hours with no free lane, until the coordinator raised the lane count by
hand. A builder that waits does no work, so its lane was held for nothing.

## Decision

When every lane is busy, each builder waiting on another ticket that has not landed (`wait landed:<id>`,
`ticket:<id>`, `free:<path>`) lends its lane ([conduct.go](../internal/app/conduct.go) `fill`,
[wait.go](../internal/app/wait.go) `lentTo`):

- The supervisor may start up to one builder more than the lanes for each builder that waits this way.
- A builder started in a lent lane builds only a ticket a waiting builder waits on, or an unlanded dep of one. No
  other work starts beside the full lanes.
- While tickets are urgent, nothing is lent: urgent work keeps its own rule (one at once beside full lanes).
- The events log says when it happens: `LANE <id> starts beside the <n> full lanes`.
- `swairm start --next` run by hand is not limited.

## Consequences

- A chain of waits no longer stalls on a full board: what everyone waits for starts at once.
- More agents can run than the lane count, at most twice as many, and only while builders wait. Each waiting
  builder holds its context but uses no CPU or tokens while it waits.
- The coordinator no longer has to raise the lane count to break such a stall.

## Options considered

- **Count a waiting builder as not using a lane.** Rejected: any ready ticket could then take the lane, not only
  the one being waited on, and the board would run past its lanes on unrelated work.
- **Stop a waiting builder to free its lane.** Rejected: the builder loses its context and must start again once
  the ticket lands.
- **Leave it to the coordinator.** Rejected: it worked only after hours, and only when someone noticed.
