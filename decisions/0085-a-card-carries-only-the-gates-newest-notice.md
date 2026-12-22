---
date: 2026-12-22
---

# A card carries only the gate's newest notice

Status: Accepted

## Context

When the gate finds the base red it tells everyone: `RED base <branch> fails the gate since ... Fix ticket fix-N is
filed: keep building`, and `GREEN base ... passes the gate again` when it passes again. A builder at work gets the
notice after its next tool call.

A ticket that starts has read no message yet, so its card listed every message ever sent to everyone under "sent
to <id> and not yet acted on (yours now: act on these first)". Found on 2026-12-22 while measuring what builders
store at their start ([decision 0084](0084-a-builders-instruction-files-go-in-its-system-prompt.md)): in the
repository with the most builders, 18 of the 27 messages on every new card were the gate's, each a red run of
the last three weeks whose fix ticket had long landed. They were about 1.8k of the 2.9k tokens of old messages
that each builder stored at its start and read again on every call, and they told it of failures that no longer
existed.

## Decision

- Of the gate's notices to everyone that a ticket has not read, its card carries only the newest, and only when
  that one is `RED`: the base is red now. A `GREEN` notice and every notice a later one replaced are left off
  (`gateNow` in [talk.go](../internal/app/talk.go)).
- They are marked read with the rest, so they do not come again.
- Nothing else changes: a builder at work gets each notice as it is sent, and what people or tickets send to
  everyone is on a card as before.

## Consequences

- A ticket that starts while the base is green hears nothing from the gate; one that starts while it is red is
  told once, with the fix ticket to leave it to.
- The list no longer grows by a line on every card for each red run a repository ever had.
- A notice whose fix ticket has landed stays the newest, and is shown, until the gate runs again and passes.

## Options considered

- **Only the gate's newest notice, when it is red.** Chosen: the gate's notices are swairm's own, and each
  replaces the one before.
- **The same for what people send to everyone.** Left to the owner (an open question in
  [IDEAS.md](../IDEAS.md)): a rule announced that way reaches every later builder only through this list, and
  nothing says which message still holds.
- **Read the gate's state instead of its last notice.** Not needed: the gate sends `GREEN` whenever a red base
  passes again, so the last notice says what the state is.
