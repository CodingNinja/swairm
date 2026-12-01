---
date: 2026-12-01
---

# A ticket that holds up a builder is told to land what it has

Status: Accepted. Adds an exception to "only the owner sets the focus" in
[ADR-0027](0027-a-focus-goes-first-and-other-work-fills-free-lanes.md). Amended by
[ADR-0050](0050-a-ticket-held-back-hurries-what-holds-it.md): a ticket that has not started is held up
too, the message's tone follows the most pressing ticket held up, and what a hurried builder left out is handed on.

## Context

A builder that needs another ticket landed runs `swairm wait landed:<id>` and sits there, a lane held, while the
other ticket's builder finishes everything its brief mentions at its own pace. [ADR-0031](0031-a-ticket-someone-waits-on-goes-first.md)
puts a waited-on ticket first in line, but once it is being built nothing tells its builder that someone is
waiting. The owner asked that the blocking builder be told to land what it has as quickly as it can, and to file
what it leaves out as follow-up tickets that are focused, so the waiting builder is freed sooner.

## Decision

The supervisor checks the recorded waits every 30 seconds ([hurry.go](../internal/app/hurry.go)). A ticket's
builder that has waited `hurry_after` minutes (default 2, `-1` off) on a ticket being built holds that ticket up:
by `landed:` or `ticket:`, a `free:` file the ticket holds, a `job:` it started, or a ticket that needs it landed
first. The blocking ticket's builder is sent one `HURRY` message naming who waits and how long: land what the
acceptance lines need now, leave out the rest and file each part with `swairm ticket new --follow-up`. It is told
once per waiter and per start of the ticket (`hurried.json`), so a daemon restart does not repeat it and a fresh
builder on the ticket hears it.

`ticket new --follow-up`, run by a builder, makes a ticket that waits for the builder's ticket and joins its
feature and milestone. While someone waits on the builder's ticket, swairm adds the follow-up to the focus as a
group `id:<new>`: it starts before other ready work once its parent lands, and the group ends by itself when it
lands. The builder does not set the focus itself; swairm does, only in this case.

## Consequences

- Every acceptance line still has to hold: hurrying cuts the extras, not the ticket's checks. A line that is far
  from done still holds the waiter up.
- Only a ticket's builder counts as held up. The owner's own session waiting on a ticket is watching it, and that
  ticket already goes first (ADR-0031). A ready ticket kept from starting by a building ticket's files or deps, with
  nobody waiting, is not hurried either.
- A ticket in review has no builder to tell: it is not hurried.
- The owner sees follow-up groups on the board's focus like their own, and can end one with its ×.

## Options considered

- **A coordinator shift decides whom to hurry.** Rejected: it costs a model's turn each time, and the rule is plain.
- **Hurry as soon as the wait starts.** Rejected: most waits are for a landing already under way; two minutes
  skips those.
- **Let the builder move an acceptance line to the follow-up.** Not done: acceptance lines are never narrowed by
  their own builder, and the waiter may need exactly that line.
- **Mark follow-ups urgent.** Rejected: urgent pauses every other start, and it is the owner's lever.
