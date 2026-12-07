---
date: 2026-12-07
---

# A ticket or a type of ticket can have its own context limit

Status: Accepted

## Context

Every agent hands over at one context size, `max_context`, 150k by default
([0010](0010-agents-hand-over-at-150k-context.md)). For most tickets that is right: in one repository over a week,
about one feature or fix run in twenty reached it, the agent that carried on cost about a fifth of the first, and
reaching it was a useful sign that the ticket was too big.

Some tickets must hold more at once by design. A review of a whole group of landed tickets reads every file under
review. In the same week ten of sixteen review runs reached the limit; every review reached it on its first run,
after 6 to 18 minutes, with the review half done, and the agent that carried on cost about as much again because it
read the same files again. The models in use hold 1M tokens, so 150k was swairm's choice, not the model's. The
owner asked for a limit a ticket can raise, and pointed out that models differ in how much they hold.

Checked before deciding, with the agent command in use:

- It reports a model's context window only in the usage that closes a run, never at its start.
- Left alone, it shortens a headless session's conversation by itself: at about 367k on a model with a 1M window,
  and near the window on a smaller one. The detail it drops is gone, with no hand-over.
- An environment variable sets that point, and the command never puts it past the model's own window.

## Decision

- A ticket has an optional key `max_context`, set with `ticket new --max-context`, `ticket set <id>
  max_context=300k`, the board's ticket form or an imported file: a number of tokens, or one written short
  (`300k`). At least 50,000, so that 300 typed for 300k is refused.
- A setting `type_context` gives the limit for the tickets of a type: `{"review": 300000}`.
- An agent's limit is its ticket's own, else its type's, else the repository's `max_context`.
- The stop keeps its share above the limit (`stop_context` over `max_context`, 1.4 by default). A raised limit
  raises the ticket's token budget (`token_warn`) by the same share, so a ticket that holds twice as much is not
  called out for reading twice as much. A lowered limit keeps the budget.
- A limit above the repository's holds up to three quarters of the model's context window, which leaves room to
  hand over. Swairm keeps the window each model last reported (`windows.json`), and reads it once from the runs
  already on disk. On a model that has not ended a run in the repository, the repository's limit stays. When a
  limit is cut, the event log and the board say why, and the command that sets a ticket's limit says at once how
  much of it holds.
- Every agent is started with the point where the agent command may shorten the conversation at 1M tokens, which
  the command cuts to the model's window. Swairm's wrap-up and stop always act first.
- The supervisor reads an agent's limits again every ten seconds, so a limit set while a ticket is being built
  reaches its builder. An agent already told to wrap up stays told. A builder cannot change its own ticket's
  limit.

## Consequences

- [0010](0010-agents-hand-over-at-150k-context.md) stands: 150k is the default, and a ticket raises it only where
  one agent must hold more.
- [0024](0024-every-limit-is-a-setting.md) holds: `type_context` is a setting like the others.
- The first run on a model new to a repository is held to the repository's limit, whatever its ticket asks.
- The default of 150k is three quarters of a 200k window, so on such a model no ticket can raise it.
- A limit of 300k costs more on every turn than two runs of 150k would when the work splits cleanly. It pays only
  where the second agent would read the same material again.

## Options considered

- **A limit per ticket and per type, held to the model's window.** Chosen.
- **A limit per ticket only.** Rejected: a repository whose reviews are all large would set it on every review
  ticket; what a repository needs comes from its `swairm.json`.
- **A higher `max_context` for every agent.** Rejected: most tickets never reach it, every agent that did would
  cost more on each turn, and the sign that a ticket is too big would go.
- **A table of each model's window in the code.** Rejected: it goes out of date, and the window depends on the
  login and the settings in use. The agent command reports it.
- **Trust the limit as set.** Rejected: above a small model's window the agent command would shorten the
  conversation before the wrap-up, and nobody would know.
- **Turn the agent command's own shortening off.** Rejected: a full context would then end the run with an error.
  Moved past swairm's limits, it stays as a last resort.
- **A token budget of its own on the ticket.** Rejected for now: one key is enough while the budget follows the
  limit.
