---
date: 2026-11-29
---

# State is JSON files in the git common dir

Status: Accepted

## Context

In most sessions the owner asked "Can I close you now without losing anything?". A session that holds the swarm's
state cannot be closed, and its context only grows. State kept in the working tree would differ between worktrees
and show up in `git status`.

## Decision

All of a repository's swarm state is plain JSON files under `<git common dir>/swarm/`: tickets, messages,
questions, locks, jobs, check results, agents and the gate. Every worktree shares that directory and it is never
committed. Each record is a whole file, written to a temporary file and then renamed
([store.go](../internal/app/store.go)), and a ticket is changed under its own lock
([ticket.go](../internal/app/ticket.go)). The machine's own part (the registry of repositories, the heavy-slot
locks, the daemon's record and logs) is in `~/.swarm/`.

## Consequences

- Any session can be closed at any time and any other session can take over.
- The state never conflicts between worktrees and never dirties the main checkout.
- There is no database and no service to keep running.
- `swairm ticket export` writes the tickets out for a backup or a commit, and `swairm ticket import` reads them.
- Formats change in place: on-disk format migrations are out of scope.

## Considered options

- JSON files in the git common dir. Chosen: every worktree sees the same state and git never sees it.
- State held by a long-lived coordinator session. Rejected: closing the session lost it.
- State files in the working tree. Rejected: they conflict between worktrees and dirty the main checkout.
- A service with a database, as in the old plan. Rejected: a service did not help an agent land a ticket.
