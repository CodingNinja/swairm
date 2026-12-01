---
date: 2026-12-01
---

# A daily health check reports how a repository is set up

Status: Accepted. Its rule that a run from doctor tells nobody is superseded by ADR-0060.

## Context

A repository can be set up badly for swairm without anything saying so: a typo in a `swairm.json` key (`shraed`)
is silently ignored, a never-lock glob matches nothing, a gate command cannot run. The owner finds out only when
work goes wrong. Doctor already warned about one such thing (changed files in the main checkout on the base), in
its own ad hoc way.

## Decision

- **Plain Go checks, no agent, no tokens.** A check is a function in a registry (`healthChecks` in `health.go`):
  a name and `run(r) []Finding`. Each later check lives in its own file and appends itself in an `init()`, so
  `health.go` is not edited for it.
- **They only report.** No check edits `swairm.json`, `.gitignore` or any other committed file of the repository.
  Each finding carries the exact `swairm config ...` command or file edit that fixes it.
- **A finding** has a stable id, the check's name and a subject (`unknown-key:shraed`), a severity (`warn` or
  `info`), a message, its fix and when it was first seen. The id is what an ignore and "new" are matched on, so both
  survive runs.
- **Bounded.** A check reads at most the first 2 KB of a file and skips files over 1 MB (`healthFileHead`); each
  check reports at most 20 findings, then one `and N more`. A check that fails (panics) is one `info` finding; a
  run never fails anything.
- **One place to see them: `swairm doctor`.** After its own output it runs the checks and prints each finding not
  ignored as `HEALTH <id> <message>. fix: <command>`; with none, nothing. `doctor --ignore <id>` keeps one out of
  doctor and notifications; `doctor --ignored` lists them. No new command.
- **The daemon runs them on its own** for every registered repository, whether or not its agents are on: when the
  last run is 24 hours old or more, and once after each gate run (the gate's last run is newer than the health
  run). It looks once a minute.
- **Kept** in `health.json` in the repository's state: the last run, its findings, the ignored ids.
- **New findings notify.** A finding the previous run did not have and the owner does not ignore sends one
  notification of the tag `health` (in the standard profile) naming the count and the first finding. The same
  findings again send nothing. A run from doctor records its findings but tells nobody: the owner is reading them.
- The old main-checkout warning is now the `main-changed` check, with the same text.
- The first check, `unknown-key`: a key in `swairm.json` swairm does not know, named with the nearest known key by
  edit distance; a machine setting written there is reported too.

## Consequences

- A finding seen by doctor first is never notified: doctor's run counts as seen.
- A finding that goes away and comes back is new again, with a new first-seen time.
- Ignores are kept per repository in its state, not in a committed file; an ignore is undone by editing
  `health.json`.
- Checks run in the daemon's process: one that hangs would hold the daemon's health loop (not the board or the
  supervisors). Each check must stay bounded.

## Options considered

- **An agent that reviews the setup.** Rejected: tokens on every run, and answers that vary; the problems are
  mechanical.
- **Checks that fix what they find.** Rejected: `swairm.json` and `.gitignore` are the repository's own committed
  files; swairm says the fix and the owner makes it.
- **A new `swairm health` command.** Rejected: doctor is already where the owner looks for what is wrong.
- **Run the checks on every daemon pass.** Rejected: most findings change only when the repository's setup does;
  daily, and after a gate run, is enough and cheap.
