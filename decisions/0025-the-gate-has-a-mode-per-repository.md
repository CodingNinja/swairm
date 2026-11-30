---
date: 2026-11-30
---

# The gate has a mode per repository

Status: Accepted

Supersedes ADR-0014

## Context

The gate ran once a day and on request, the same for every repository
([0014](0014-the-gate-runs-daily-and-on-request.md)). Repositories differ. One has a full suite that takes half an
hour and every core, and should stay out of the builders' way. Another has a suite of a minute and would rather
hear about a break within a few landings than a day later. A third is tested by hand. One fixed rule fits one of
them. On 2026-11-30 the owner asked for modes to pick from, for one project or for all projects at once.

0014 turned down a gate after every few landings because runs of the full suite were where builders' time went and
a red base blocked tickets. Two later decisions took both costs away: a ticket's checks never run the full suite
([0015](0015-a-check-tests-only-the-tickets-own-changes.md)), and tickets keep landing while the base is red
([0016](0016-tickets-keep-landing-while-the-base-is-red.md)). A gate run is now one background job in one heavy
slot that no builder waits for. How often it runs is a question of machine time only, and that is each
repository's to judge.

## Decision

A repository's gate has a mode that says when the gate runs by itself ([gate.go](../internal/app/gate.go)). In
every mode it runs only when tickets have landed since its last run, and `swairm gate` or the board's button
runs it at once.

- `schedule`, the default: once a day at `gate_at` (03:00 local by default). A machine that was off then runs it
  at its next tick. This is what 0014 decided.
- `idle`: when the machine is quiet, which means its 1-minute load is under `gate_load` percent of its cores (50
  by default). At most once an hour, and at the latest a day after the last run.
- `every`: after `gate_every` landings (5 by default).
- `manual`: never by itself.

The mode and its value are settings in the repository's `swairm.json`: `gate_mode`, `gate_at`, `gate_load` and
`gate_every` ([config.go](../internal/app/config.go)). The board's gate control picks a mode for one repository,
or under All projects for every repository that has a gate. A pick made on the board is kept in the repository's
state, not written to `swairm.json`, and it holds until one of those settings is changed: whichever was changed
last is in force. What a red gate does is unchanged.

## Consequences

- How late a break between two tickets is found is the repository's choice: up to a day (`schedule`), until the
  machine is next quiet (`idle`), within a few landings (`every`), or when someone asks (`manual`).
- The landing of a fix ticket still does not start the gate. In `every` mode it counts as one landing like any
  other.
- `swairm status`, a refused whole-suite check and a fix ticket's brief say when the gate next runs in the mode
  in force.
- A mode picked on the board belongs to that machine's copy of the repository. Another machine follows
  `swairm.json`.
- The supervisor's loop starts the gate, so it runs by itself only in a repository whose agents are on.

## Considered options

- A mode per repository: schedule, idle, every or manual. Chosen: repositories differ in what their full suite costs, and since 0015 and 0016 a gate run blocks no builder, so when it runs can be each repository's own choice.
- One fixed rule, once a day and on request. Rejected: it was ADR-0014, and it stays as the default mode but no longer fits every repository.
- After every landing as the fixed rule. Rejected: the full suite on every ticket is the cost 0014 removed; a repository whose suite is cheap can still choose it with `every` and 1.
- A mode that runs the gate every few hours. Rejected: schedule and idle cover it until a repository needs it; it is an item in `IDEAS.md`.
- Idle with no limit on the wait. Rejected: on a machine that is never quiet the base would never be tested, so idle runs at the latest a day after the last run.
- Idle with no hour between runs. Rejected: agents editing files are light on the machine, so a quiet machine would run the full suite after nearly every landing.
- Writing the board's pick into swairm.json. Rejected: it is a tracked file in the main checkout, so the board would leave changed files in every repository it set, and landings stop on those.
- The board's pick always winning over swairm.json. Rejected: an edit to the file would then be ignored without a word; the last change wins instead.
