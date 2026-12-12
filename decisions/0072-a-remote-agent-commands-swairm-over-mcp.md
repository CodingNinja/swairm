---
date: 2026-12-12
---

# A remote agent commands swairm over MCP

Status: Accepted. [0075](0075-a-remote-agent-starts-a-queued-job-now-or-stops-one.md) adds two forms of `run`.

## Context

The owner wants Claude Duet, an agent that runs in Anthropic's cloud, to command the projects swairm builds on
this machine: see their state, file tickets, answer the agents' questions, accept reviews, turn builders on and
off. Duet reaches outside tools only as a remote MCP server, over HTTPS. The board's API is local and protected
against other web pages, not against a caller who can reach its port.

## Decision

The daemon serves a small MCP server (streamable HTTP, a JSON reply to each POST, no sessions, no event stream) on
its own port, two above the board's (8772 by default), on 127.0.0.1 ([mcp.go](../internal/app/mcp.go)). It has two
tools: `projects` lists the machine's projects, and `swairm` runs one command in a project as the owner ("human",
as the board's actions do), by running the swairm binary in the project's main checkout, and returns its output.
Only the owner's commands are allowed: `status`, `ticket`, `epic`, `focus`, `review`, `msg`, `answer`, `confirm`,
`followup`, `jobs`, `activity`, `tokens`, `gate`, `doctor`, `conduct`, `config` (read only), `role`, `help` and
`version`. The call can carry the command's stdin, so a whole plan imports in one call (`ticket import -`), since
the remote agent cannot write a file on this machine. Not `run`, the builder's commands, the machine's, `--as` or a config change. A command is stopped
after two minutes.

It answers nobody until `swairm mcp` writes a random token to the machine's home; the token is in the address
(`/mcp/<token>`, for clients that take only a URL) or a Bearer header, and anything else gets 404. `swairm mcp
--new` replaces it and `swairm mcp off` removes it.

## Consequences

- Duet, or any MCP client, can drive every project with the commands the owner types.
- swairm does not make the address public. The owner puts a tunnel in front of the port; a tunnel to it exposes
  only MCP, never the board.
- Whoever has the address has the owner's say over these commands, and a ticket's checks are commands this
  machine runs: the address is a secret, to be replaced if it leaks.
- The port and the time limit are not settings: the port follows `board_port`, and the limit only catches a hang.

## Considered options

- Its own port with a token in the address. Chosen: one secret works with clients that take only a URL, and the
  board stays local.
- MCP on the board's port. Rejected: a tunnel to it would expose the board's API, which has no token.
- An MCP server over stdio (`swairm mcp` run by the client). Rejected for this need: Duet runs in the cloud and
  reaches only remote servers. It could be added for local clients if one needs it.
- OAuth. Rejected: a server, a login page and token refresh, for one owner on one machine.
- One tool per command. Rejected: twenty tool schemas cost every call tokens, and the CLI's own help and errors
  already guide a caller.
