---
date: 2026-12-01
---

# A notification opens what it is about

Status: Accepted

Supersedes the click target in ADR-0037 ("every notification opens the repository's board").

## Context

Every notification opened the project's board. From there the owner had to find the ticket, the job or the
question the notification was about. Apple's guidelines and apps such as Mail and Messages open the item a
notification is about when it is clicked.

## Decision

A click opens the board at what the notification is about ([notify.go](../internal/app/notify.go): `linkFor`,
`jobLink`, `questionLink`):

- **A ticket's event**, a job of the ticket finishing or failing, or its builder beginning to wait: the
  ticket's sheet (`?ticket=ID`).
- **A job starting:** Jobs, at that job (`?job=NAME#jobs`).
- **A question for the owner:** the Board view, scrolled to that question, marked, with its answer box focused
  (`?question=N#board`).
- **A message or an alert about a ticket:** the ticket's sheet. A builder's message to the owner is now in the
  ticket's dates too, so the sheet shows it. It is told once (ADR-0038).
- **Anything about a role or no ticket:** the project's board.

A repository's own `notify` command gets the same page in `$URL`.

## Consequences

- One click takes the owner to what needs them.
- A finished job is no longer in Jobs, so its notification opens its ticket rather than Jobs.

## Options considered

- **Open Jobs for every job notification.** Rejected: Jobs shows only running jobs, so a finished or failed job
  would not be there.
