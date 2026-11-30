---
date: 2026-11-29
---

# The supervisor is a plain loop, not a manager agent

Status: Accepted

## Context

The kit kept the swarm moving with process agents. The transcripts showed that lead dev, git, PM, QA, senior and
architect agents spent 55 to 81 % of their tool calls on swairm itself, and that 548 lead-dev agents were spawned
only to check tickets.

## Decision

The daemon runs one supervisor per repository, and it is a plain loop with no model
([conduct.go](../internal/app/conduct.go)). It keeps the builder lanes full, claiming each ticket and passing its
card in the agent's prompt. It starts a reviewer when the review queue has work, and a coordinator only when there
are new messages or questions for it. Every agent is a fresh headless session. The session the owner talks to is
only a front end.

## Consequences

- Supervising costs no tokens. A model runs only to build, to review, or for a short coordinator shift.
- An agent that ends without finishing puts its ticket back with a back-off; after four tries the ticket goes on
  hold and the conductor hears.
- An agent that dies within a minute pauses launching, because that is usually a usage limit.
- Each agent's cost is recorded on its ticket.

## Considered options

- A plain loop inside the daemon. Chosen: filling lanes and starting agents needs no judgement.
- Manager agents for lead dev, PM, QA, git, senior and architect. Rejected: they spent 55 to 81 % of their tool calls on coordination.
- A long-lived coordinator session. Rejected: the owner could not close it without losing the swarm.
