---
date: 2026-12-01
---

# The owner picks notifications by tag

Status: Superseded by ADR-0041

Changes which notifications ADR-0037 sends; ADR-0038's threads stay.

## Context

Decision 0037 sent a notification for every ticket event, job and wait. On a busy swarm that was too many, and
the owner wanted to choose what reaches them: for example a p1 ticket's every step, but only questions and
failures for the rest. One choice often covers several notifications, and one notification can match several
choices. So the choice is made by tags, not by a list of notification kinds.

## Decision

Every notification carries tags ([notify.go](../internal/app/notify.go), `noteTags`):

- `all`;
- its kind: `question`, `message`, `alert`, `event` (a date in a ticket), `job` or `wait`;
- `look` when it needs a look (it has a sound) or `routine` when it does not;
- its event, for an event, job or wait: `created`, `started`, `review`, `landed`, `bounced`, `hold`, `stuck`,
  `stopped`, `waiting`, `job-started`, `job-failed` and the rest;
- for a ticket: `ticket`, its priority `p1`, `p2` or `p3`, and `urgent` when it is; for a role: `role`.

`notify_tags` in swairm.json is a list of rules. A notification is sent when a rule matches it and no `-` rule
does:

- `tag` matches a notification with that tag;
- `a+b` matches one with both tags;
- `-tag` (or `-a+b`) never sends one it matches.

Unset, it is `question`, `message`, `alert`, `look`: what is for the owner and what needs a look, and no routine
events. `["all"]` sends everything, as 0037 did; `[]` sends nothing. It applies to the repository's own `notify`
command too.

## Consequences

- By default the owner hears questions, messages, alerts and the events with a sound (landed, bounced, on hold,
  looks stuck, an agent stopped, a job failing), not every start, job and wait.
- One rule can widen or narrow a whole group: `p1` follows every step of the most important tickets, and `-job`
  silences every job.
- A muted question is still on the board and in `swairm inbox`; nothing waits on its notification.

## Options considered

- **One on/off setting per kind of notification.** Rejected: it cannot say "everything for p1 tickets", and each
  new kind needs a new setting.
- **A level threshold (routine, look, urgent).** Rejected: too coarse; the owner asked to pick by priority and kind.
- **Tags by label and epic too.** Deferred until a project needs it.
