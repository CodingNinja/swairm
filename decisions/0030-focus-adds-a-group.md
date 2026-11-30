---
date: 2026-11-30
---

# Focus adds a group

Status: Accepted. Supersedes the "one focus per repository" part of
[ADR-0027](0027-a-focus-goes-first-and-other-work-fills-free-lanes.md).

## Context

A focus was one set of terms per repository, and setting another replaced it. The owner clicks Focus on one
feature, then on another, and expects both to go first: the second click dropped the first. A focus can't just
gather more terms, because terms of different kinds narrow each other (`epic:a label:b` is the tickets with both).

## Decision

A focus is a list of groups, each a set of terms that picks tickets the way the board's filters do
([focus.go](../internal/app/focus.go)). A ticket is in the focus when any group picks it. `swairm focus <terms>`
and every Focus button on the board add a group; a group already there is not added again. Each group ends by
itself once every ticket it matches has landed or been cancelled. `swairm focus off <terms>` and a group's × or
"Focused · stop" end that group; `swairm focus off` and Stop focusing end them all. A focus saved as one set of
terms reads as one group.

## Consequences

- Focusing on many things at once makes the focus mean less: ready work in any group goes before everything else,
  in the usual order among themselves.
- To swap one focus for another, end the first (its × on the board) and add the other.
- Urgent is unchanged: still single tickets, with every other start paused.

## Options considered

- **A click replaces the focus, and a modifier key adds.** Rejected: the owner expects Focus to add, and a hidden
  modifier is not discoverable.
- **Merge the new terms into one set.** Rejected: terms of different kinds narrow each other, so adding a label to
  a focused feature would shrink it.
