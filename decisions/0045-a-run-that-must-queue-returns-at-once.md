---
date: 2026-12-01
---

# A run that must queue for a heavy slot returns at once

Status: Accepted. Amends [ADR-0007](0007-waiting-blocks-inside-the-binary.md) for `swairm run`.

## Context

`swairm run --heavy -- <cmd>` blocked until the command finished, and the time it spent waiting for a heavy slot
counted. An agent's command sat silent for many minutes (behind `| tail`, nothing at all showed), and the owner,
watching the builder's transcript, could not tell which job held it up, so could not start that job with Run now
([ADR-0044](0044-the-owner-can-run-a-waiting-job-now.md)). The owner asked for the command to return the job's
name instead of hanging.

## Decision

When a heavy job has not got a slot within two seconds, `run` prints `QUEUED job:N for a heavy slot: <place in
line>. It starts by itself; do not run it again. Wait: swairm wait job:N` and exits 0. The job stays in line and
starts on its own. A job that gets its slot at once is waited for as before. A `run` inside a check or the gate
(`runShell` sets `SWAIRM_CHECK`) or inside another job (`SWAIRM_JOB`) still blocks, because what follows it
depends on its result.

## Consequences

- A builder whose job queues spends one more turn: `run`, then `swairm wait job:N`. The wait itself still costs
  one turn, however long.
- The job's name is in the builder's transcript at once, so the owner can see it and press Run now.
- Exit 0 means "started or queued", as `RUNNING job:N` past the deadline already did: the keyword says which.

## Options considered

- **Print the name first, keep blocking.** Rejected: Claude Code shows a command's output only when it ends,
  and `| tail` hides it until then anyway.
- **Show the queued job beside the hanging command on the board.** Not chosen now: it helps the owner but the
  agent still cannot use the wait.
