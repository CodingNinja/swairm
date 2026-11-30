---
date: 2026-11-29
---

# Waiting blocks inside the binary

Status: Accepted

## Context

Agents waited by polling. Subagents ran `sleep` 3,864 times, plus 8,040 calls to the kit's `job` command, which
also had the most errors (253, mostly usage mistakes). The owner called short polling cycles "insane token waste":
every return from a wait is a turn that reads the agent's whole context again.

## Decision

`swairm wait [--for MIN] <cond>...` blocks inside the binary until one condition holds or the deadline passes,
then prints one line ([wait.go](../internal/app/wait.go)). The deadline is 9 minutes by default, under Claude
Code's 10-minute command limit, and 55 minutes for agents the daemon starts
([machine.go](../internal/app/machine.go)). `swairm run -- <cmd>` runs a long command with its output in a log;
past the deadline it leaves the command running and prints `RUNNING job:N` ([job.go](../internal/app/job.go)).

## Consequences

- A wait costs one turn, however long it lasts.
- The role cards say never `sleep` and never poll.
- Live waits are recorded, so a ring of tickets waiting on each other is reported as a deadlock.
- A wait asked again after its deadline keeps the time it first began.

## Considered options

- One blocking command with a deadline. Chosen: it costs no tokens while it waits.
- Sleep and poll in the agent. Rejected: 3,864 sleeps and 8,040 job calls, each a turn that re-read the whole context.
