---
date: 2026-11-30
---

# The order tickets start in

Status: Accepted. Supersedes "urgent tickets build one at a time" in
[ADR-0027](0027-a-focus-goes-first-and-other-work-fills-free-lanes.md) and the ranking in
[ADR-0031](0031-a-ticket-someone-waits-on-goes-first.md).

## Context

Urgent tickets built one at a time: with five lanes and five urgent tickets, four waited while the lanes stayed
idle. Within a rank tickets went by priority, so the dep at the head of a long chain to an urgent ticket could sit
behind a short one. The rule for which ticket starts next was spread across urgent, focus and waits.

## Decision

`start --next` and the daemon's lanes pick the next ticket by rank ([work.go](../internal/app/work.go)
`startOrder`):

1. Urgent tickets and the unlanded deps they wait for. While any is unfinished nothing else starts. They fill every
   lane; when every lane is busy and none of them is building, one starts at once beside the lanes.
2. A fix for a red base (milestone `fix`, filed by the gate).
3. A ticket someone waits on, from an agent or the owner's own session (`wait landed:`, `ticket:`, `free:` for the
   ticket holding the file, `job:` for the ticket that started it), and its deps.
4. The owner's focus and its deps.
5. The rest.

Within a rank, a ticket whose builder went quiet is taken over before new work starts. In ranks 1 to 4 the goal is
to finish particular tickets soonest, so the ticket heading the longest chain of unfinished tickets waiting on it
goes first, then priority. The rest go by priority, then that chain. Last, id. Ranks 1 to 3 also go first for a
heavy slot. The board's Next up list shows the same order.

## Consequences

- Several urgent tickets build side by side, so urgent work finishes sooner and uses more of the machine.
- A low-priority dep that blocks a long chain to an urgent, awaited or focused ticket starts before high-priority
  work of the same rank.
- A builder that went quiet on an unranked ticket no longer goes before urgent or awaited new work.

## Options considered

- **Urgent stays one at a time.** Rejected: the owner wants every lane on urgent work.
- **Critical path first for every rank.** Rejected for the rest: there the owner's priority is the only intent.
- **A red base's fix above urgent.** Rejected: the owner marks urgent deliberately; tickets still land while the
  base is red (ADR-0016).
