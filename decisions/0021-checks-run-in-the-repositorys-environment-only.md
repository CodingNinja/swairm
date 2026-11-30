---
date: 2026-11-29
---

# Checks run in the repository's environment only

Status: Accepted

## Context

A check used to inherit the environment of whoever ran `swairm done`. `GOFLAGS=... swairm done` once changed what
a check did, and nothing on the ticket recorded it: what verified the ticket was not on the record.

## Decision

A check and the gate get a cut-down environment: `PATH`, `HOME` and the like, plus the variables the repository
declares under `env` in its `swairm.json` ([job.go](../internal/app/job.go)). Nothing else comes from the caller.
Anything more a check needs is declared in `env` or written in the command itself. A job started with
`swairm run` gets the repository's `env` as well.

## Consequences

- The same check gives the same result whoever runs it, and what verified a ticket can be read from the ticket
  and the repository.
- A variable set on `swairm done` does not reach a check. The builder card says so.

## Considered options

- A fixed short environment plus the repository's `env`. Chosen: what a check ran with is written down.
- Inherit the caller's environment. Rejected: a variable in one shell changed a check with no trace.
