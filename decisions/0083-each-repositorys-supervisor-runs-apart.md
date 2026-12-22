---
date: 2026-12-22
---

# Each repository's supervisor runs apart, and a worktree reset runs beside its pass

Status: Accepted

## Context

The machine daemon ran every repository's supervisor in one loop, one pass after another, with a second's sleep
between rounds. A pass filled its repository's lanes inline: claim a ticket, run `worktree_reset` in its
worktree, start the builder, and again until the lanes were full.

A repository whose `worktree_reset` takes about two minutes restarted with many lanes to fill. Its one pass ran
for tens of minutes, a reset per builder. For all that time no other repository had a pass: another repository
with 32 ready tickets and 8 lanes started no builder for over ten minutes, its lane changes from the board were
not taken up, and nothing said why. The repository with the slow reset fared no better inside its own pass: its
running agents were not reaped and their context limits were not checked while the resets ran. The owner: the
daemon should treat the repositories separately.

## Decision

- The daemon runs each repository's supervisor in a goroutine of its own, a pass a second. Its main loop only
  starts a supervisor for a repository whose agents are on and forgets one whose loop has ended. The caches the
  passes share were already locked, as the board's server runs beside the loop.
- `worktree_reset` runs beside the pass, in a goroutine of its own with its own copy of the repository's
  settings. The pass goes on; when the reset ends, the next pass starts the builder with the reset's result first
  in its task, as before. A ticket whose reset runs counts towards the lanes, so no extra ticket is claimed. Its
  start mark names the daemon, which is alive, so it is not taken for a start cut off.
- On a restart each supervisor finishes its pass, waits for the resets still running, and starts their builders,
  so no ticket is left half started and no reset runs on beside the next daemon's. On `daemon --stop` and
  `conduct off`, a supervisor ends once no agent runs and no reset is left.
- The foreground supervisor (`conduct --here`) counts a running reset as work, so `--until-idle` waits for it.

## Consequences

- One repository's resets, checkouts or other slow steps no longer hold up any other repository's launches,
  reaping, context limits or lane changes, and a repository's own resets no longer hold up its other work.
- The daemon's log interleaves the repositories' lines as they happen.
- A deploy can wait for a reset in flight, up to its ten-minute limit, before the daemon exits.

## Options considered

- **A goroutine per repository and resets beside the pass.** Chosen.
- **At most one launch per repository per round.** Rejected: each other repository still waited for one reset
  per round, and the repository's own context limits waited for each.
- **A goroutine per repository only.** Rejected: the repository with the slow reset would still not check its own
  agents' context limits for minutes at a time.
- **A status line saying launching waits behind another repository.** Not needed once nothing waits.
