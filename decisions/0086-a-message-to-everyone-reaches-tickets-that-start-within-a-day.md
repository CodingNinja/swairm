---
date: 2026-12-22
---

# A message to everyone reaches tickets that start within a day

Status: Accepted

## Context

`swairm msg all "..."` reaches everyone: a builder at work gets it after its next tool call, and a ticket that
starts later finds it on its card, because a ticket that starts has read no message yet. Nothing ended that. A
card listed every message ever sent to everyone under "sent to <id> and not yet acted on (yours now: act on these
first)", each with a time and no date.

Found on 2026-12-22, after the gate's own notices came off new cards
([decision 0085](0085-a-card-carries-only-the-gates-newest-notice.md)). In the repository with the most builders
every new card still carried 9 messages from people and tickets, 8 of them two to three weeks old: about 1.1k
tokens that each builder stored at its start and read again on every call. Two told the reader to stop work and
to save before an outage, both long over, and a builder could not see how old they were. In another repository
a rule meant for one day was still on every new card three weeks later, until its owner sent a second message
to cancel the first.

People send rules this way because it is the quick way. The place for a rule every later builder must follow is
`brief_common`, the text on every builder's card: it can be changed and taken away, a sent message cannot.

## Decision

- A message to everyone is news. A ticket that starts, or starts again, is shown the ones sent in the last 24
  hours (`everyoneFresh` in [talk.go](../internal/app/talk.go)). An older one is marked read with the rest and
  never shown to it.
- A message sent to the ticket itself is on its card whatever its age, and the gate's notices keep their own rule
  (0085). A builder at work gets every message as it is sent, as before, and so does a role's inbox.
- A message that was not sent today is shown with its date, `MSG main>all 12-13 13:26: ...`, wherever a message
  is printed.
- `swairm msg all` answers `SENT <n> to all: those at work now, and tickets that start within a day. A rule for
  every later builder goes in brief_common (swairm config brief_common="...")`.

## Consequences

- A new card carries a day of news at most, so what every builder stores and reads again stops growing with the
  repository's history.
- A rule that lives only in an old message to everyone no longer reaches new builders. When this was deployed,
  each repository's front-end session was told which of its messages stop appearing, so it could move what still
  holds into `brief_common`.
- A message sent to stop the swarm, or about an outage, is still shown to tickets that start in the next day. Its
  date and time are on it.
- Old messages stay on disk and in the board's transcripts; only cards change.

## Options considered

- **Shown to tickets that start within a day, with the date on older messages and a hint where a rule belongs.**
  Chosen: news stays news for a day, and the sender learns at the moment of sending.
- **Only who is at work when it is sent.** Rejected: a ticket that starts a minute later would miss an outage or
  a broken base that everyone else was just told about.
- **A way to withdraw a message.** Left out: with an expiry nothing needs it yet, and the sender would have to
  remember.
- **A setting for the 24 hours.** Left out until a repository needs another length.
- **Leave it, and ask senders to cancel old messages with new ones.** Rejected: that is one more line on every
  card, and it is what the owner of one repository had to do.
