---
date: 2026-11-30
---

# Tickets keep landing while the base is red

Status: Accepted

## Context

When the gate finds the base red, the tickets that broke it have already landed and other tickets are still being
built. Swairm could stop landings until the base is green again.

## Decision

A red base does not stop landings. The gate files a priority-1 fix ticket that names the landings since the last
green, and tells everyone to keep building ([gate.go](../internal/app/gate.go)). The fix ticket's jobs and the
gate's own run go first in their repository's line for a heavy slot ([job.go](../internal/app/job.go)).

## Consequences

- The swarm keeps its pace while the fix is built.
- More landings can pile onto a red base, so the fix has to be quick: it is priority 1 and first in line.
- A long red base is the conductor's to sort out through the fix ticket, not a reason to block landings.

## Considered options

- Keep landing and put a priority-1 fix first in line. Chosen: one broken test does not stop unrelated work.
- Refuse landings while the base is red. Rejected: it slows every landing for as long as the base stays red.
