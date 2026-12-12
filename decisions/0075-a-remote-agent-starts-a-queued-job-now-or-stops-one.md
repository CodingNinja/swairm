---
date: 2026-12-12
---

# A remote agent starts a queued job now or stops one

Status: Accepted. Adds to [0072](0072-a-remote-agent-commands-swairm-over-mcp.md).

## Context

The owner's remote session, working through the MCP server, saw a job waiting for a heavy slot and the jobs list
saying the owner could start it now with `run --now`. The server refused every `run`, so the owner had to reach a
terminal for a one-line command that the board already offers as a button.

## Decision

The `swairm` tool takes exactly two forms of `run`: `run --now NAME` (start a queued job now) and `run --stop NAME`
(stop a job), where NAME is the exact name of a job the named project already has. They run the CLI's own command,
as the owner, so the answer is the CLI's. Every other form (`run -- <command>`, `--bg`, `--daemon`, `--heavy`,
`--quiet`, `--name`, `--desc`, `--for`, anything more after NAME) is refused with a line that names the two forms.
A NAME that is not a job of that project is refused in one line that points at `jobs`. The command runs without
any agent's identity in its environment, whoever started the daemon, so it is the owner's `--now`.

## Consequences

- The owner acts on a queued or runaway job from the remote session, as from the board.
- A remote session still never starts a new command on this machine: both forms act only on a job that exists,
  and a job restarted by `--now` runs the command it was started with.
- The tool's description and the refusal of other commands name the two forms.

## Considered options

- Allow `run` whole. Rejected: whoever has the address could run any shell command on this machine.
- A separate `job` tool. Rejected: another schema for every call to carry, and the CLI's words already exist.
- Board-style restart over MCP too. Left out: not asked for, and the two forms cover the need seen.
