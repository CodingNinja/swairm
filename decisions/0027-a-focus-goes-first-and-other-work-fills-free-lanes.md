---
date: 2026-11-30
---

# A focus goes first, and other work fills free lanes

Status: Accepted; one focus per repository superseded by ADR-0030

## Context

The owner wants one feature finished before the rest: the tickets picked up next should be that feature's, or
the tickets it waits for. A feature is not the only way the owner groups work. They also pick by label, area,
type or milestone, the same groups the board's filters use. The only lever until now was urgent, which pushes one
ticket through by pausing every other start. That is right for one hot ticket on a quiet machine, but not for a
feature of many tickets: a feature's tickets wait on each other, so most of them are never ready at the same
moment, and a pause would leave lanes idle for hours.

## Decision

The owner sets one focus per repository: `swairm focus epic:<e> label:<l> type:<t> area:<a> milestone:<m> id:<t>`,
or from the board ([focus.go](../internal/app/focus.go)). Terms match the way the board's filters do. Epic, type,
milestone and id terms of one kind mean either value; label and area terms of one kind mean all of them; different
kinds narrow each other. The tickets the focus matches, and the unlanded tickets they wait for, rank ahead of every
other ready ticket in `start --next` ([work.go](../internal/app/work.go)). Only a red base's fix and a ticket a
live builder waits on rank higher. Other work starts only when no focused ticket is ready, so no lane sits idle.
The focus ends by itself once every ticket it matches has landed or been cancelled. Only the owner sets it, from
their own session or the board.

Urgent is the same thing narrowed to single tickets, plus one more step. It uses the same set of "these tickets and
what they wait for" and the same ranking. Its extra step is the pause: while it lasts, nothing else starts.

## Consequences

- One focus per repository: setting another replaces it, and a focus that needs two features names both
  (`epic:a epic:b`).
- A lane can take other work while the focus waits on a dep that is being built, and that work may hold files a
  focused ticket needs later. The focused ticket then waits for those files like any other ticket.
- A term no ticket has is refused, with the values in use, so a typo cannot set a focus that matches nothing.

## Options considered

- **Only focused work starts, like urgent.** Rejected: lanes sit idle while the feature's chain of deps lands one
  ticket at a time.
- **A focus per feature only** (`epic focus <id>`). Rejected: the owner also groups work by label, area and type.
- **Several foci in a ranked list.** Not built: no project has needed more than one at a time.
