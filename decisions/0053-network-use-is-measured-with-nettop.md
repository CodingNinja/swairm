---
date: 2026-12-01
---

# Network use is measured per process with nettop, on macOS

Status: Accepted. Extends [ADR-0036](0036-cpu-and-memory-are-measured-as-activity-monitor-measures-them.md). Amended by [ADR-0055](0055-a-cards-network-is-a-running-total.md): a card shows a total.

## Context

The owner asked for network use beside CPU and memory everywhere the board shows them: a ticket's card, a job's
card, a running command in a transcript, and the header's machine pill with what makes it up. macOS counts each
process's bytes in and out, and `nettop` reports them. Linux has no per-process count without root.

## Decision

The daemon runs one `nettop -P -x -L 1 -J bytes_in,bytes_out` report every 15 seconds ([netsample.go](../internal/app/netsample.go)),
and turns two reports in a row into each process's KB per second. The shared process snapshot carries the rates,
so network adds up over an agent's or a job's process tree the way CPU and memory do. A report takes `nettop`
about five seconds of waiting and almost no CPU, so it runs in its own loop. Network shows only where the loop runs:
macOS with `nettop` on the path.

## Consequences

- A process that starts and ends between two reports is not counted, such as a short download. Long transfers,
  servers and agents' own traffic are.
- Every board view of CPU and memory shows network too. `swairm jobs` in the terminal does not: only the daemon
  samples.

## Options considered

- **One `nettop` streaming for the daemon's life, as `top` does.** Rejected: `nettop` holds its output back when
  it writes to a pipe, and no report arrived in nine seconds.
- **One-second delta reports (`-d -L 2`).** Rejected: they see one second in fifteen.
