---
date: 2026-11-30
---

# The board changes what a ticket asks only before it starts

Status: Accepted

## Context

A card on the board opens its ticket in a side sheet, as an agent opens its transcript. The owner wants to edit a
ticket there too. A builder reads its ticket once, when it starts. A brief, check, scope or dependency changed
after that is never seen: the builder keeps working to the old ticket, and `done` runs the new checks against
work that was never aimed at them. Some fields say only how the ticket is filed: title, priority, feature,
milestone, type and labels. Changing those has no effect on the builder, and the board and the start order use
them at once.

## Decision

The sheet's Edit runs `ticket set` as the owner (`POST /api/ticket/edit`, `boardEdit` in
[board.go](../internal/app/board.go)). How a ticket is filed can change in any state. What its builder works from
(brief, acceptance checks, scope, read first, deps, model) changes only before the ticket starts: ready, waiting
or on hold. After that the form shows those fields locked, with what to do instead:

- **Building:** put it on hold (its builder saves and stops), edit it, release it; or message the builder.
- **In review:** bounce it with what is missing.
- **Landed:** write a new ticket for more work.
- **Cancelled:** reopen it.

The daemon enforces the same rule: a locked key is refused with that reason (409), so another client cannot slip a
change past a running builder. State changes stay with the sheet's action buttons (hold, release, bounce, cancel),
which run the CLI's own commands.

## Consequences

- An edit never silently diverges from what a running builder is doing.
- Changing a building ticket's brief takes three steps (hold, edit, release). The lock note says so.
- The board edits only the fields it shows. Anything else stays with `swairm ticket set`.

## Options considered

- **Edit anything, any time.** Rejected: the builder never sees the change, and its checks then judge work against
  a ticket it never read.
- **Edit anything, with a warning once started.** Rejected: the warning cannot make the builder see the change, so
  saving still leaves the ticket and the work disagreeing.
- **Lock the whole ticket once started.** Rejected: re-filing a ticket (priority, labels, feature) is harmless and
  useful while it builds, and the start order reads priority at once.
