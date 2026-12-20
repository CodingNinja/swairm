---
date: 2026-12-21
---

# A landing changes only what the ticket changed

Status: Accepted.

## Context

Landing read the base branch by name twice: once to rebase the ticket onto it, and again to squash (`git reset
--soft <base>`) or to make the merge commit (`commit-tree -p <base>`). In one swarm the owner committed on the base
outside swairm in the two seconds between the two reads. The squash put the ticket's tree, rebased onto the older
base, on top of the owner's commit. The landing commit removed the owner's four lines from a file the ticket never
touched, and the fast-forward accepted it because the commit was a child of the new base. Nothing said so: the
builder's summary named only its own files, and the gate that might have caught it was already red. With the
`rebase` strategy the same race failed the landing instead, with a message that blamed the main checkout.

## Decision

- Each try at landing reads the base once, as a commit, and builds everything on that commit: the rebase, the
  squash or the merge commit ([work.go](../internal/app/work.go), `landingCommit`).
- The base moves only from that commit. It is a fast-forward in the main checkout after checking that the base
  has not moved, or otherwise a compare-and-swap of the branch (`moveBase`). If the base moved meanwhile, the
  landing is built again on the new base, up to five times. After that nothing lands and the builder is told to
  run `swairm done` again.
- Before the base moves, the landing commit's changes are compared with the ticket's own (its commits against
  where its branch left the base). A landing that would change any other path is refused: nothing lands, the
  builder is told why, and the event log records `REFUSED landing`.

## Consequences

- A commit made on the base while a ticket lands, by swairm or anyone else, is never undone by the landing. All
  three strategies are tested with a commit made between the rebase and the move.
- A landing in a repository whose base moves often may be built a few times; each build is a rebase and a commit.
- The guard costs two `git diff --name-only` runs per landing. It cannot fire unless the landing code is wrong
  again, which is what it is for.

## Considered options

- Refuse a landing that changes a path outside the ticket's scope. Rejected: scope is a claim used for
  scheduling, not a fence. Builders save files outside their scope and lock them as they do, and the hotspot
  health check exists because many landed tickets change files that no scope names. The guard compares with the
  ticket's own commits instead, which is the change the builder made.
- Hold the base still while landing (a lock that commits outside swairm would have to respect). Rejected: swairm
  cannot make the owner's `git commit` wait, and the compare-and-swap gives the same safety without it.
