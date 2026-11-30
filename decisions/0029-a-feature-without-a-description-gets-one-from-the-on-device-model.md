---
date: 2026-11-30
---

# A feature without a description gets one from the on-device model

Status: Accepted

## Context

[Decision 0028](0028-a-feature-is-made-with-a-description.md) requires a description for every new feature. Every
feature made before it has none, and so has a feature only tickets name. Their cards in Features said "No
description yet". The board already describes each ticket with the Mac's on-device model, which sends nothing off
the machine.

## Decision

A feature with no description of its own gets one from the on-device model ([summary.go](../internal/app/summary.go)).
The daemon gives the model the feature's name and the titles of its tickets that are not cancelled, two features
per pass beside the ticket lines. The description goes in the epic's record with `brief_by: "ai"` and `brief_from`,
a hash of what it was written from. When that changes (a ticket added, moved, retitled or cancelled) it is written
again. A description a person gives (`epic new --brief`, `epic set brief=`) clears both marks and is never
replaced, even if it arrives while the model is still writing. The card marks the model's descriptions with "AI".

## Consequences

- Without Apple Intelligence (or off macOS) nothing changes: those cards still say "No description yet".
- A feature with no tickets is not described: there is nothing to describe it from.
- When the model gives nothing for a feature, it is not asked again until the feature's tickets change. An earlier
  AI description stays.
- `brief_by` and `brief_from` are swairm's keys: `epic set` refuses them.
- A feature merged into another does not pass on an AI description; the kept feature's is written again.

## Options considered

- **Write it from the tickets' briefs too.** Not built: titles are enough to say what a feature is, and the
  briefs of a large feature would overflow the model's short context.
- **Write it once and keep it.** Rejected: the owner asked that it follow the feature as tickets join it.
