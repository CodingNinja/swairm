---
date: 2026-12-22
---

# A ticket sets its agent's effort level

Status: Accepted

## Context

A ticket could name the model its agent runs on (`model`, passed as `--model`), but not how hard that agent
thinks. Claude Code takes an effort level, `--effort low|medium|high|xhigh|max`, and a small or mechanical ticket
needs far less than a hard one. The owner asked for a ticket to set it.

The key `effort` was already taken: it is the planner's guess at how long a ticket takes to build (`20m`,
[0058](0058-a-ticket-carries-a-guess-at-its-effort-and-weight.md)).

Checked with the agent command: Claude Code ignores an unknown `--effort` word with only a warning in its log and
runs at its default.

## Decision

- A ticket has an optional key `effort_level`: `low`, `medium`, `high`, `xhigh` or `max`, set with `ticket new
  --effort-level`, `ticket set <id> effort_level=high`, the board's ticket form (before it starts, like `model`)
  or an imported file. It is written in lower case; any other word is refused when the ticket is written.
- An agent started on the ticket gets `--effort <level>` when the agent command is Claude Code. Another agent
  command is not given the flag. With no `effort_level`, no flag is passed and Claude Code's default holds.
- `ticket new --effort high` (a level in the time guess) is refused with a pointer to `effort_level`.

## Consequences

- A hand-over keeps the level: the next builder reads it from the ticket.
- Agents with no ticket of their own (reviewer, conductor, answerer, investigator) run at Claude Code's default.
- A level Claude Code adds later is refused until it is added to the list in `sizing.go`.

## Options considered

- **A ticket key `effort_level`, passed straight through.** Chosen.
- **Reuse `effort`, telling a level from a duration by its word.** Rejected: one key with two meanings, and a
  ticket could not carry both.
- **Rename the time guess and give `effort` to the level.** Rejected: every ticket, the activity log and the token
  log already use `effort` for time.
- **A default level per role in `swairm.json`, beside `agent_models`.** Not now: the owner asked for it on the
  ticket, direct. Revisit when a repository wants every builder at one level.
- **Pass any word through.** Rejected: a typo would run the agent at its default with nobody told.
