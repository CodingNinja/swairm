---
date: 2026-11-29
---

# Agents hand over at 150k context

Status: Superseded by ADR-0080

## Context

Every turn reads the agent's whole context again, so a long-running agent costs more with each step. The owner
asked that agents with huge contexts hand over.

## Decision

The supervisor reads each agent's context size from its stream ([conduct.go](../internal/app/conduct.go)). At
`max_context` (150,000 tokens by default) it sends `WRAP UP`: save a precise next step and end. At 1.4 times that
it stops the agent. A fresh agent resumes the ticket from its log and its worktree.

## Consequences

- Progress has to be on disk: a builder saves after each step with a note that says the next one.
- Messages reach an agent after every tool call ([hook.go](../internal/app/hook.go)), because one agent was told
  at 150k and was still unaware at 158k.
- `IDEAS.md` holds the open idea of handing over earlier than 150k.

## Considered options

- Wrap up at a context limit and resume with a fresh agent. Chosen: the ticket's log and worktree carry the work, not the context.
- Let one agent run until its ticket is finished. Rejected: the owner asked that agents with huge contexts hand over.
