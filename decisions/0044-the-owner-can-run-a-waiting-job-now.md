---
date: 2026-12-01
---

# The owner can run a waiting job now, past the heavy slots

Status: Accepted. Adds an exception to [ADR-0017](0017-three-heavy-jobs-per-machine.md).

## Context

A heavy job waits for one of the machine's slots, however much the owner needs its result. The owner asked to be
able to start a waiting job right away, from the board or with a swairm command, even when no slot is free.

## Decision

A job waiting for a heavy slot has a Run now button on the board's Jobs, and `swairm run --now <name>` does the
same from the owner's own session. The process waiting for the slot has not started the command yet, so it is
stopped and the job started again as it was (name, command, directory, environment, owner), marked `now`: it takes
no slot. The board and `swairm jobs` say so, and whoever waits for the job waits for the new process. An agent's
`run --now` is refused.

## Consequences

- While such a job runs the machine runs one heavy job more than `heavy_slots`. It holds no slot, so the next free
  slot still goes to whoever waits next, and fair sharing between repositories does not count it.
- It also passes a `heavy_alone` wait: the owner asked for it now.
- It works on a job queued before swairm was updated: that waiting process runs the old binary and would never
  look for a signal. (A first version left a mark file for the waiting process to find; jobs queued before the
  deploy never saw it.)
- A restarted job (Restart on the board) waits for a slot again.

## Options considered

- **Let agents use it too.** Rejected: every builder in a hurry would skip the line, and the slots would mean nothing.
- **Give it the next free slot first.** Rejected: the owner asked for now, not next.
- **A mark file the waiting process looks for.** Rejected: it needs the waiting process to be new enough to look.
- **Take a slot from a running job.** Rejected: it would have to stop someone else's build.
