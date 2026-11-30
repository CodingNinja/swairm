---
date: 2026-11-30
---

# The gate runs daily and on request

Status: Superseded by ADR-0025

## Context

A ticket's own checks are narrow, so two changes that each pass alone can break together. Something has to run the
repository's full test command on the base. The first design ran it every few landings (five by default). Runs of
the full suite were where builders' time went, and a red base blocked tickets that had nothing to do with it.

## Decision

`gate` runs the repository's full test command on the base once a day and on request
([gate.go](../internal/app/gate.go)). The daily run is at `gate_at` (03:00 local by default); a machine that was
off then runs it at its next tick, if landings are untested. On request means `swairm gate` or the board's button.
A landing never starts it, and neither does the fix ticket's landing. On red it files a priority-1 fix ticket
naming the landings since the last green, and tells everyone. The fix ticket checks only the tests that failed,
found in the gate's log by the repository's own `gate_rerun` rules; when no rule matches, its check is the full
gate.

## Consequences

- A break between two tickets is found up to a day later. That is the accepted cost.
- After the fix lands, `swairm status` says "red, fix landed, not re-tested yet" until the next run.
- The gate is the only thing that runs the full suite ([0015](0015-a-check-tests-only-the-tickets-own-changes.md)).

## Considered options

- Once a day and on request. Chosen: the full suite runs once, off to the side, and names the landings to suspect.
- After every few landings, five by default. Rejected: it was the first design, and the owner replaced it on 2026-11-30 because full-suite runs were where builders' time went.
- After every landing. Rejected: the same cost, paid on every ticket.
