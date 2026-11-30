---
date: 2026-11-30
---

# Stuck work: plain rules first, then a short investigator

Status: Accepted

## Context

A builder blocked in `swairm run`, `done` or `wait` is heard from every second, so it never goes stale and nothing
looks wrong while a job hangs or a wait never ends. Two tickets once ran the same large build at once. One run was
already known to be useless, the machine swapped, every agent looked blocked for most of an hour, and nothing in
swairm noticed.

## Decision

Every 30 seconds the supervisor checks three plain rules on building tickets, with no model
([stuck.go](../internal/app/stuck.go)):

- a job of the ticket has run 30 minutes, not counting its wait for a heavy slot, and never a job whose name
  matches `stuck.servers`;
- the ticket has waited 30 minutes for something other than a landing or a job;
- nothing was saved for 60 minutes with no job or wait running.

Only for a ticket that trips a rule does it start a short investigator agent, with one tool and a small model
(`agent_models.investigator`). The investigator may only stop a useless, duplicate or hung job or message the
builder, and it ends with `fixed: ...` or `not fixed: ...`. The owner is notified of what was not fixed, and of a
wait for an answer at once, with no agent.

## Consequences

- Watching costs no tokens; a model runs only for a ticket that already looks stuck.
- What was looked at is left alone for two hours, and `swairm status` shows it as `SUSPECT`.
- At most three investigators run at once, and each is stopped after 15 minutes.
- The `stuck` setting changes the limits, and `-1` turns a rule off.

## Considered options

- Plain rules, and an agent only for a ticket that trips one. Chosen: the common case costs nothing and the agent's powers are narrow.
- An agent that watches every builder. Rejected: process roles spent 55 to 81 % of their calls on coordination.
