---
date: 2026-11-29
---

# One building ticket per file

Status: Accepted

## Context

Swairm exists so that many agents can build one repository at the same time without colliding. Each builder works
in its own worktree, so two builders can edit the same file and only find out when they land.

## Decision

A live ticket owns a file by its declared `scope` or by a lock taken at `swairm save`
([work.go](../internal/app/work.go)). A ready ticket whose scope overlaps a building ticket's files waits for
them. A save that touches a file another live ticket owns is refused with `BUSY <file> is owned by <id>`, and the
builder undoes the edit or runs `swairm wait free:<file>`. A ticket that changes six or more files in one
directory locks the directory. Files matching `shared` in `swairm.json` (lockfiles, generated files) are never
locked.

## Consequences

- The planner gives parallel tickets scopes that do not share files, and puts a shared interface in an earlier
  ticket the others depend on.
- A ring of tickets waiting for each other's files is reported as a `DEADLOCK` that names who gives way.
- An open-ended ticket is scoped to its notes only, so it does not hold source files for hours.
