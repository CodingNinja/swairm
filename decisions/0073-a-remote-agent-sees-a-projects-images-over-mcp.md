---
date: 2026-12-12
---

# A remote agent sees a project's images over MCP

Status: Accepted. Adds to [0072](0072-a-remote-agent-commands-swairm-over-mcp.md).

## Context

The owner wants Claude Duet, which commands the projects over MCP (decision 0072), to see screenshots on this
machine: what a builder's or a test's browser saved, the site's pictures. Duet runs in the cloud and cannot read a
file here. The `swairm` tool returns only text.

## Decision

The MCP server has a third tool, `image` ([mcp.go](../internal/app/mcp.go)). Without a path it lists the newest 40
images in a project's main checkout and the worktrees inside it, with size and time, skipping `.git` and
`node_modules`. With a path from that list it returns the file as MCP image content (base64 with its type), which
the client shows to the model. It returns only `.png`, `.jpg`, `.jpeg`, `.gif` and `.webp` files whose bytes are an
image, after following links, only inside the project, and only up to 3.75 MB, so the base64 stays within the 5 MB
a model takes per image. Same address, same token.

## Consequences

- Duet looks at a screenshot in one call, through the tunnel it already uses; nothing else is exposed.
- Whoever has the address can see the projects' images, as they can already run the owner's commands.
- A screenshot outside every project, or of the live screen, is not reachable: the owner saves it into a project.
- A bigger image is refused with its size; the caller asks for a smaller copy.

## Considered options

- An image tool on the MCP server. Chosen: one more tool schema, no new address or secret.
- A file server behind a second tunnel. Rejected: a second public address and secret to keep, and the remote agent
  would have to fetch pictures by URL.
- Capturing the live screen from the daemon. Rejected: it needs macOS's screen-recording permission, and it would
  show the whole desktop to whoever has the address.
- A local agent the remote one asks where a picture is. Rejected: tokens and a round trip for what a file list
  answers.
- Any file in the project. Rejected: source and secrets would leave through it; `swairm` commands already show the
  project's state.
