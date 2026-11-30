---
date: 2026-11-30
---

# A check tests only the ticket's own changes

Status: Accepted

## Context

Tickets were being checked with the repository's whole test command. A check like that runs the full suite beside
the gate, and it passes only on a green base, so one red test blocks every ticket whether or not the ticket
touched it.

## Decision

An acceptance command tests only what its ticket changes: the test files, packages or paths it touches. It is
never the whole suite, a repository-wide lint or a whole-repository build. A check that runs a command the gate
runs is refused ([gate.go](../internal/app/gate.go)), and `swairm status` lists tickets that still have one as
`NARROW`. Builders do not run the whole suite by hand. When a check
fails on a file that is not the builder's, the builder asks the conductor and does not fix it. The rule is on the
[planner](../internal/app/roles/planner.md) and [builder](../internal/app/roles/builder.md) cards.

## Consequences

- A ticket lands on proof about its own change and is not blocked by somebody else's red test.
- Two changes that pass alone can still break together. The daily gate catches that
  ([0014](0014-the-gate-runs-daily-and-on-request.md)).

## Considered options

- Each check tests its ticket's own changes. Chosen: it is fast and it fails only for the ticket's own work.
- Check every ticket with the full test command. Rejected: it runs the full suite beside the gate and passes only on a green base.
