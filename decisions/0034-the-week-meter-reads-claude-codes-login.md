---
date: 2026-11-30
---

# The Week meter reads Claude Code's own login

Status: Accepted

## Context

The owner wants to see on the board how much of the Claude plan's weekly limit is left, refreshed about every ten
minutes. Agents run on the owner's plan, so a week's builds can use the limit up before it resets. The only
source is the endpoint Claude Code's `/usage` reads, with the plan's OAuth login. It is not a published API.

## Decision

The daemon reads the endpoint every 10 minutes ([quota.go](../internal/app/quota.go)) with the access token Claude
Code keeps: from the macOS keychain, or from `.credentials.json` in Claude Code's config folder. It sends the
token only to that endpoint and never stores it. It never refreshes the token: a refresh replaces the tokens
Claude Code holds and could sign it out. An expired token is not sent, and the last reading stays on the board
with the reason. The board's machine pill shows the share left, when the limit resets, and, when this week's
pace would use it up first, when it runs out. The part links to the plan's usage page.

## Consequences

- No Claude login on the machine (an API key, another agent command): no meter, nothing else changes.
- If the endpoint changes shape, a read fails and the board keeps the last reading with the reason. Nothing else
  depends on it.
- One small request every 10 minutes per machine, whichever repositories are registered.

## Options considered

- **Count the tokens in agents' transcripts.** Rejected: the plan's limit is not in tokens, and the owner's own
  sessions and chats count towards it too.
- **The usage and cost API.** Rejected: it needs an admin API key and reports API spend, not the plan's limit.
- **Refresh an expired token ourselves.** Rejected: Claude Code would lose its login.
