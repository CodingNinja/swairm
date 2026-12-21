---
date: 2026-12-21
---

# A builder may move an acceptance line to its follow-up

Status: Accepted.

## Context

A builder whose ticket turns out bigger than planned is told to file the rest as follow-up tickets: by `HURRY`
when someone waits on it (decision 0043), and at every 150k of context by `TOKENS` (decision 0080). Filing one
was easy (`swairm ticket new --follow-up`), but ending early was not. `swairm done` runs every acceptance line,
and a builder cannot change its own lines: `ticket set` refuses, so that a builder never weakens the checks it is
judged by. When the work left was covered by an acceptance line, the builder had to ask the conductor and wait
for an answerer to move it. That is a whole agent's round trip, so in practice the builder carried on and
handed over instead.

## Decision

- `swairm ticket new --follow-up --takes a3[,a4]` moves acceptance lines from the builder's ticket to the new
  follow-up ([hurry.go](../internal/app/hurry.go)). The follow-up gets the lines with fresh ids and must pass them.
  The builder's ticket loses them, and their results, and lands on what it keeps.
- A move is never a drop: the line goes on to the follow-up, which waits for the builder's ticket and joins its
  feature as any follow-up does. The builder's ticket records each moved line and where it went (`moved`), and both
  tickets' timelines say so. A reviewer's packet lists the moved lines.
- The builder's ticket keeps at least one line: a builder hands off what is left, never the whole ticket.
- A line added to a ticket later gets an id past every id it has or moved, so an id never names two lines.
- The builder's card names the command in one line, and the `HURRY` and `TOKENS` messages name `--takes`.

## Consequences

- A builder can land the core of an oversized ticket at once and leave the rest to a fresh agent with a small
  context, without waiting for anyone.
- What the ticket was accepted on can now shrink while it is built. The moved lines stay on record and must pass on
  the follow-up, and a reviewer sees them, but the ticket itself lands without them.
- `ticket set` still refuses a builder that edits its own acceptance lines: moving is the only change a builder
  can make to them.

## Considered options

- Have the builder ask the conductor to move the line. Rejected: it costs an answerer agent and a wait for each
  move, which is the waste this decision removes.
- Let a builder edit its own acceptance lines. Rejected: a builder could weaken the checks it is judged by. A move
  keeps every line.
- Let a builder move every line. Rejected: the ticket would land having passed nothing.
