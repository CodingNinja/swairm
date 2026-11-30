---
date: 2026-11-30
---

# Each repository picks its merge strategy; builders always rebase

Status: Accepted. Supersedes [ADR-0012](0012-landing-is-one-squashed-commit-under-one-lock.md).

## Context

Landing always squashed a ticket into one commit. Repositories differ in the history they want on their base:
one commit per change, every commit kept, or a merge commit per change. A builder that hits a conflict was told
the files but not who changed them, so it could not find out why the other side changed before resolving it,
and nothing stopped it from merging the base into its branch.

## Decision

`merge_strategy` in `swairm.json` says how a ticket lands ([work.go](../internal/app/work.go)), under one lock as
before. Every strategy first rebases the ticket onto the base, and the base only fast-forwards to what lands:

- `squash` (default): one commit `<id>: <title>` with the last note and an `Agent-Task: <id>` trailer.
- `rebase`: the ticket's own commits as they are.
- `merge`: a merge commit `<id>: <title>` with the trailer, over the rebased commits.

An unknown value falls back to `squash`, and `swairm config` says so. A builder resolves a conflict by rebasing and
never merges the base in; the builder card and every `CONFLICT` output say so. A `CONFLICT` names who changed the
files on the base: each ticket by id and title (from its trailer or its `<id>: ` subject), any other commit by hash
and subject, and `swairm ticket show <id>` to read why.

## Consequences

- Swairm's own default is unchanged: one squashed commit per ticket.
- The ticket branch is always linear on the base, so the per-ticket checks test what lands in every strategy.
- Nobody but the builder resolves a conflict, so no agent exists only to merge. The ticket that changed the files
  has landed and its agent is gone; its log and notes are what the builder reads.

## Considered options

- An on-call merge agent that resolves conflicts and asks both builders. Rejected for now: the builder that hit the
  conflict knows its own change best, the other builder has usually ended, and a clean merge can still break the
  code. Naming the other ticket gives the builder the same help for no extra agent.
- `merge` as a true merge of an unrebased branch. Rejected: builders would then resolve conflicts by merging, the
  base would get merges of merges, and the checks would not have run on what lands.
