---
date: 2026-11-30
---

# Every limit is a setting

Status: Accepted

## Context

The limits the daemon acts on were constants in the code: how often a reviewer comes back to an unchanged queue,
how many tickets it reviews, how many tries a ticket gets before it is held, when an agent past `WRAP UP` is
stopped, how long launching pauses after an agent fails at once, how often the Stop hook sends a builder back, how
many investigators run and for how long, how long a conductor session counts as there, when a directory is locked
whole, and the machine's heavy slots. Changing one meant a new build. The settings that were already in
`swairm.json` could only be changed by editing the file, a typo in a key was silently ignored, and nothing showed
the values in effect. `board_port` was read from `swairm.json` but the daemon, which serves one board for the
machine, never used it.

## Decision

A limit swairm acts on is a setting with its old value as the default. One command, `swairm config`, lists every
setting with the value in effect and where it comes from, and `swairm config key=value` sets one after checking
its type (`key=` puts the default back; `stuck.job=45` sets one part of an object). Repository settings stay in
`swairm.json`. What every repository on the machine shares (`heavy_slots`, `board_port`) goes in the machine's
`~/.swarm/config.json`, and `swairm config` writes each key to its own file. The daemon rereads `swairm.json` when
it changes.

Plumbing stays in the code: cache times, sampling rates, retry intervals, the daemon's own start-up timeouts and
the wait deadline that follows Claude Code's Bash timeout. None of them is a choice a repository makes.

## Consequences

- [0017](0017-three-heavy-jobs-per-machine.md) stands: three heavy jobs per machine, whatever the load. Three is
  now the default of the machine's `heavy_slots`, which is still one pool for every repository, never a
  per-repository count.
- [0010](0010-agents-hand-over-at-150k-context.md) stands: 150k is the default of `max_context`, and the stop at
  1.4 times it is the default of `stop_context`.
- A new setting is a field in `Config` or `MachineConfig` and a line in `swairm help config`; a test fails when
  the line is missing, and `swairm config` lists it with no other change.
- `swairm config` names keys in `swairm.json` that swairm does not know, and a machine key left there.

## Considered options

- One command over both files, each key in a fixed place. Chosen: the owner sets a value without knowing which
  file holds it.
- Leave the constants and document `swairm.json` better. Rejected: the owner asked to change them without a build.
- A machine file that also gives defaults for every repository setting. Rejected: two places for one value make
  "where does this come from" a question; nothing needs it yet.
- A per-repository `heavy_slots`. Rejected again, as in 0017: the pool is the machine's.
