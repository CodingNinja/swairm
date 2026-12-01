---
date: 2026-12-01
---

# A doctor run by an agent notifies new health findings

Status: Accepted

Supersedes the rule in ADR-0059 that a run from doctor tells nobody.

## Context

ADR-0059 made doctor's health run record its findings without notifying, because the owner is reading them. When an
agent runs `swairm doctor --fix` (the conductor card says to), nobody reads them: the run stores the findings as
seen, the daemon's next run finds nothing new, and the owner is never told.

## Decision

- A doctor run notifies new findings (tag `health`, same text as the daemon's) when `SWAIRM_AGENT` is set in its
  environment, the test swairm uses everywhere to tell an agent from the owner. The owner's own run stays quiet.
- Nothing else changes: ignored findings are never notified, the same findings again send nothing, and doctor
  prints the `HEALTH` lines to whoever ran it.

## Consequences

- ADR-0059's first consequence holds only for the owner's doctor runs: a finding an agent's doctor sees first is
  notified, once.

## Options considered

- **A flag on doctor.** Rejected: agents would have to remember it; the environment already says who is running.
- **Leave the daemon to notify.** Rejected: the agent's run has already stored the findings as seen.
