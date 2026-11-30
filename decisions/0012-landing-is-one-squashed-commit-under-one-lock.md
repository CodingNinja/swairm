---
date: 2026-11-29
---

# Landing is one squashed commit under one lock

Status: Superseded by ADR-0032

## Context

The kit landed work in separate steps (`sync`, then `task-land`) and ran a git agent to do it. Landing is the only
step that moves the base branch, so two landings at once must not interleave.

## Decision

`swairm done` lands a ticket once its checks pass ([work.go](../internal/app/work.go)). Under one lock it rebases
the ticket onto the base, squashes it into one commit titled `<id>: <title>` with an `Agent-Task: <id>` trailer,
and fast-forwards the base: a fast-forward merge when the main checkout has the base checked out, otherwise a
compare-and-swap of the branch ref. A conflict goes back to the builder whose landing hit it, with the files and
the git steps ([git.go](../internal/app/git.go)).

## Consequences

- The base moves one landing at a time and its history is one commit per ticket.
- Nobody but the builder resolves a conflict, so no agent exists only to merge.
- The base only ever fast-forwards: swairm never rewrites it.

## Considered options

- The builder lands its own ticket with one command. Chosen: the builder already knows the change it is rebasing.
- A git agent that lands for the builders. Rejected: the git role was folded away with the other process roles.
