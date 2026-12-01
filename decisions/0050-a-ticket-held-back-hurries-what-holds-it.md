---
date: 2026-12-01
---

# A ticket held back hurries what holds it, in the tone of its priority

Status: Accepted. Amends [ADR-0043](0043-a-ticket-that-holds-up-a-builder-is-told-to-land-what-it-has.md).

## Context

Hurry (ADR-0043) told a building ticket to land what it has only when another ticket's builder sat in `swairm
wait` on it. A ticket that had not started yet, kept back by a building ticket, hurried nothing. It might need that
ticket landed, directly or through its deps, or the building ticket might hold files it changes. The building
ticket then finished every extra its brief mentioned at its own pace. Meanwhile urgent work stops all other starts,
so lanes sat idle. The owner asked for the fastest path to urgent and focused work, and a softer nudge when only
plain work waits. They also asked that what a hurried builder leaves out reach the builder who starts next.

## Decision

A ticket that has not started counts as held up, as a waiting builder does
([hurry.go](../internal/app/hurry.go) `heldUp`), by each building ticket that:

- it needs landed, through any of its deps, or
- holds files it changes (its scope or locks), while the ticket is otherwise ready.

Once that has lasted `hurry_after` minutes, the blocking builder is told, in the tone of the most pressing ticket it
holds up:

- **Urgent** (an urgent ticket, or the builder of one, waits): `HURRY urgent`. Wrap up now and run nothing beyond
  what `swairm done` runs. If finishing will take long, file what is left as follow-ups and land the smallest change
  the acceptance lines accept, or give back the files it needs by undoing the change to them.
- **Focused** (a focused ticket waits, or any other waiting builder, which holds a lane idle): `HURRY focused`.
  Write the core change, then stop writing more tests and running long or heavy builds unless the acceptance lines
  need them. Do not stop short of the acceptance lines. File what is left as follow-ups.
- **Normal** (only plain tickets wait): `BLOCKING <n> tickets cannot start until you land: <ids>`. Work fast, and
  if many wait, file the parts that are not critical (extra tests, polish) as follow-ups.

Urgent and focused are told once per held ticket, start and tone, so a ticket that turns urgent is told again.
`BLOCKING` goes once per start, and only when nothing else was told. The clock for a ticket that has not started
begins when the supervisor first sees the hold, and a daemon restart starts it again. A follow-up (`ticket new
--follow-up`, which now records its parent in `follow_up_of`) holds nothing up unless the owner makes it urgent. It
waits for its parent by design. Follow-ups go into the focus only while their parent holds up urgent or focused
work or a waiting builder.

Each `HURRY` asks for the done summary to say what was left out or not verified. That summary is handed on: the
held ticket's start card and a waiting builder's `wait landed:` show a `HANDOFF` line with it, and the follow-ups
still to land. The card's `dep <id>:` line gives way to it.

## Consequences

- Urgent and focused work gets the fastest path, and plain work gets a nudge, with no coordinator turn.
- Landing is still verified: `swairm done` refuses a ticket whose acceptance lines fail, whatever the tone. Hurry
  cuts extras, never acceptance checks. An unchecked landing that turns the base red stops more work than it saves.
- Most building tickets with dependents get one `BLOCKING` line two minutes in: one message per start.
- An awaited ticket in review is still not hurried: it has no builder to tell.
- After this deploys, a ticket already told under ADR-0043 can be told once more: the record now keys on the tone.

## Options considered

- **A coordinator shift hurries the blocker and relays what it left out.** Rejected for the same reason as in
  ADR-0043: a model's turn each time, for a plain rule. Swairm itself puts the hand-off on the card.
- **Let the hurried builder land without its acceptance checks, and hand the checks to the next ticket.**
  Rejected: a red base stops every start until it is fixed, and the next builder would inherit a breakage it did
  not cause.
- **Hurry only when a lane is free.** Rejected: urgent work stops other starts anyway, and focused work takes the
  next lane to free up, so the hold costs time whether or not a lane is free now.
- **Tell a blocker again each time another plain ticket starts waiting.** Rejected: the nudge is the same, and every
  message costs the builder tokens.
