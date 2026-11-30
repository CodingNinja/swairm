---
date: 2026-11-29
---

# macOS first

Status: Accepted

Its notifier is superseded by ADR-0037: Herald.

## Context

Swairm is built and used on a Mac. The daemon, the notifications and the installer each need something from the
platform.

## Decision

macOS is the main platform: the daemon is a launchd agent, notifications go through terminal-notifier, and the
installer is a `.pkg` ([daemon.go](../internal/app/daemon.go), [install.go](../internal/app/install.go)). On Linux
the daemon runs as a detached process. The Windows build compiles and has not been tested.

## Consequences

- `make check` cross-builds for Linux and Windows, so a change cannot break their builds unnoticed.
- Each release has archives for Linux (amd64, arm64) and Windows (amd64) beside the macOS package.
- The package is not signed yet.
- A problem on Linux or Windows is fixed when a real project runs there.
