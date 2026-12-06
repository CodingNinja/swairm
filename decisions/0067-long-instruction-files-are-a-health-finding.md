---
date: 2026-12-06
---

# Long instruction files are a health finding

Status: Accepted

## Context

The agent command loads the repository's instruction files at every start, before the role and the ticket. An
agent stores them once, at twice the price of input, and reads them again on every call it makes. Their size is
the repository's choice and nothing showed what it costs.

Measured on 2026-12-06 from the agents' stream logs: in one repository the instruction file was 33 KB, about 10k
tokens. Every agent there started with 19k to 22k tokens; in a repository with no instruction file an agent starts
with 9k. Over five days that one file was about an eighth of what the repository's agents cost. Most of it was
written for a person working with one session, and a builder needs only what its ticket touches.

## Decision

- A health check `instructions` ([health_instructions.go](../internal/app/health_instructions.go)) adds up the
  files the agent command loads from the root of a checkout at every start: for Claude Code `CLAUDE.md`,
  `.claude/CLAUDE.md` and `CLAUDE.local.md`; for another agent command `AGENTS.md`.
- Over 16 KB together it is one finding, a warning like the disk use of worktrees: the size, about how many tokens
  that is (3.5 bytes a token), that every agent stores it at its start and reads it again on every call, and the
  fix: shorten it, keep what every agent must know, and move the rest into documents a ticket's `read` key names.
- 16 KB is about 4.5k tokens: half of what an agent starts with where there is no instruction file.
- The limit is not a setting. Decision 0024 makes a setting of each limit swairm acts on; this check only reports,
  and `swairm doctor --ignore instructions` keeps it out for an owner who wants the long file.

## Consequences

- Not counted: files an instruction file imports, rule files under `.claude/rules`, instruction files in
  subfolders (loaded only when an agent reads there), the machine's own instruction file in the owner's home
  folder (every repository's agents load it, and it is not the repository's), and `brief_common`.
- It reads the main checkout's files; a ticket's branch may hold a different one.
- Like every health check it only reports and never edits the files.

## Options considered

- **Count the runs and price the file.** Rejected for now: the size and the token count say enough to act on, and
  the token log (decision 0064) already holds what the runs cost.
- **A finding for the machine's own instruction file too.** Rejected: health findings are a repository's, and the
  same finding would show under every project.
- **Follow imports.** Deferred: it needs the agent command's own rules for what an import is; revisit when a
  repository keeps a short file that imports a long one.
