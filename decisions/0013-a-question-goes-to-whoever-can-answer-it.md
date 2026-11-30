---
date: 2026-11-29
---

# A question goes to whoever can answer it, and the owner is notified

Status: Accepted

Its notifier is superseded by ADR-0037: Herald, answered from the notification.

## Context

The owner kept asking "are you watching its questions?" and found there was "no senior on call". Builders stopped
on questions nobody saw. The owner wanted questions answered without them where possible, and to be told when only
they can answer.

## Decision

`swairm ask <to>` addresses a ticket, a role or `human` ([talk.go](../internal/app/talk.go)). A coordinator shift
answers what the repository, the tickets and the logs settle. A question to `human` notifies the owner at once:
the repository's `notify` command, or terminal-notifier on macOS, opening the board. With
`--default "what I will do"` the question never blocks: the builder carries on with the default. The owner answers
on the board or with `swairm answer <n>`. A question has one answer; `--replace` corrects it and the asker is
told.

## Consequences

- A builder waits only for a question that has no safe default.
- A default never skips an acceptance line.
- The owner does not have to watch a session to see what is waiting for them.

## Considered options

- Route each question, and notify the owner for theirs. Chosen: the owner is asked only what only they can decide.
- An on-call senior agent, the kit's `oncall`. Rejected: it was cut with the other process roles.
