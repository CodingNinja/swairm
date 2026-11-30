---
date: 2026-12-01
---

# Every notification about an open question is answered from

Status: Accepted

Adds to how ADR-0037 answers a question from a notification, and to ADR-0040's one question notification at a time.

## Context

Only a question to `human` could be answered from its notification. Two other notifications are about an open
question, and the owner can answer any open question on the board:

- **Asked**: a ticket's agent asked another agent, such as the conductor. The owner often knows the answer first.
- **Waits for an answer**: a ticket has waited too long for an answer. Only the one asked can end the wait, so the
  owner is told.

Both only opened the board when clicked. To answer, the owner had to switch to the board and find the question.

## Decision

Both are now the same input notification a question to `human` is
([notify.go](../internal/app/notify.go), `showQuestion`): a reply box, Yes and No when it can be answered yes or
no, and a button for the asker's default. What the owner types or picks is recorded as their answer, as on the
board.

- **Asked** is titled "Swarm question from <ticket> to <who>". It stays silent, as the routine event it is, and
  is sent only when the owner ticks `asked`. When the agent asked answers first, it is withdrawn.
- **Waits for an answer** shows each open question the wait is for, titled "Swarm: <ticket> waits for an answer",
  with how long ago it was asked. It replaces a notification of the same question still shown or queued, so the
  question comes up again with a sound. A repository's own `notify` command, or a wait with no open question,
  still gets one plain alert.
- Both go through the same machine-wide queue as questions to `human` (ADR-0040), so an answer is always for the
  question shown.

## Consequences

- The owner answers any question about their swarm from Notification Center.
- An unanswered "Asked" holds the queue's one place until it is answered or times out, so a question to `human`
  can wait behind it. Agents answer each other quickly, and an answer withdraws it.
- A question to `human` that waits too long now comes back as its own answerable notification, not as a second,
  plain alert beside it.

## Options considered

- **Keep them as links to the board.** Rejected: the owner asked to answer from the notification.
- **Make every question an input notification, ticked or not.** Rejected: questions between agents are routine;
  the owner opts into them with `asked`.
