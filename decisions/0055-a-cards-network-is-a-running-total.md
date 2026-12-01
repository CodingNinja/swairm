---
date: 2026-12-01
---

# A card's network is a running total

Status: Accepted. Amends [ADR-0053](0053-network-use-is-measured-with-nettop.md).

## Context

ADR-0053 showed network as KB per second everywhere. On a ticket's card, a job's card and a running command, the
rate is zero most of the time and spikes for a few seconds: it never says how much a builder fetched. The owner
asked for the amount instead.

## Decision

A ticket's card (its agent, everything the agent started and its ticket's running jobs), a job's card, the Jobs
summary and a running command in a transcript show what their processes sent and received so far
([netsample.go](../internal/app/netsample.go), `netTotal`). nettop already counts each process's bytes since its
first socket; the daemon keeps each process's latest count in a tally for that card, so a process that ended still
counts and a reused pid adds to the total. The machine's meter in the header and what makes it up stay a rate:
they are the machine now, as Activity Monitor's network graph is.

## Consequences

- A process that starts and ends between two reports, 15 seconds apart, is still not counted.
- The tallies live in the daemon's memory and go after 30 minutes unasked. A daemon restart keeps only what running
  processes count, so a card's total can drop after a deploy.

## Options considered

- **Add up rate times time.** Rejected: it counts the same 15 seconds again each time the board asks, and nettop's
  counts are already totals.
