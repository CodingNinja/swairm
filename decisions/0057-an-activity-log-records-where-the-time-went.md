---
date: 2026-12-01
---

# An activity log records where the time went

Status: Accepted

## Context

The owner wants to find wasted time in a project: hand a log of what happened, and how long each thing took, to a
model and ask where the time went. What swairm kept could not answer it. The events log is free text with no
lengths; a wait's record is deleted when it ends; a passing check's time is overwritten by the next run; a ticket's
dates say when it changed state but not how long it sat in each.

## Decision

- `activity.csv` in the state directory: one row for each thing that took time, appended as it ends. Columns:
  `start, end, seconds, kind, ticket, who, what, result, tokens, cost_usd, note`.
- Kinds, each written at the one place it ends: `agent` (a run: role, exit, tokens, cost, its result line), `job`
  (its command, from when it ran), `slot` (a heavy job's wait for a slot), `wait` (each `swairm wait` call: ended or
  timeout), `check` (each acceptance command: pass or its exit), `state` (a ticket's time in the state it left),
  `question` (asked to first answer), `gate` (green or red), `reset` (a spare's `worktree_reset`), and `event`
  (each events log line, with no length).
- `swairm activity [--since 7d] [--all]` prints it as CSV, sorted by end, with the repository first; `--all` merges
  every repository on the machine. It is the owner's: no agent card mentions it.
- Plain CSV, no analysis in swairm: reading it is the model's job.

## Consequences

- One small append per row; a repository's log grows without bound, like the events log.
- History starts when this version is deployed: earlier runs are not back-filled.
- A row is not written when its process is killed before it ends (a job stopped on the board, an agent killed
  with the daemon); the `event` rows still say so.
- Idle lanes are not rows: they show as gaps between `agent` rows.

## Options considered

- **Build the CSV at export time from the records swairm keeps** (agents, jobs, ticket dates, questions). Rejected:
  waits and passing checks are not kept, so the largest waste (waiting) would be missing, and the log would depend
  on every record staying on disk.
- **JSON lines.** Rejected: the owner asked for CSV, and a spreadsheet or a model reads it as it is.
- **A board view or analysis in swairm.** Deferred: the owner asked for a log to feed to a model.
