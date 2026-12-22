---
date: 2026-11-30
---

# Three heavy jobs per machine, whatever the load

Status: Accepted. Its rule that no repository has a heavy slots setting of its own is superseded by ADR-0088.

## Context

An agent editing files is light; its builds and test suites are what cost. A pool of five heavy slots had let
several suites and native builds run at once, each using every core. Two rules that read the machine's load were
tried on 2026-11-30 and replaced the same day. The owner's summary was that heavy jobs and bad gates were the
problem, not builders.

## Decision

At most three heavy jobs run on the machine at once, across every repository, whatever the load
([load.go](../internal/app/load.go)). Builders fill their lanes whatever the load. A check is heavy only when the
repository says so: a word in its `heavy_checks`, or the `--heavy` marker. A repository's `heavy_alone` words name
commands that work on data outside their worktree: those run one at a time there. A free slot goes to the waiting
repository that holds the fewest, then to a red base's fix, then to whoever has waited longest
([job.go](../internal/app/job.go)). No slot is kept for a repository that is not waiting.

## Consequences

- The machine's load decides one thing only: `swairm run --quiet` runs perf tests and benchmarks on a quiet
  machine, and otherwise prints `SKIPPED`.
- The per-repository `heavy_slots` setting is gone.
- Ten builders can edit at once, but only three builds or suites run.

## Considered options

- A fixed cap of three heavy jobs and no load rule. Chosen: heavy jobs were the cost, and a fixed cap is simple to reason about.
- Hold new builders back while the load is high. Rejected: builders waited up to 55 minutes with tickets ready.
- Let a heavy job take a slot only while the load is below the core count. Rejected: it was replaced the same day by the fixed cap.
- A pool of five heavy slots. Rejected: several suites and native builds ran together, each using every core.
