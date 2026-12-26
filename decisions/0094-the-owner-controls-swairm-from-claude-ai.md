---
date: 2026-12-25
---

# The owner controls swairm from claude.ai through one Remote Control server per machine

Status: Accepted. Builds on [0093](0093-a-claude-session-on-this-machine-speaks-mcp-over-stdio.md). Its rule that the
server runs only once the owner has turned it on is superseded by
[0096](0096-remote-control-is-on-unless-the-owner-turns-it-off.md).

## Context

The owner is often away from the machine that builds. Herald's notifications and the board are on that machine.
`swairm mcp` ([0072](0072-a-remote-agent-commands-swairm-over-mcp.md)) reaches it from outside only through a public
tunnel, whose address changes and dies. Claude Code's Remote Control shows a session that runs on the machine in
claude.ai and the Claude app, and a session can push to the owner's phone.

## Decision

`swairm rc on` has the daemon keep one `claude remote-control` server running, for every project on the machine
([rc.go](../internal/app/rc.go), [rcserver.go](../internal/app/rcserver.go)). `swairm rc` shows its link and what it
needs; `swairm rc off` stops it.

- Its sessions work in a folder of swairm's own, `rc/` in the machine's home, with swairm's MCP server over stdio
  as their only way to act. They have no shell and cannot change files; what changes a setting asks the owner first
  ([rcfiles.go](../internal/app/rcfiles.go)).
- What only the owner can put right (a login, an old Claude Code, a policy) is told once, with the command that
  does it. Everything else is tried again.
- Claude Code's two first questions (whether to trust the folder, whether to enable Remote Control) are asked in
  the owner's terminal by `swairm rc on`. The daemon starts no server meanwhile.
- A question, message or alert that has waited `rc_after` minutes wakes one session, which pushes it to the phone
  ([rcwake.go](../internal/app/rcwake.go)).
- Only the owner turns it on or off or changes its settings: an agent is refused.

## Consequences

- Only outgoing HTTPS: no port and no tunnel.
- Whoever is signed in to the owner's Claude account may use it. Trusted Devices, a setting of the account, narrows
  that to enrolled devices.
- Anthropic stores the conversation, as it does any Remote Control transcript.
- A ticket's checks are commands the machine runs. So whoever steers the session can make the machine run code
  through a ticket, as at the desk, though the session has no shell.
- It needs a claude.ai plan; an API key does not do.
- The machine must be awake. `rc_awake` keeps a Mac on mains power awake while the server runs; a closed laptop
  sleeps all the same.
- The server outlives the daemon's restart, and the next daemon takes it on.
- `swairm mcp` over HTTP stays, for agents in the cloud that are not the owner's own session.

## Considered options

- One server per machine, in a folder of its own. Chosen: one process and one place in the app for every project.
- One server per project. Rejected: a process and a session to find for each, and a project built on another
  machine has no process here.
- An interactive `claude --remote-control` in a pseudo-terminal. Rejected: it is one session, and needs a terminal
  kept alive.
- The owner's tunnel to `swairm mcp`. Rejected for this: a secret address that must be public.
- A shell with a rule that allows `swairm *`. Rejected: `swairm run --` runs anything.
- Answering Claude Code's first questions by editing its files. Rejected: they are the owner's to answer.
