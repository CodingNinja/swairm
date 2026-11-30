---
date: 2026-12-01
---

# A ticket's files give way to the ticket it waits on

Status: Accepted. Amends [ADR-0011](0011-one-building-ticket-per-file.md).

## Context

A building ticket owns the files its scope names, and a ticket whose scope overlaps them does not start until it
lands (ADR-0011). A builder split part of its work into a new ticket and made its own ticket depend on it. Both
scopes named one file. The new ticket could not start because the building ticket held that file, and the building
ticket could not land until the new one did. Neither could move, nothing reported it (the deadlock check sees only
waits, not starts held back by files), and six other tickets waited behind the pair for over three hours. A
ticket's builder running `swairm wait landed:<id>` on a ticket that shares its files is the same trap.

## Decision

A live ticket's scope and locks do not hold files against a ticket it waits on: one of its deps or theirs, or a
ticket its builder waits for with `wait landed:` or `ticket:` while that wait lasts (`holders` in
[work.go](../internal/app/work.go)). That ticket starts, saves and takes the file's lock as if the waiter held
nothing there. The waiter keeps holding the file against every other ticket, and while the ticket it waits on holds
the lock, the waiter's own save of that file is refused until it lands. Two tickets that each wait on the other
both keep holding: that is a deadlock to report, and both must not edit the file.

## Consequences

- The ticket waited on lands first in any case, so the waiter takes its change when it rebases. If both changed
  the file, the waiter resolves the conflict at its rebase, as for any other landing.
- The board's "files of" note, `start`, `start --next`, `wait ready` and `ticket set scope=` all see the same rule.
- A wait for `free:` or `job:` does not count: it does not say the waiter needs the other ticket landed.

## Options considered

- **Report the pair as a deadlock and leave it to the conductor.** Rejected: the conductor would make the same
  scope edit by hand, after the time spent noticing.
- **Take the shared file out of the waiter's scope when the dep is added.** Rejected: the waiter may already have
  changed it, and its scope says what it may change once the other has landed.
- **Refuse a dep whose scope overlaps the building ticket.** Rejected: splitting work out of a building ticket is
  what hurry ([ADR-0043](0043-a-ticket-that-holds-up-a-builder-is-told-to-land-what-it-has.md)) asks builders to do.
