---
date: 2026-12-21
---

# A conflict resolution is checked against the builder's own patch

Status: Accepted.

## Context

A builder resolves a conflict by hand, in its own `git rebase`. If it keeps only its own side, the lines the base
added in that file are gone, and the rebased commits carry their removal as if it were the ticket's own work.
Landing cannot tell them apart: by then the drop is part of the patch it lands. Git keeps no record of how a
conflict was resolved, so nothing caught it unless a test did.

Swairm reports every conflict it meets: `save` (`CONFLICT ahead`), `done` and landing (`CONFLICT with <base>`).
So swairm itself can keep the record git does not.

## Decision

- When swairm reports a conflict, it records on the ticket (`conflict`) the files that conflicted and the
  ticket's head: the builder's own patch, before any resolution ([conflict.go](../internal/app/conflict.go)). The
  head follows the builder's own commits until a rebase replaces them; after that, a later report only adds its
  files.
- The next `swairm done`, once its rebase has put the ticket on the base and before the checks run, compares the
  patch after the resolution with the builder's own patch, file by file for the files that conflicted, as
  `git range-diff` compares a series before and after a rebase. A line the base added that the resolved patch
  removes, beyond what the builder's own patch removed, was dropped by the resolution. A line the base removed
  that the resolved patch adds, beyond the builder's own, was brought back by it. Blank lines do not count.
- If anything was lost, `done` stops with `NOT DONE`. It names each file, the lines, and the base commits that
  changed them, and says how to see the base's change and how to proceed. The refusal goes on the ticket's
  timeline and in the event log. Once the lines are back, or nothing was lost, the record is cleared.
- Losing the base's change is sometimes right, for example when both sides changed the same line. The builder then
  runs `swairm done --undoes <file>`, which adds the file to the ticket's `undoes` key and notes it on the
  ticket. A planner can set `undoes` in the ticket's definition when its brief means to remove the base's lines.
  A reviewer's packet shows it.

## Consequences

- A conflict resolved the wrong way stops at the builder's next `done`, before its checks spend time on it.
- Only tickets that had a reported conflict are checked, and only in the files that conflicted. Every other
  landing is untouched.
- A line both sides changed differently, such as a version both bumped, is reported as lost: no rule can judge
  that, so the builder confirms with `--undoes`.
- A conflict in a rebase the builder starts without swairm having reported one is not recorded, so it is not
  checked. Builders rebase when swairm tells them to, so this is rare.
- If the recorded head is no longer in the repository (garbage-collected), the check is skipped, and the event log
  says `UNCHECKED`.

## Considered options

- Check every landing against the base's changes since the ticket's branch was made, with the branch's reflog as
  the starting point. Rejected: it guessed where the branch started and which lines mattered. Replayed over 3,070
  landed tickets of one project, it would have refused 46, many of them legitimate merges such as version bumps
  and regenerated files.
- Re-merge the base into the landing (`git merge-tree`) and refuse when the merge is not a no-op. Rejected: a
  correct resolution of edits on neighbouring lines conflicts again, so it refuses good resolutions too.
- Refuse a landing that touches files outside the ticket's scope. Rejected in
  [decision 0078](0078-a-landing-changes-only-what-the-ticket-changed.md): scope is a scheduling claim, not a fence.
