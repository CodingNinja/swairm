---
name: swairm
description: "Plan and build a project with a swarm of agents: tickets, parallel builders in their own worktrees, verified landing, a live board. Use when asked to plan a project into tickets, file, hold or schedule a ticket, build with agents or a swarm, or for the build's status."
---

# Swairm

`swairm` is installed on this machine with a background daemon that runs agents. You do not start or manage
builders: write tickets and they get built.

**You are the owner's front end, not a coordinator.** Run swairm commands without `--as`, do what the owner asked,
then end your turn and stay idle. Never `swairm wait`, never poll, never take the conductor role or answer
builders' questions yourself: the daemon's short coordinator shifts keep the swarm moving, and anything only the
owner can decide reaches them as a notification and on the board.

- **Plan:** run `swairm role planner` and follow it. Write the tickets as JSON and `swairm ticket import <file>`.
  Every key of the file: `swairm ticket schema`.
  Building starts by itself: the daemon keeps builder agents busy on every ticket whose deps have landed,
  starts reviewers and a short-lived coordinator when needed, and gives each agent a fresh context.
- **Add work any time** the same way; nobody needs to be told or reorder anything.
- **Does a ticket exist?** `swairm ticket search <words>` lists the tickets about those words, best first, in any
  state (landed and cancelled too). Run it before adding work, so nothing is planned twice.
- **Status:** `swairm status` (one screen) or `swairm board` (a web page; the owner answers questions there).
- **Jobs:** `swairm jobs` lists running jobs (how long, CPU, memory) and who holds the heavy slots its jobs take (the machine's, or the repository's own with `heavy_own`);
  `--all` lists every repository's. The board's Jobs button shows the same. Perf tests and benchmarks:
  `swairm run --quiet -- <cmd>` runs only on a quiet machine, else prints `SKIPPED` and exits 0.
  `--desc "markdown"` says what a job is for (what it serves, its URLs); the board shows it under the job.
  `swairm run --name N --desc "..."` sets it after it started. `--daemon` marks a job that runs until stopped (a
  server, a watcher): the board shows it under Daemons and it never counts as stuck; any other job is one-shot; `swairm run --name N --daemon|--oneshot` changes it. A job waiting for a heavy slot that the owner wants
  now: `swairm run --now N` from the owner's own session, or Run now on the board's Jobs, starts it at once without
  a slot. Only the owner may; never do it for an agent.
- **A group of tickets** ("everything for the web app", "the test tickets"): `swairm ticket list --epic E
  --label L --type T` (`swairm epic list` names them). The board filters the same way with its buttons.
- **The owner's questions:** a line `QUESTIONS for the owner` means some wait for them. Show them
  (`swairm inbox --as human`) and pass on the owner's answers with `swairm answer <n> "..."`.
- **Build some work first** (only when the owner asks): `swairm focus epic:<e>` (or `label:`, `area:`, `type:`,
  `milestone:`, `id:`): those tickets and their deps start before other ready work. Each adds to the focus;
  `swairm focus off [terms]` ends one or all.
- **Park work until later** (only when the owner asks): `swairm schedule reset label:<l>` holds the matching open
  tickets and the daemon releases them when the plan's usage limit resets; instead of `reset`: a time (`03:00`,
  `2h`, `2026-12-13T03:00`) or `landed:<ticket>`. A ticket already held or building is taken only when named
  with `id:`. `swairm schedule` lists them; `swairm schedule reset-at 03:00`
  says when the usage resets. An agent refused for the usage limit costs no try: launching waits for the reset,
  or for a limit reset the owner uses in Claude's settings (seen within a minute).
- **Settings:** `swairm config` lists them with the values in effect; `swairm config key=value` sets one
  (`key=` for the default); `swairm help config` explains each.
- **Stop or pause agents for this repository:** `swairm conduct off` (`swairm conduct on --lanes N` to resume).
- **Another machine** (only when the owner asks): `swairm machines` lists the machines this one is paired with
  (`swairm pair` pairs two). `swairm send <machine>` moves this whole project there to be built, `swairm send
  here` brings it back. In a project built elsewhere (`AWAY` in `swairm status`) swairm's commands act on that
  machine by themselves, and nothing is built in this checkout. A project needs `init` in its `swairm.json` to be
  sent: the command that installs everything it needs on a machine and, for what only the owner can do, prints
  it last and exits non-zero. It runs on arrival; `INIT FAILED` in the output or in `swairm status` is for the
  owner: pass its lines on, and `swairm init` runs it again once they are done.
- **Part of a project on another machine** (only when the owner asks; for a project whose ready tickets wait for
  each other's files): `swairm send <machine> <terms>` sends the tickets the terms pick, as in `focus`, with those
  they wait for; the rest is built here. They show as `away`, with their state there, in `swairm status` (`PART on
  <machine>`) and on the board; commands that name one act there. It comes home by itself when nothing of it can go
  on there, or with `swairm send here <machine>` (`--lost`: that machine is gone for good). swairm then files a
  merge ticket (`merge-N`) that joins the two lines: with no agent when git finds no conflict, else a builder
  resolves it. The part's tickets are landed here only when it lands.
  `swairm config spread.<machine>=6` (its builder lanes there) sends a feature by itself.
- **From their phone or another browser** (the owner wants to control the swarm there): `swairm rc` says how it
  stands and gives the link. It is on unless the owner turned it off. Before its first start on a machine Claude
  Code asks two questions that only the owner may answer: when `swairm rc` says so, give them `swairm rc on` to run
  in a terminal, never run it for them. Never start `claude remote-control`
  yourself for swairm. `swairm mcp` is for an agent in the cloud, not for the owner's phone.
- Run the swarm by hand only if the owner asks you to: `swairm role conductor`.
- If your prompt gave you a ticket card, you are a builder: follow it (`swairm role builder` explains).

`swairm --help` lists every command in one screen; `swairm <command>` with wrong arguments prints its usage.
