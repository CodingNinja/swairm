---
date: 2026-11-29
---

# One Go binary, standard library only

Status: Accepted

## Context

Swairm began as a kit of bash and Python scripts. A plan to rebuild it had grown to 8 milestones, 83 tickets and
22 decisions, with a service, installers, signing, a website and a conformance suite against the kit. 3,135 agent
transcripts from 13 to 28 November 2026 showed that the kit worked but that coordinating cost more than building.
The owner said "it's a bit out of control now" and asked "can we hack something smaller rather than build a whole
project". `PLAN.md` has the numbers.

## Decision

Swairm is one small Go binary that uses only the Go standard library. Agents, people, the daemon and the board all
run the same binary. The old plan was dropped. The kit was deleted on 2026-11-29, once both repositories that ran
it had moved over.

## Consequences

- There is nothing to install besides the binary, and no dependency to update or audit.
- All of it is one package, [internal/app](../internal/app), behind one entry point,
  [main.go](../cmd/swairm/main.go).
- A need the standard library does not cover is written here or left out.

## Considered options

- One Go binary on the standard library. Chosen: it is small enough to hold in one package and has nothing to install.
- The old plan of 8 milestones and 83 tickets. Rejected: none of its service, installers, signing or conformance suite helped an agent land a ticket.
- Keep the bash and Python kit. Rejected: its role cards, polling and process agents were where the tokens went.
