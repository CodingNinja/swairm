---
date: 2026-12-01
---

# Tokens are priced as input, and the token budget says whose they are

Status: Accepted.

## Context

An agent's token count added up every token its turns used: input, output, cache writes and cache reads, all at the
same weight. A builder re-reads its whole cached context on every turn, so a normal builder that ran 119 turns at
about 93k context counted 11.25M tokens, 11.1M of them cache reads. Cache reads cost a tenth of input. The 5M
`token_warn` budget flagged long builders that were working normally, and real loops did not stand out from them.

The budget is per ticket: it adds up every agent that worked on the ticket, so that a ticket handed from agent to
agent without progress shows. The board and the alert said "N tokens used" with no word that this was a sum. A fresh
builder that had used 0.5M then showed its predecessor's 11.25M as if it were its own.

## Decision

- An agent's tokens are priced as input tokens: input ×1, output ×5, cache writes ×1.25, cache reads ×0.1
  ([conduct.go](../internal/app/conduct.go) `priced`). These are the price ratios Claude models share.
- An ended agent recorded before this is recounted from its log once, when a supervisor starts (`recount`); its
  record is marked `priced`. A record whose log is gone keeps its old count.
- The default `token_warn` is 1.5M (was 5M). Across 909 tickets of real builds, priced per-ticket totals were 0.30M
  at the median, 0.85M at p90, 1.28M at p95 and 2.40M at p99. So fewer than 1 ticket in 20 is flagged, and fewer than 1 in
  100 is red at twice the budget.
- The budget stays per ticket. The alert and the board say how many agents the total covers and what the live one
  used: "tk-12 has used 2.8M tokens across 2 agents (this one 0.5M), over twice the 1.5M budget".

## Consequences

- Token numbers on the board fall roughly 5 to 10 times. A repository that set `token_warn` for raw counts needs to
  lower it.
- A ticket's spend in dollars stays on the board as before (`cost_usd`, from each agent's own result).

## Options considered

- **Budget per agent instead of per ticket.** Rejected: a ticket that goes round in circles across handovers would
  never show, because each agent stays under the budget.
- **Leave cache reads out.** Rejected: they still cost something, and turns × context is part of what a loop spends.
- **Budget in dollars.** Rejected for now: a running agent reports its cost only when it ends, so the budget could
  not warn while it runs.
