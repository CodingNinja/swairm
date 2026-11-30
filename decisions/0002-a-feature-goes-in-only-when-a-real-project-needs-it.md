---
date: 2026-11-29
---

# A feature goes in only when a real project needs it

Status: Accepted

## Context

The old plan listed features nobody had needed yet. The transcripts showed that many of the kit's commands were
rarely or never used: `screen`, `quiet`, `deps-link`, `warnings`, `stubs`, `backup`, `clean-caches`, `reap`,
`workflow`, `peek`, `steward-digest`, `config`, `doctor`, `checkin`. The owner had said "this was meant to be a
simple tool to help agents communicate".

## Decision

`PLAN.md` is the whole scope, and it is kept basic. A feature goes in only when a real project needs it. An idea
that is not in goes to `IDEAS.md` with one line of evidence and when to look at it again. What was cut is listed
under "Out of scope" in `PLAN.md`, and any of it comes back the same way.

## Consequences

- A request that no repository has needed yet is written down, not built.
- An idea is built when its evidence shows up again, so `IDEAS.md` records where and when it was seen.
- The scope stays small enough for one session to hold.

## Considered options

- Build only what a real project has needed. Chosen: the kit's unused commands and the old plan's unused parts show what building ahead costs.
- Build features ahead of need, as the old plan did. Rejected: none of them helped an agent land a ticket.
