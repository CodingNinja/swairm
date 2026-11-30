---
date: 2026-11-30
---

# A start cut off by a restart is resumed at once

Status: Accepted

## Context

Starting a ticket takes several steps: mark it building and record a heartbeat, make its worktree (a checkout
that takes a while on a big repository), then start its builder. A deploy restarts the daemon, and a restart in
the middle left the ticket building with a fresh heartbeat and nobody on it. Nothing took it until
`stale_minutes` (20 by default) had passed, and the board said only that no daemon agent was on it. A builder
run by hand has the same steps, so its start can be cut off the same way.

## Decision

The process starting a ticket writes its pid to `starting/<id>` from the claim until the builder runs
([store.go](../internal/app/store.go), [work.go](../internal/app/work.go)). `swairm start` drops the mark when it
finishes; the daemon keeps it through `start --next` and drops it just before it starts the builder
([conduct.go](../internal/app/conduct.go)). A building ticket's start counts as cut off when its mark names a
process that is gone, or when it has no mark and no worktree, since every builder has one. A cut-off start counts
as never heard from, so every rule that already looks at a stale ticket takes it at once: `start --next` resumes
it ahead of new work, `start <id>` no longer answers BUSY, an urgent ticket no longer holds back other starts, and
the board says the start was cut off.

On SIGTERM, which is how a deploy restarts it, the daemon finishes its current tick, starts nothing more and exits
([daemon.go](../internal/app/daemon.go)). Its agents run on and the next daemon adopts them.

## Consequences

- A restart costs a cut-off ticket one free lane, not 20 minutes.
- The mark is dropped before the builder starts, never after it. A daemon killed between the two leaves a ticket
  that waits for `stale_minutes` as before. The other order could leave a running builder whose ticket looked cut
  off, and a second builder would be put on it.
- A pid that has been reused by another process makes a cut-off start look live, so it falls back to
  `stale_minutes`.
- launchd kills a daemon that takes longer than its exit timeout (20 seconds) to finish its tick. The mark covers
  that case.

## Considered options

- Mark the claim with the starter's pid and count a gone starter as never heard from. Chosen: one rule in the one
  place every staleness check already reads.
- Count any building ticket without a worktree as cut off, with no mark. Rejected on its own: a start in progress
  has no worktree yet, so a second claimer could take the ticket during the checkout. It is kept only for tickets
  with no mark at all, which a start by an older binary leaves.
- Make the worktree inside the claim lock. Rejected: every claim would wait behind a slow checkout, and a killed
  claim would still leave the ticket building.
- Only exit cleanly on SIGTERM. Rejected on its own: a forced kill or a crash still cuts a start off.
