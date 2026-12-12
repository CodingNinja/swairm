---
date: 2026-12-12
---

# A remote agent finds older images by words, folder and page

Status: Accepted. Adds to [0073](0073-a-remote-agent-sees-a-projects-images-over-mcp.md).

## Context

The image tool listed only a project's newest 40 images. A remote agent on a project with thousands of screenshots
could not see the 41st, could not narrow the list to one ticket's or one folder's pictures, and was refused a folder
given as `path`. Copies of the checkout in hidden folders (a worktree, a pinned copy) held the same pictures again,
so one page was spent on duplicates.

## Decision

The list form of the `image` tool ([mcp.go](../internal/app/mcp.go)) takes four optional arguments: `query` (a path
is listed when it holds every word, case ignored), `dir` (only images under that folder; a folder given as `path`
does the same), `limit` (default 40, at most 200) and `offset`. Its first line gives the number that match, the
range shown and the offset of the next page; nothing found is one line naming the query and folder searched. A
picture under a hidden folder's copy (`.<folder>/<name>/<path>`) is left out when the list also has `<path>` with
the same bytes; different bytes list both. Showing a file is unchanged: images only, inside the project.

## Consequences

- An agent reaches any picture by words or folder, or by paging, in a few calls.
- A copy's own picture still shows when it differs from the checkout's, or when the query or folder picks only the
  copy.
- Folding copies reads both files when their sizes match: a list of many large copies costs some reading.

## Considered options

- Query, dir and paging on the existing tool. Chosen: one tool the agent already knows, four plain arguments.
- A glob pattern instead of words. Rejected: an agent guesses words from a ticket more easily than a pattern.
- Folding copies by name alone. Rejected: a worktree's changed screenshot is exactly what a reviewer wants to see.
- Leaving hidden folders out of the list. Rejected: worktrees hold the screenshots of work not yet landed.
