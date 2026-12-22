---
date: 2026-12-22
---

# A repository can have heavy slots of its own

Status: Accepted. Supersedes the rule of [ADR-0017](0017-three-heavy-jobs-per-machine.md) that no repository has
a setting for its heavy slots.

## Context

Heavy jobs (builds, test suites) take one of the machine's heavy slots, three unless the machine's `heavy_slots`
says otherwise, shared by every repository (0017). One number has to fit them all. Repositories differ: in one a
heavy job is a build that fills the machine's memory, so three at once is too many; in another it is a test
suite of a few minutes, and its eight lanes queue behind three slots that the first repository's long jobs
hold. The owner asked on 2026-12-22 for heavy slots that depend on the repository, with the machine's as the
default.

## Decision

- A repository setting, `heavy_own`, gives the repository that many heavy slots of its own. Its heavy jobs and
  checks take one of those, whatever other repositories run, and no other repository's job takes one.
- A repository without it takes one of the machine's `heavy_slots`, shared with every other repository that sets
  none: nothing changes for it.
- Its own slots are file locks like the machine's, in a folder of their own under the machine's
  (`slotPool` in [job.go](../internal/app/job.go)), with the same line: a red base's fix, focused or awaited work,
  then the longest wait; `heavy_alone` and Run now work as before.
- `swairm jobs` and the board's Jobs view show the slots that repository's jobs take; `swairm jobs --all` and the
  All projects board show the machine's, and `--all` lists every holder.

## Consequences

- A repository can be given fewer slots than the machine's, or more, without changing what the others get.
- The heavy jobs on the machine at once are no longer at most `heavy_slots`: they are that plus each
  repository's own. Giving every repository its own brings back what 0017 ended, so the default stays shared.
- A job that holds a slot keeps it when the setting changes; the next job takes its slot where the setting then
  says.
- The key is `heavy_own`, not `heavy_slots`, because a setting belongs to one file: `swairm config heavy_slots=4`
  goes on setting the machine's from any folder.

## Options considered

- **Slots of its own for a repository that asks, the machine's shared by the rest.** Chosen: nothing changes
  until a repository sets it, and one repository's long jobs stop holding up another's.
- **A share of the machine's slots per repository.** Rejected: a repository could only be given fewer, never
  more, and the busy one would still be held by the machine's total.
- **Every repository gets the machine's number as slots of its own.** Rejected: with three repositories building
  that is nine heavy jobs at once, the load 0017 was made to stop.
- **The same key, `heavy_slots`, in both files.** Rejected: `swairm config` and the board's settings window give
  each key one home, and the same command would mean two things depending on the folder.
