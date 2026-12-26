---
date: 2026-12-26
---

# Remote Control is on unless the owner turns it off

Status: Accepted. Supersedes the rule of
[0094](0094-the-owner-controls-swairm-from-claude-ai.md) that the server runs only once the owner has turned it on.

## Context

0094 had the owner turn Remote Control on with `swairm rc on`, on each machine. The owner does not want a step to
remember: where swairm runs, it should be reachable from their phone.

Claude Code asks two questions before a server's first start in a folder: whether to trust the folder, and whether
to enable Remote Control. Its documentation gives one way to answer them, a person at a terminal. No flag, setting
or variable answers them, and where the answers are kept is not documented. The first is a safety check that lists
what the folder's sessions start without asking; its choice stands on No, and Claude Code refuses to show it in a
terminal that reports no size. It is built to need a person.

## Decision

- `rc` is on where the owner has not said otherwise, so the daemon starts the server by itself
  ([rcstate.go](../internal/app/rcstate.go), `rcDefault`). `swairm rc off` turns it off and it stays off;
  `swairm config rc=` puts the default back.
- In a machine home set with `SWAIRM_HOME` the default is off. Such a home is a scratch machine, and each would put
  a server of its own in the owner's Claude account.
- The two questions stay the owner's, once for each machine. The daemon's notification about them opens a terminal
  that runs `swairm rc on` at a click, where a file can do that (macOS); `swairm rc` and the board give the command.
- Where it is on only by default, the owner is told of the two questions and of nothing else that is in its way (no
  plan, a policy, an old Claude Code), and `swairm doctor` checks none of it. Once it runs, or the owner has turned
  it on themselves, both do as in 0094 ([rc.go](../internal/app/rc.go), `rcTells`).
- `swairm uninstall` leaves it off, or the next command's daemon would start it again.

## Consequences

- A machine with swairm and a claude.ai sign-in shows in the owner's Claude account once the two questions are
  answered, without swairm asking anything itself. Claude Code's questions are the consent.
- Where they were answered before, as after swairm is installed again, it starts with no question.
- Every new machine sends one notification about the questions. An owner who never wants it runs `swairm rc off`.
- A machine that cannot run it tries again every fifteen minutes: one short process each time.
- Up to a hundred things for the owner stay queued on a machine where no session watches.

## Considered options

- On by default, the two questions asked at a click. Chosen: nothing to remember, and the consent stays a person's.
- Off until `swairm rc on` (0094). Rejected by the owner: a step to remember on each machine.
- Write the answers into Claude Code's own files. Rejected, as in 0094: it is not documented, every running session
  rewrites that file, and the consent to reach a machine from outside is a person's to give.
- Answer them from the daemon, in a terminal of its own that presses the keys. Rejected: it defeats a safety check
  of another program, for everyone who installs swairm, and breaks when that screen changes.
- Ask the questions in `swairm install`. Rejected: the installer runs without a terminal.
