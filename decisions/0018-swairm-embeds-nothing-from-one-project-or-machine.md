---
date: 2026-11-30
---

# Swairm embeds nothing from one project or machine

Status: Accepted

## Context

Swairm is a build tool for any repository, but it had grown around the first repositories that used it. It had a
built-in list of build tools whose checks counted as heavy, built-in test runners for reading a failed gate's log,
and lines that named projects and paths on one machine.

## Decision

No project name, machine path, test runner or build tool appears in swairm's code, comments, tests, role cards or
pages. What a repository needs comes from its own `swairm.json`: its `gate`, its `heavy_checks`, its `gate_rerun`
rules ([config.go](../internal/app/config.go)). Real projects are evidence only in tickets, which are never
committed: not in a commit message and not in any committed file.

## Consequences

- A test fails on any tracked file that names a registered repository or a path on this machine
  ([nonames_test.go](../cmd/swairm/nonames_test.go)). A name the last release uses as a word of its own is not
  looked for ([ADR-0089](0089-the-name-guard-leaves-words-the-last-release-uses.md)).
- A repository that relied on a built-in word has to say it in its own `swairm.json`.
- Examples in the documents and tests use made-up projects and commands.

## Considered options

- Take every project-specific rule from the repository's own settings. Chosen: the same binary then fits a repository it has never seen.
- Built-in lists of build tools and test runners. Rejected: they fit only the repositories swairm had already been used on.
