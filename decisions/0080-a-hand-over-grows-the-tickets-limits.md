---
date: 2026-12-21
---

# A hand-over grows the ticket's limits, and agents are reminded every 150k

Status: Accepted. Supersedes [ADR-0010](0010-agents-hand-over-at-150k-context.md).

## Context

Every turn re-reads an agent's whole context, so at 150k tokens an agent is told `WRAP UP`, saves a next step
and ends, and a fresh agent carries on (decision 0010). Each fresh agent then reads the ticket, its notes and its
files again before it can do anything. Some tickets were handed over five times or more, paying that start-up
again each time. The models in use report a context window of a million tokens, so a builder could have gone on
far longer than 150k.

## Decision

- The supervisor reads each agent's context size from its stream ([conduct.go](../internal/app/conduct.go)). At
  its limit it sends `WRAP UP`, and at 1.4 times that it stops the agent. The limit is the ticket's own
  `max_context`, else `type_context` for its type, else the repository's (150k) (decision 0068).
- Each time a ticket's builder ends after `WRAP UP` (a hand-over), the ticket counts it (`hand_overs`). Each
  hand-over multiplies the ticket's limit by `handover_grow` (default 4), up to three quarters of the model's
  context window, and its token budget by the same factor, with no cap ([limits.go](../internal/app/limits.go)).
  On a million-token model a ticket's builders hand over at 150k, then 600k, then 750k.
- Below its limit, an agent is told at every `max_context` of context (150k, 300k, 450k, ...) that it carries a
  lot (`TOKENS`): every step re-reads all of it, so read only what it needs. A builder is also told to file what is
  left as follow-up tickets and finish its own first. The reminder is for that agent only: the next builder's card
  leaves it out, as it leaves out `WRAP UP`.
- `handover_grow=1` keeps the old behaviour: every agent hands over at its ticket's limit.

## Consequences

- A big ticket is handed over once or twice instead of many times. Each later turn costs more, because its context
  is larger, but cache reads are priced at a tenth.
- The token budget that flags a ticket on the board and raises the "going round in circles" alert grows with each
  hand-over, so a big ticket's normal cost no longer looks like a loop.
- On a model whose window is not known yet, the limit stays at the repository's, but the budget still grows.
- The first builder on a ticket still hands over at 150k: growth comes from hand-overs, not from the ticket's size
  in the plan.

## Considered options

- Grow only the token budget. Rejected: the waste was the hand-overs, which only a larger limit prevents.
- Start every builder with a large limit. Rejected: most tickets finish under 150k, and a smaller context keeps
  each of their turns cheap. Growth spends more only on a ticket that has shown it needs it.
- Double instead of quadruple. Rejected by the owner, who asked for four times. It is a setting.
