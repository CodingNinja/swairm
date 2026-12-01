---
date: 2026-12-01
---

# A watched ticket tells the owner everything

Status: Accepted. Extends [ADR-0041](0041-notifications-are-picked-with-boxes-to-tick.md).

## Context

The owner sometimes cares about one ticket, mostly about when it lands, without watching the board or
ticking more boxes for every ticket. The boxes in `notify_tags` and the priority boxes pick notifications for all
tickets at once.

## Decision

A ticket has a `watch` flag, the owner's alone to set, like `urgent`: the ticket sheet's Watch button, or
`swairm ticket set <id> watch=true` from the owner's session. While it is set, every notification about the ticket
is sent whatever `notify_tags` ticks: its events, its jobs and waits, its messages, questions and alerts. All of them
are in the ticket's own thread, and each one is shown: a routine event that would arrive silently in Notification
Center comes up as a banner, still without a sound. Setting or clearing it is an event in the ticket's dates.

## Consequences

- With Herald's notification style set to Alerts, each one stays on screen until the owner closes it; with Banners
  they slide away after a few seconds, as macOS decides per app.
- An agent cannot set it, so it never fills the owner's screen on an agent's say.
- It stays set after the ticket lands; nothing more comes once it has landed.

## Options considered

- **A per-ticket set of boxes.** Rejected: the owner wants everything about this one ticket; a second set of
  boxes is more to pick for no gain.
- **Time-sensitive level for every event.** Rejected: it would break through Focus for routine steps. Events that
  are already time-sensitive stay so.
