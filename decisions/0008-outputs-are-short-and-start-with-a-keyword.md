---
date: 2026-11-29
---

# Outputs are short and start with a keyword

Status: Accepted

## Context

Every line a command prints is read by an agent and costs tokens. The kit's `task-start` printed 7.7 KB on each
call. The owner asked for `--help` per tool instead of teaching every tool up front.

## Decision

A command prints a line or two. The first word is a keyword (`LANDED`, `RUNNING`, `BUSY`, `NOT DONE`) and the
output names the next command. There is no help text in normal output: `swairm --help` lists every command in one
screen, and a command with wrong arguments prints its usage ([app.go](../internal/app/app.go)). Every command
first prints up to five unread messages for whoever runs it ([talk.go](../internal/app/talk.go)).

## Consequences

- An agent acts on the first line and does not have to read on.
- The start card holds only what its ticket needs.
- New output is held to the same rule: short, a keyword first, the next command named.

## Considered options

- Short keyword-led output with help on request. Chosen: the agent pays only for what it acts on.
- Print the full instructions with every command. Rejected: `task-start` printed 7.7 KB per call.
