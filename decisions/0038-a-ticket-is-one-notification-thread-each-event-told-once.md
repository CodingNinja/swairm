---
date: 2026-12-01
---

# A ticket is one notification thread, and each event is told once

Status: Accepted

Supersedes the threads of questions, messages and alerts in ADR-0037.

## Context

Decision 0037 put each ticket's events in the ticket's own thread, but put questions, messages and alerts for the
owner in the repository's thread. So one event often arrived twice, in two places. A builder's question showed as
"Asked" in its ticket's thread and again as the question in the repository's thread. A ticket that looked stuck,
or that an investigator could not fix, did the same. A builder's message for the owner sat apart from everything
else about its ticket.

Apple's guidelines group notifications by thread the way Messages groups a conversation: everything about one
subject together, each thing once.

## Decision

- **Everything about one ticket or role** is in its own thread: its events, jobs and waits, and its questions,
  messages and alerts for the owner.
- **What is about no ticket or role** is in the repository's thread.
- **Told once.** When the owner is told of an event directly (a question, "looks stuck", an investigation that did
  not fix it), the event is still in the ticket's dates, but its date is not told a second time (`noteTold` in
  [ticket.go](../internal/app/ticket.go)). A repository's own `notify` command does not hear dates, so with one
  set, Herald still tells the date.
- Each notification's subtitle is the repository's name and, for a ticket, its title
  ([notify.go](../internal/app/notify.go)).

## Consequences

- A ticket's whole story, question included, is one stack in Notification Center.
- There are fewer notifications: no duplicate for each question and alert.
- A question no longer stands apart in the repository's thread. It keeps the time-sensitive level and the top
  relevance, so it still comes first in its stack and breaks through Focus.

## Options considered

- **Keep the repository's thread for questions and alerts.** Rejected: each one is told twice, and it splits a
  ticket's story across two stacks.
- **Replace the "Asked" notification by giving both the same id.** Rejected: the two are sent by separate
  processes, so which one wins is a race.
