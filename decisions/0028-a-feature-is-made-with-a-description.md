---
date: 2026-11-30
---

# A feature is made with a description

Status: Accepted

## Context

The board's Features view shows each feature as a card, and the owner reads a feature by its description. Features
were made two ways: `swairm epic new`, where the brief was optional, and by any ticket that named an epic not yet in
use. Most features came from tickets, so most had no description, and nothing asked anyone to add one.

## Decision

A new feature needs a description. `swairm epic new <id or "Name"> --brief "..."` refuses a new feature with no
brief, or a blank one ([epic.go](../internal/app/epic.go)). A ticket can only name a feature in use: `ticket new`,
`ticket import` and `ticket set epic=` refuse a new one and say the `epic new` command that makes it. The name
still matches with other capitals or spaces (`WEB-APP`, `Web App` for `web-app`).

## Consequences

- A planner makes each new feature before its tickets: one more command per feature, not per ticket.
- An import that names a new feature skips those tickets and imports the rest; once the feature exists, importing
  again adds them.
- Features made before this, and those only tickets name, keep working. The on-device model describes them
  ([decision 0029](0029-a-feature-without-a-description-gets-one-from-the-on-device-model.md)); until it does, their
  cards say "No description yet", and
  `swairm epic set <id> brief="..."` adds one.

## Options considered

- **A ticket still makes a new feature, with a note asking for a description.** Rejected: notes are skipped, and
  the features this was for were all made that way.
- **Require a description only on `epic new`.** Rejected: tickets would still make features without one.
