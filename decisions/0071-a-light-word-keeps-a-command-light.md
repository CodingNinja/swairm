---
date: 2026-12-11
---

# A light word keeps a command light

Status: Accepted. Amends [ADR-0017](0017-three-heavy-jobs-per-machine.md).

## Context

A repository names its heavy work by words, `heavy_checks` and `heavy_alone`, matched anywhere in a check, gate or
job command. A command that only lists a heavy suite's tests names that suite too, so it matched. It takes seconds,
but its ticket's checks waited for a heavy slot behind the suite's real runs: two such tickets waited about two
hours each, until the owner ran their checks by hand.

## Decision

A repository's `light_checks` words keep a command light: a check, gate or job command with one of them is never
heavy or run alone because of a `heavy_checks` or `heavy_alone` word ([config.go](../internal/app/config.go)).
Each check is judged by itself, so a ticket's checks are still heavy when another of them is. The `--heavy` marker
beats a light word: it is the command's own, explicit say.

## Consequences

- A repository with a light way to touch a heavy suite, such as listing its tests or a dry run, names that flag
  once, and such checks stop waiting for a slot.
- A light word covers the whole command: a command that both lists and runs a suite is light, so a real run goes
  in a check of its own.
- There are no light words by default: the words are the repository's, as its heavy words are.

## Considered options

- Light words in the repository's settings, beating its heavy words. Chosen: one setting with the shape of
  `heavy_checks`, and nothing in swairm that knows a test runner.
- A built-in exception for one test runner's listing flag. Rejected: swairm embeds nothing from one tool
  ([ADR-0018](0018-swairm-embeds-nothing-from-one-project-or-machine.md)).
- Narrower heavy words. Rejected: the listing command names the same path as the real run; only its flag tells
  them apart.
