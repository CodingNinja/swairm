---
date: 2026-11-29
---

# Timing checks only warn

Status: Accepted

## Context

Many agents build and test on one machine at once, so anything that measures time looks slow while the swarm is
busy. A test that fails on a time limit then fails for the machine's load, not for the change. The owner asked for
minimal tests during a build and for timing checks that only warn.

## Decision

A test or check about how long something takes prints a warning and never fails a check or the gate. Perf tests
and benchmarks run through `swairm run --quiet`, which runs them only on a quiet machine (the 1-minute load under
the core count); otherwise it prints `SKIPPED` and exits 0 ([load.go](../internal/app/load.go)).

## Consequences

- A busy machine cannot turn a ticket red.
- A skipped perf test is listed as still to run, not counted as passed.
- Swairm's own tests follow the same rule.

## Considered options

- Warn on time, and run perf tests only on a quiet machine. Chosen: the result then says something about the change.
- Fail a check that runs over its time limit. Rejected: on a busy machine it fails for the load.
