---
date: 2026-12-03
---

# A token log records what each agent run used

Status: Accepted

## Context

The owner wants to learn which work is expensive: set what the Claude plan's usage does beside what the agents
were building, and find the patterns over time, such as a ticket whose builder was restarted five times and each
time stopped at 150k tokens. What swairm kept could not show it. The plan's usage is read every 10 minutes
(decision 0034) and only the latest reading is kept, in memory. The activity log (decision 0057) has one row for an
agent run, written when it ends: nothing while it runs, no number saying which run of its ticket it is, no model,
nothing about the ticket, and no plan usage.

## Decision

- `tokens.csv` in each repository's state directory ([tokenlog.go](../internal/app/tokenlog.go)). Each time the
  daemon reads the plan's usage it writes one row for each of the repository's running agents, of every role. A run
  that ends gets one last row, written as it ends.
- A row is the run as it then is: `time`, `state` (running or ended), `ticket`, `role`, `agent`, `run` (which run of
  its role on its ticket), `model`, `started`, `minutes`, `tokens` (priced as input, decision 0051), `turns`,
  `context`, `cost_usd`, `result` (its exit, and whether swairm stopped it) and `note` (its last result line).
- The reading: `week_pct` and `session_pct` (the plan's weekly and five-hour limits used, to a tenth of a percent
  where the reply gives one), `agents` (how many run
  in the repository), `building` and `building_ids` (its tickets being built). A run's last row is no reading and
  leaves them empty; a reading at which the plan could not be read leaves the plan's two empty.
- The ticket as it is when the row is written: `title`, `epic`, `type`, `labels`, `effort`, `weight`,
  `ticket_state`, `bounces`.
- Whoever creates the file first writes a last row for every run that ended before it, from the agents' records.
- An agent's record gains its model (what it was started with, then what its stream names) and its turns (the
  model's replies its tokens were counted from).
- `swairm tokens [--since 7d] [--all] [--runs]` prints it as CSV, oldest first, with the repository first; `--all`
  merges every repository on the machine, `--runs` keeps each run's last row, so one row per run. It is the
  owner's: no agent card mentions it.
- Plain CSV, no analysis in swairm: reading it is the model's job.

## Consequences

- One row per running agent every 10 minutes; a repository's log grows without bound, like the activity log.
- The plan's numbers are the account's: every repository's agents and the owner's own sessions move them. A
  reading with no agent running writes nothing, so use by anything else shows as a rise across a gap.
- Runs filled in from before the log began have no model, turns or reading.
- A run whose record never gets an end (its supervisor was turned off while it ran) has no last row; its rows at
  the readings remain.
- The ticket's columns can differ between a run's rows: they are the ticket at each write.

## Options considered

- **One row per reading, the tickets' ids in one cell.** Rejected: the owner asked for a row per run, and a list in
  a cell cannot carry each run's tokens.
- **More columns on the activity log.** Rejected: its rows are spans written as they end; a run at each reading,
  the plan's numbers and the ticket do not fit its columns.
- **One row per run, written only when it ends.** Rejected: nothing would tie the run to the plan's usage while it
  ran.
- **One log for the machine.** Rejected: the owner asked for it per project; `--all` merges them.
