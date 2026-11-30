---
date: 2026-12-01
---

# Notifications are picked with boxes to tick

Status: Accepted

Supersedes ADR-0039.

## Context

Decision 0039 let the owner pick notifications with tag rules: `"p1+landed"` for both, `"-job"` for never. In
the board's Settings that was a text box of rules. The owner found it hard to use and asked for a box to tick for
each tag, with what it is about. Then for a few ready-made sets, quiet or verbose, so that the list of boxes need
not be read at all.

## Decision

`notify_tags` is the list of ticked boxes, in two groups that work as filters do in a search:

- **What it is about**:
  - for you: `question`, `message`, `alert`;
  - ticket events that need a look: `landed`, `bounced`, `hold`, `stuck`, `stopped`, `resumed`, `cancelled`;
  - ticket progress: `created`, `started`, `review` and the rest;
  - jobs and waits: `job-failed`, `job-started`, `job-finished`, `waiting`.
- **Ticket priority**: `p1`, `p2` (also tickets with no priority), `p3`.

A notification is sent when what it is about is ticked and, for a ticket's, the ticket's priority is ticked too.
One about a role or the repository needs only its kind.

- **Profiles** are named sets of boxes (`notifyProfiles` in [notify.go](../internal/app/notify.go)):
  - `quiet`: only what is for the owner (questions, messages, alerts, every priority);
  - `standard`: the default (below);
  - `verbose`: every box.

  `notify_tags` may name one (`["quiet"]`, or `swairm config notify_tags=quiet`), and it is read as that
  profile's boxes, so a profile picks up boxes added later.
- **The Settings window** ([board.html](../internal/app/board.html), [settings.go](../internal/app/settings.go)):
  - shows the profiles as cards, each with one line on what it sends, and Custom. The card whose boxes are ticked
    is selected, and the boxes stay folded away. Custom unfolds them (an animated slide); a profile folds them
    again. Saving a profile stores its name, and Standard removes the key;
  - shows each box with one line on what it sends, grouped;
  - a toolbar has Select all and Deselect all, and a count of what is ticked ("Nothing ticked: nothing is sent"
    when none is);
  - each group has its own box that ticks or clears the whole group, with a dash when only some are ticked, and
    an "n of m" count.
- **The list of boxes** is `notifyTags` in [notify.go](../internal/app/notify.go). Every ticket event has one, and
  a test keeps that true. `swairm config` refuses any other value.
- **By default** these are ticked: questions, messages, alerts, the events with a sound (landed, bounced, on hold,
  looks stuck, stopped, taken over, cancelled, a job failing), and every priority.
- **Told once, unless muted.** A date the owner was told of directly is muted only when that notification was
  sent through Herald. Unticking `alert` therefore leaves `stuck` and `stopped` to tell them.

## Consequences

- The owner picks notifications by reading and ticking. No rule syntax to learn. Most pick a profile and never
  see the boxes.
- Everything about one priority can be turned off (untick `p3`), but not "only landings for p3". Tag rules could
  say that; no one has needed it.

## Options considered

- **Keep 0039's rules, with boxes as a shortcut.** Rejected: boxes cannot show a rule like `"p1+landed"`, so the
  window would show something other than what is set.
- **One on/off setting per notification kind.** Rejected: around thirty settings, with no grouping or
  descriptions in the window.
