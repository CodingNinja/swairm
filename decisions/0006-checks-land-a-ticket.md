---
date: 2026-11-29
---

# Checks land a ticket; a reviewer only where no command can prove it

Status: Accepted

## Context

In the kit an agent checked every ticket before it landed: 548 lead-dev agents were spawned for that. Most of
those tickets could have landed on their own checks.

## Decision

An acceptance line may carry a command (`text :: command`). `swairm done` runs every command and lands the ticket
when all of them pass ([work.go](../internal/app/work.go)). A line without a command, or `review: true`, sends
the ticket to `review`, where a reviewer agent accepts it or bounces it with the reason. The third bounce puts the
ticket on hold for the conductor.

## Consequences

- A ticket whose lines all have commands lands with no second agent.
- The planner writes a command for every line a command can prove, and a plain line only where one cannot.
- The reviewer asks one question per ticket: was everything on it really built.

## Considered options

- Acceptance commands land the ticket. Chosen: a passing command is proof and costs no agent.
- An agent checks every ticket before it lands. Rejected: 548 lead-dev agents did that for tickets their own checks could have landed.
