---
date: 2026-12-23
---

# A project says how a machine is set up for it

Status: Accepted

## Context

The first project sent to a second machine ([decision 0090](0090-a-project-is-built-on-another-machine.md))
arrived whole and could not be built there: the machine's toolchain was years older than the project needs, and
its git knew no author, so no builder could have committed. Had its agents been on, every builder would have
started, failed and tried again, four times a ticket.
swairm carries a project's code and tickets, not its tools, and it names no tool of its own
([decision 0018](0018-swairm-embeds-nothing-from-one-project-or-machine.md)).

The owner's words: "each project should have an 'init script' in swairm json file, if that isn't there it errors,
its job is to init the machine with everything it needs", and "it should setup all required deps, and error out on
anything the user needs to do that it can't do automatically and report that to the user".

## Decision

A repository's `swairm.json` has `init`: the command that sets a machine up with everything the project needs
([init.go](../internal/app/init.go)).

- **What it must do.** Install the project's runtimes, tools and dependencies, as far as a command can. What only
  a person can do (a login, a licence, a password) it prints on its last lines and exits non-zero. It must be safe
  to run again.
- **Needed to send.** `swairm send <machine>` refuses a project that has no `init`.
- **Run on arrival.** When a project arrives on a machine, either way, its `init` runs there in the main checkout,
  as a job named `init`. Until it has passed, no agent is started for the project on that machine, whatever its
  lanes say.
- **What swairm itself needs there.** Every builder commits, so git must know an author. When the machine's git
  knows none, the author the sender commits as is set for the project there, and for it alone
  ([send.go](../internal/app/send.go), `takeAuthor`); with none on either machine, `swairm send` warns, as it
  does when the agent command is missing.
- **Told to the owner.** A run that fails tells the owner once, on the machine that sent the project, with the
  last lines the command printed. `swairm status` and the board say the same, and `swairm send` prints how the run
  went while it is quick. `swairm init` runs it again, there, from either machine.

## Consequences

- A project that moves has one place that says what a machine needs for it, kept with the project.
- swairm cannot tell whether an `init` is complete: one that leaves a tool out passes, and the first check fails.
- It runs on every arrival, also when the project comes home, so it should be quick when there is nothing to do.
- A changed `init` is not run by itself on the machine the project is on: `swairm init` runs it.
- A project sent before this rule has none, and comes back as it is: only sending needs one.
- On a machine that is paired, a repository without `init` is a health finding (`commands:no-init`).

## Considered options

- A required command of the project's own, run on arrival, that holds the agents until it passes. Chosen: the project knows its tools, swairm knows none, and a machine that is not ready costs one clear message, not failed builds.
- A list of tools in `swairm.json` that swairm installs or checks. Rejected: swairm would have to know each tool and how each system installs it.
- Send without one and only warn. Rejected: builders start on a machine that cannot build and fail their checks; the owner asked for an error.
- Run it once per machine, skipping it when the command is the one that last passed there. Rejected: the command can stay the same while the script it calls changes, so the skip would be a guess; a script with nothing to do takes seconds.
- Use `worktree_reset`. Rejected: that runs in every ticket's worktree before every builder; what a machine needs is installed once, before anything is built.
