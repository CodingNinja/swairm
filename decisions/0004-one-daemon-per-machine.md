---
date: 2026-11-29
---

# One daemon per machine, nothing installed into a repository

Status: Accepted

## Context

The kit was installed into each repository, and somebody had to start and watch its parts by hand. The owner asked
for it to be "global, not installed into each repo".

## Decision

One daemon runs per user on a machine ([daemon.go](../internal/app/daemon.go)): a launchd agent on macOS, a
detached process on Linux. It serves the board for every registered repository and runs one supervisor for each
repository whose agents are on. Any swairm command starts the daemon if it is not running and restarts it when the
binary is newer. Creating tickets in a repository turns its agents on; `swairm conduct off` or `"conduct": false`
says no. Nothing is installed into a repository: its settings are an optional `swairm.json` of its own.

## Consequences

- There is nothing to run by hand, and one board at one address shows every repository on the machine.
- A repository is registered the first time a swairm command runs in it.
- The development binary has its own daemon label and board port (the next one up), so it never replaces the
  installed daemon or takes its board.
- A daemon whose board port is taken when it starts supervises without a board and serves it once the port is
  free; `swairm doctor` names what holds the port.
- A new version reaches every repository at once, with the next swairm command.

## Considered options

- One daemon per machine, started on demand. Chosen: the owner tells any session "plan this" and the tickets get built.
- An install and a set of processes in each repository. Rejected: the owner asked for a global tool with nothing to run by hand.
