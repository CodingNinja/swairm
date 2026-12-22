---
date: 2026-12-22
---

# A start that was cut off gives its messages back

Status: Accepted

## Context

Starting a ticket makes its card, and the card carries the messages its builder has not read: what was sent to
the ticket, the last day's messages to everyone, the gate's notice
([0065](0065-the-next-builder-is-handed-what-was-sent-since-the-last-save.md),
[0086](0086-a-message-to-everyone-reaches-tickets-that-start-within-a-day.md)). Making the card marks them read.

Between the card and the builder there is time: the worktree is checked out, and a repository's `worktree_reset`
can run for minutes. When the daemon is restarted in that time, by a deploy, the start is cut off. The ticket is
started again at once (its start mark names a process that is gone), but the second card had no unread message
left to carry, and the first card was never given to a builder.

Seen on 2026-12-22, minutes after 0086 went live: of the first four builders started after the restart, three
were starts taken up again, and their cards carried no message at all, though one sent to everyone that
afternoon should have been on each. A message sent to a ticket before its first start was lost the same way.

## Decision

- A ticket's start mark (`starting/<id>`) holds, beside the process that is starting it, the number of the last
  message the ticket had read when the start began (`markStart` in [store.go](../internal/app/store.go)).
- When a ticket is started and its mark names a process that is gone, the ticket's read mark goes back to that
  number before the new card is made. The new card carries everything the lost one did, and whatever came since.
- A mark without the number, from an older swairm, gives nothing back.

## Consequences

- A deploy while builders are starting no longer costs them their messages.
- Once the builder runs the mark is dropped, so a card that was read is never repeated this way; what a builder
  read without saving is handed on as before (0065).
- If a builder command fails to start after its mark was dropped, the ticket is reopened with its messages read.
  That gap is left: the mark cannot tell it from a builder that ran.

## Options considered

- **Keep what the ticket had read in the start mark, and go back to it when the start was cut off.** Chosen: the
  mark already says a start was cut off, and it is dropped the moment a builder runs.
- **Mark the messages read only when the builder starts.** Rejected: the card is made by `swairm start`, also for
  a session that starts a ticket by hand, where no later moment exists.
- **Repeat every message of the last day on every card of a resumed ticket.** Rejected: a builder that hands
  over at its context limit would make the next one read the day's news again.
