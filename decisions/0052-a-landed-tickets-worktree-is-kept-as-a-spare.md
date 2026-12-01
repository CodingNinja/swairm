---
date: 2026-12-01
---

# A landed ticket's worktree is kept as a spare for the next ticket

Status: Accepted.

## Context

Each ticket got a new worktree, and the daemon removed it once the ticket landed. A worktree holds more than the
repository's tracked files. The repository's own tools fill it with ignored files on the first check: installed
packages, build caches. On a busy repository these came to tens of thousands of files per ticket, all made at the
start and deleted at the end. The machine's file-change log and its memory grew with that churn, while the
builder's own agent stayed small. The owner asked how to make a builder cheaper on the machine.

## Decision

When a landed ticket's worktree is retired ([spare.go](../internal/app/spare.go)), and it is clean, swairm detaches
it and moves it to `.worktrees/_spare-<id>` instead of removing it. A repository keeps at most one spare per lane.
The rest are removed as before, and a worktree with changes is kept where it is, as before. This applies both to
the daemon's sweep and to `doctor --fix`.

The next ticket that needs a worktree (`swairm start`, or a landing whose worktree is gone) takes a spare: moved to
`.worktrees/<id>`, then its branch checked out (made from the base when new). git rewrites only the tracked files
that differ, and the ignored files stay. A spare that cannot be moved or checked out is removed, and a new
worktree is made.

Tools can write their own absolute path into what they make, such as a virtualenv's script headers, and those break
when the worktree moves. Fixing that is the repository's job, not swairm's. Its `worktree_reset` in swairm.json is a
shell command the daemon runs in the ticket's worktree just before it starts the builder, with a 10-minute deadline
against a hang. The builder's first message starts with the result (`RESET ok` or `RESET FAILED`) and the last 30
lines of the log. Without `worktree_reset` nothing runs, and a check that trips over a moved environment fails like
any other: the repository adds the command.

## Consequences

- A ticket's start no longer re-creates its tools' installed files, and its end no longer deletes them. A start
  also finishes sooner when the packages are already there.
- A ticket can find ignored files left by an earlier one, as a developer's own checkout does across branches. The
  repository's tools are expected to bring them up to date, as they do in the main checkout.
- Up to one spare per lane stays on disk between waves of work.
- A repository whose tools record their path needs a `worktree_reset`. Until it has one, a builder in a reused
  worktree can see its checks fail on the environment and has to redo it.
- The daemon's loop waits while a `worktree_reset` runs, up to its deadline: the reset should be quick when nothing
  changed.

## Options considered

- **Share one environment across worktrees through swairm.json.** Rejected: it would need each repository to
  describe its tools. Different branches can also need different packages at the same time.
- **Name worktrees by slot instead of by ticket, so their path never changes.** Rejected: the ticket's id in its
  worktree path is how every command knows who is asking, and builders' cards and logs name it.
- **Swairm rewrites the old path to the new one in the worktree's ignored text files.** Tried and dropped at the
  owner's word: it guesses at what tools write, and a repository's own reset command knows.
- **Reuse with nothing to fix a moved environment.** Kept as the default without `worktree_reset`. Tried on a real
  virtualenv: every script in it pointed at the old path and failed after the move.
