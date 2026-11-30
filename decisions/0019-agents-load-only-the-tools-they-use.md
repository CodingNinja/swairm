---
date: 2026-11-30
---

# Agents load only the tools they use

Status: Accepted

## Context

A fresh agent started at about 38k tokens before it had done anything: the system prompt, every tool's
description, the MCP servers' listings, a snapshot of the git status and the auto memory. Every agent pays that at
its first call, and the daemon starts a fresh agent for every ticket.

## Decision

An agent the daemon starts loads only the tools it uses: `agent_tools`, by default Bash, Read, Edit and Write. It
loads no MCP servers unless the repository sets `agent_mcp` to true, which costs about 13k tokens a call. The git
status snapshot and the auto memory are off ([conduct.go](../internal/app/conduct.go),
[hook.go](../internal/app/hook.go)).

## Consequences

- About 38k tokens at the first call became about 8k.
- A repository whose agents need another tool or an MCP server names it in its `swairm.json`.
- What an agent still starts with (the system prompt, CLAUDE.md files, the skills list, SessionStart hooks) is an
  open idea in `IDEAS.md`: measure before cutting.

## Considered options

- Load a short list of tools and no MCP servers. Chosen: a builder edits files and runs commands, and needs nothing else.
- Start every agent with the user's full set of tools and servers. Rejected: about 38k tokens before the agent's first step.
