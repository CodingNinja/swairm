---
date: 2026-12-02
---

# Ignored and generated files are never locked

Status: Accepted. Amends [ADR-0011](0011-one-building-ticket-per-file.md).

## Context

ADR-0011 locks a file to one building ticket, except files matching `shared` in `swairm.json`, which the owner was
to fill with lockfiles and generated files. In practice:

- Builders re-run code generators, so a tracked generated file was locked by the first builder to regenerate it
  and every other builder that regenerated it waited. A health check only suggested globs to add to `shared`.
- Scope claims compare path text, so a ticket whose scope named a git-ignored output folder held up any ticket
  whose scope named the same folder, though no save can ever lock an ignored file (`git add -A` leaves it out).
  `shared` exempted only plain paths in a scope, not globs.
- Agents spent time adding and then removing `shared` globs for ignored folders.

## Decision

One test, `neverLocked` in [neverlocked.go](../internal/app/neverlocked.go), says what is never locked, and every
ownership decision uses it: locks at save, a ready ticket waiting on another's files, the `OVERLAP` refusal of a
scope edit, and the overlap health check. Never locked:

- a file matching `shared`;
- a file git ignores, by the repository's own `.gitignore`, `info/exclude` and global excludes (`git check-ignore`,
  which needs no file on disk and never calls a tracked file ignored);
- a tracked file that says it is generated: `linguist-generated` in `.gitattributes`, or a marker such as
  `@generated` or "do not edit" in its first ten lines.

A path, directory or scope glob is never locked when every tracked file it names is shared or generated or, naming
no tracked file, when what it names is shared or ignored. An entry for new files nobody ignores still claims them.

## Consequences

- `shared` is for files with no marker, such as lockfiles. The health check that proposed `shared` globs for
  generated files is gone; a `shared` glob that only names ignored files is reported as not needed.
- Two builders that regenerate one file no longer wait for each other at save. If their outputs differ, the second
  one's landing conflicts and it regenerates; a file that keeps conflicting shows in the hotspot health check.
- Answers are kept per repository until the main checkout's index, top `.gitignore`, `info/exclude` or `shared`
  change, so the board's state build stays fast. A nested `.gitignore` edited but not committed is seen at the next
  index change.
- A new generated file a builder adds, not yet on the base, is read from the main checkout and so is locked like a
  hand-written one until it lands.

## Options considered

- **Keep `shared` as the only exemption and let the health check propose globs.** Rejected: it is work for every
  repository, and the repository already says what is ignored and generated.
- **Read ignore rules into a Go matcher.** Rejected: git's rules (negation, nested files, global excludes) are
  easy to get wrong; `git check-ignore` answers exactly, and its answers are kept.
- **Lock generated files and let builders wait.** Rejected: regenerating is a side effect of real work, and the
  wait it causes is the collision swairm exists to avoid, with no gain.
