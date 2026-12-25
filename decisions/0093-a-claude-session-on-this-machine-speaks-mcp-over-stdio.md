---
date: 2026-12-25
---

# A Claude session on this machine speaks MCP over stdio

Status: Accepted. Adds to [0072](0072-a-remote-agent-commands-swairm-over-mcp.md).

## Context

A Claude session that runs on this machine, and that the owner reaches from a phone or a browser, must command
swairm's projects without a shell: a permission rule for `swairm` commands in its shell would also allow
`swairm run -- <any command>`. The MCP server's tools have the right list of allowed commands
([0072](0072-a-remote-agent-commands-swairm-over-mcp.md) to
[0075](0075-a-remote-agent-starts-a-queued-job-now-or-stops-one.md)), but it is served over HTTP, behind a token,
for agents in the cloud. 0072 left stdio open for a local client that needs it.

Such a session also has the owner at hand, who can agree to what the server refuses everyone, such as a changed
setting. A setting can hold a command this machine runs, so it takes a real answer from the owner.

## Decision

`swairm mcp --stdio` speaks MCP over its stdin and stdout, one JSON-RPC message a line, until stdin closes
([mcpstdio.go](../internal/app/mcpstdio.go)). The client starts it, in any folder.

- It serves the same tools through the same code as the HTTP server, with no token, and leaves that server as it
  is, on or off.
- Requests run side by side, so a slow command holds up nothing. Only replies are written to stdout. When stdin
  closes, what was already asked is answered first.
- It has one more tool, `swairm_confirm`: `["config","key=value"]`, one or more, and `["rc","off"]`, nothing else.
  Its entry carries `anthropic/requiresUserInteraction`, so Claude Code puts the whole question to the owner each
  time. The `swairm` tool still refuses a changed setting, and over stdio its refusal names `swairm_confirm`.
- Over HTTP `swairm_confirm` is neither listed nor callable.
- `projects` and `image` are marked read-only (`readOnlyHint`) on both transports.

## Consequences

- A session on this machine commands every project with an MCP entry and no shell.
- The tap is the client's to ask for: swairm marks the tool and cannot see whether the owner was asked. Whoever
  can start a program on this machine can already run `swairm config`, so this gives nobody anything new.
- The HTTP server, its token and what it allows do not change; it stays for agents in the cloud.

## Considered options

- The same tools over stdio, started by the client. Chosen: no address, no token and nothing to leak, and one list
  of allowed commands for both transports.
- Point the local session at the HTTP server. Rejected: it needs the server turned on and its token in the
  session's settings, and that address could not offer `swairm_confirm`.
- Allow config changes in the `swairm` tool over stdio. Rejected: the client asks per tool, so either every
  `status` would need a tap or no changed setting would.
- `swairm_confirm` over HTTP too. Rejected: the address may be held by an agent in the cloud, whose client may
  not ask anyone.
