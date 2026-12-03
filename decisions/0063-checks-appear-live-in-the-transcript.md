---
date: 2026-12-03
---

# Every acceptance check appears live in the transcript

Status: Accepted. Supersedes decision 0056's transcript and overwritten-log behavior; its compact failure history and dates remain.

## Context

A builder can spend minutes in `swairm done` while the transcript shows only the outer tool call. Failed checks
appear after the attempt finishes, and successful checks have no output there. The owner needs to see what is
being checked while it happens.

## Decision

Each attempt keeps a manifest and separate logs under `runs/<ticket>/attempt-*/`. The manifest snapshots every
acceptance line and its command, commit, start and end, exit code and state. It is written before commands start
and after each ends. Manual lines are marked as manual review; a dead runner's unfinished lines show interrupted.

The builder's board transcript reads these records independently of the agent's session output. Commands,
elapsed time, status and the latest 64 KB of stdout and stderr appear on each poll, including successful checks.
A full-log link serves all captured output. Commands and errors filters and transcript search include checks.
Older transcripts retain their existing failure cards; new attempts replace those cards with individual checks.

## Consequences

Retries preserve earlier commands and output. Full logs use disk proportional to output across all attempts,
instead of overwriting the preceding attempt. Check output does not have to be sent through the agent's context
to be visible on the board. Commands still control their own buffering and output redirection.

## Options considered

- Only print more from `done`: the agent's tool result can remain unavailable until the command returns.
- Only show the latest failed output: hides the running check and successful checks, and loses earlier attempts.
