---
date: 2026-11-29
---

# Four short role cards

Status: Accepted

## Context

The kit had ten role cards. They averaged 7.3 KB and were read 3,393 times: 15 MB of output, the largest single
cost in the transcripts. An agent gets its card at every start, so each byte is paid once per start.

## Decision

There are four cards: [builder](../internal/app/roles/builder.md), [reviewer](../internal/app/roles/reviewer.md),
[conductor](../internal/app/roles/conductor.md) and [planner](../internal/app/roles/planner.md), each about 2 KB
or less. The architect, PM, senior, git and QA roles fold into the conductor and the reviewer. The cards are built
into the binary ([roles.go](../internal/app/roles.go)): the daemon puts a card in its agent's system prompt, and a
session reads one with `swairm role <name>`.

## Consequences

- A test fails a card over 2,100 bytes. The limit was 1.5 KB at first; three cards were over it, so it became 2 KB
  on 2026-11-30.
- A line goes on a card only if an agent acts on it and no command's own output already says it.
- `IDEAS.md` holds the open question of how to cut the cards further.

## Considered options

- Four cards of about 2 KB. Chosen: the cards are read at every start, so their size is the largest cost to cut.
- Ten cards, one for each process role. Rejected: they averaged 7.3 KB and were read 3,393 times.
