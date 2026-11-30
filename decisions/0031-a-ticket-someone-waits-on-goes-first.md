---
date: 2026-11-30
---

# A ticket someone waits on goes first

Status: Accepted; its ranking superseded by ADR-0033 (urgent work first; free: and job: waits count). Widens the "ticket a live builder waits on" rank of
[ADR-0027](0027-a-focus-goes-first-and-other-work-fills-free-lanes.md).

## Context

Only a builder's `swairm wait landed:<id>` moved a ticket up, and only that ticket. The owner's session waited with
`swairm wait ticket:<id>` for a ticket that sat in the ready column behind other work: the owner's waits were not
recorded at all, `ticket:` waits did not count, and a waited-for ticket whose deps were not landed stayed blocked
behind them at their usual place.

## Decision

A ticket anyone waits on with `landed:<id>` or `ticket:<id>`, from an agent or the owner's own session, is in the
awaited set with the unlanded deps it waits for ([wait.go](../internal/app/wait.go) `awaitedSet`). The set starts
before the owner's focus and every other ready ticket; only a red base's fix goes before it
([work.go](../internal/app/work.go)). Its checks go first for a heavy slot, `swairm status` prints `AWAITED`, and the
board marks those tickets focused. Each of the owner's sessions keeps its own wait record (`main-<pid>`). A wait
that just ended at its deadline still counts for the five minutes it bridges to the same wait asked again. When no
one waits any more, the ticket goes back to its usual place; nothing is written to the focus.

## Consequences

- Waiting on a ticket is enough to push it: no separate focus or urgent step.
- Urgent still pauses other work; an awaited ticket outside the urgent set waits for it like any other.
- Several waits at once share the top rank and keep the usual order among themselves.

## Options considered

- **Add the ticket to the owner's focus file.** Rejected: a focus outlives the wait and is the owner's to set; an
  agent's wait would change it, and it would need removing by hand when the wait is given up.
- **Rank awaited work above a red base's fix.** Rejected: the fix unblocks every check, the awaited one's included.
