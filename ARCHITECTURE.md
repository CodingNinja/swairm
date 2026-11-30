---
type: architecture
status: current
---

# Architecture

How swairm is built: the parts, the file that holds each one, and what is on disk. [PLAN.md](PLAN.md) says what
swairm does, and [decisions/](decisions/README.md) says why.

## One binary

Everything is one command. [main.go](cmd/swairm/main.go) is the entry point, and all the code is one Go package,
[internal/app](internal/app), on the Go standard library only. Agents and people run the same binary, and the
daemon is that binary running `swairm daemon`. The parts talk only through files in the state directory, so no
part depends on another one being alive.

## Who runs it

| Who | What it is |
| --- | --- |
| The owner's session | writes tickets when asked to plan; after that it is only a front end |
| Builder | a headless Claude Code agent, one per ticket, in the ticket's own worktree |
| Reviewer | started when tickets wait for review; accepts or bounces |
| Coordinator shift | started only when messages or questions need judgement; short, then gone |
| Investigator | started only for a ticket that looks stuck; one tool, a small model |

Each of them runs `swairm <command>`. Who is asking comes from the worktree the command runs in, or from `--as`
([app.go](internal/app/app.go)). The four role cards ([builder](internal/app/roles/builder.md),
[reviewer](internal/app/roles/reviewer.md), [conductor](internal/app/roles/conductor.md),
[planner](internal/app/roles/planner.md)) are built into the binary by [roles.go](internal/app/roles.go).

## A ticket's life

A ticket is one JSON file: id, title, milestone, epic, priority, deps, scope, acceptance lines and a brief. Its
states are `ready` (deps landed), `building`, `review`, `landed`, `hold` and `cancelled`. A builder moves it with
four commands:

| Command | What happens | It prints |
| --- | --- | --- |
| `swairm start <id>` | claims the ticket, creates or resumes its worktree and branch | `STARTED`, `RESUMING` or `BUSY` |
| `swairm save "note"` | commits, locks the changed files, adds the note to the ticket's log | `BUSY <file> is owned by <id>` when another ticket owns a file |
| `swairm done` | runs every acceptance command, then lands | `LANDED`, `NOT DONE`, `SUBMITTED` or `CONFLICT` |
| `swairm review <id>` | the reviewer's packet; `accept` lands it, `bounce "why"` sends it back | `LANDED` or `BOUNCED` |

## The parts

### Commands and identity

[app.go](internal/app/app.go) holds the command table, the caller's identity and the help text. Every command
first prints up to five unread messages for whoever runs it.

### Tickets

[ticket.go](internal/app/ticket.go) holds the ticket record, its states and the `ticket` commands (new, import,
list, show, set, export). [epic.go](internal/app/epic.go) groups tickets by feature, type and label.
[urgent.go](internal/app/urgent.go) pushes one ticket through: while a ticket is urgent, only it and its deps
start.

### File ownership, checks and landing

[work.go](internal/app/work.go) holds `start`, `save`, `done` and `review`.

- **Ownership.** A live ticket owns a file by its scope or by a lock taken at `save`. A ticket that changes six or
  more files in one directory locks the directory. Files matching `shared` in `swairm.json` are never locked.
- **Checks.** `done` runs each acceptance command in a cut-down environment: `PATH`, `HOME` and the like, plus the
  repository's `env`. The same checks refused twice sends `STUCK` to the conductor.
- **Landing.** Under one lock the ticket is rebased, squashed into one commit titled `<id>: <title>` with an
  `Agent-Task` trailer, and the base is fast-forwarded. A conflict goes back to the builder with the files
  ([git.go](internal/app/git.go)).

### Jobs and heavy slots

[job.go](internal/app/job.go) runs a command detached, with its output in a log, so it outlives the agent's tool
call. `--heavy` takes one of three machine-wide slots, which are file locks: a dead job frees its slot. A free
slot goes to the waiting repository that holds the fewest. [load.go](internal/app/load.go) holds the slot count,
`swairm jobs` and the one use of the machine's load: `run --quiet` runs only on a quiet machine.

### Waiting

[wait.go](internal/app/wait.go) blocks inside the binary until a condition holds or the deadline passes, then
prints one line. Live waits are recorded, so a ring of tickets waiting on each other is reported as a deadlock.
[machine.go](internal/app/machine.go) sets how long a wait lasts (9 minutes, or 55 for agents the daemon starts)
and keeps Claude Code's command timeouts long enough for it.

### Talking

[talk.go](internal/app/talk.go) holds `msg`, `ask`, `answer` and `inbox`. Messages are numbered files with a read
cursor for each reader. A question to `human` notifies the owner. [hook.go](internal/app/hook.go) is the hook the
daemon gives its agents: after every tool call an agent's unread messages are added to its context.

### The gate and doctor

[gate.go](internal/app/gate.go) runs the repository's full test command on the base, daily and on request, and
files a priority-1 fix ticket when it turns red. It also refuses a ticket check that runs a command the gate
runs. `doctor` checks the machine's setup and, inside a repository, what crashed or forgotten agents left behind;
`doctor --fix` returns stale claims to `ready` and cleans up finished worktrees.

### The supervisor

[conduct.go](internal/app/conduct.go) is the loop the daemon runs for each repository, with no model. It fills the
builder lanes (three by default), starts a reviewer when the review queue has work, and starts a coordinator
shift only when there are messages or questions for the conductor, and never while a conductor session of the
owner's is active. Each agent writes its stream to a log file, so it outlives a daemon restart and the next
daemon adopts it. The loop reads each log as it grows: at `max_context` it sends `WRAP UP`, at 1.4 times that it
stops the agent. Unfinished work goes back with a back-off, and on hold after four tries.

[stuck.go](internal/app/stuck.go) is the watcher for stuck work: three plain rules on building tickets every 30
seconds, and a short investigator agent only for a ticket that trips one.

### The daemon and the install

[daemon.go](internal/app/daemon.go) is the machine daemon: a launchd agent on macOS, a detached process on Linux.
Any swairm command starts it, and restarts it when the binary is newer. [install.go](internal/app/install.go) is
`swairm install`: it writes the Claude Code skill from [skill.md](internal/app/skill.md) and registers the daemon.
The macOS package runs it for the logged-in user ([postinstall](packaging/scripts/postinstall)).

### The board

[board.go](internal/app/board.go) serves one local web page, [board.html](internal/app/board.html), for every
registered repository, on port 8770 by default. [allrepos.go](internal/app/allrepos.go) is its All projects view.
[transcript.go](internal/app/transcript.go) reads an agent's transcript from Claude Code's session file.
[summary.go](internal/app/summary.go) writes a one-line description of each ticket in the Build view with the
Mac's on-device model, through a small helper ([summarize.swift](internal/app/summarize.swift)).
[status.go](internal/app/status.go) is the same picture as one screen in the terminal.

### Settings

[config.go](internal/app/config.go) reads a repository's optional `swairm.json` and holds `swairm help config`,
which lists every key.

### The store

[store.go](internal/app/store.go) finds the repository and its state directory, writes each record as a whole
file (a temporary file, then a rename), and keeps the machine's registry of repositories.
[lock_unix.go](internal/app/lock_unix.go) and [lock_windows.go](internal/app/lock_windows.go) are the file locks.

## What is on disk

One repository's swarm is under `<git common dir>/swarm/`. Every worktree shares it, and git never sees it.

| Path | Holds |
| --- | --- |
| `tickets/<id>.json` | the ticket: state, log of notes, check results, attempts, cost |
| `epics/` | the names of the features tickets belong to |
| `locks/`, `files.lock` | who owns which file or directory |
| `msgs/`, `questions/`, `seen/` | numbered messages and questions, and a read cursor for each reader |
| `alive/<id>` | when a ticket's agent was last heard from |
| `jobs/`, `runs/<id>/` | detached jobs with their logs and exit codes; each check's output |
| `waits/` | live waits, for deadlock detection |
| `agents/` | each agent the daemon started: role, ticket, context size, cost, stream log |
| `gate.json`, `gate.log` | the base's health and the last gate run |
| `stuck.json` | what the stuck-work watcher has already looked at |
| `events.log` | one line per event; the board shows it |
| `conduct.on`, `conduct.off` | whether the daemon runs agents for this repository |
| `land.lock`, `seq/` | the one-at-a-time landing lock; counters for ids |

Each ticket's worktree is `<repo>/.worktrees/<id>` on the branch `swarm/<id>`. It is kept when a builder stops,
so the next one resumes. The machine's part is in `~/.swarm/`: the registry of repositories, the heavy-slot
locks, and the daemon's record and log.

## Tests

The tests in [internal/app](internal/app) drive real git repositories in temporary directories. One more test,
[nonames_test.go](cmd/swairm/nonames_test.go), fails on any tracked file that names a registered repository or a
path on this machine. Timing checks only warn.

## Building and shipping

The [Makefile](Makefile) has every command:

- `make check` runs gofmt, vet, the tests, and Linux and Windows cross-builds.
- `make build` builds the development binary, which has its own daemon label and never replaces the installed one.
- `make deploy` builds and signs the installed binary; the next swairm command restarts the daemon on it.
- `make pkg` builds the macOS installer, and `make release` builds every release asset.

Pushing a `v*` tag runs `make release` in GitHub Actions and publishes the release
([release.yml](.github/workflows/release.yml)). The website is [site/index.html](site/index.html), published by
[pages.yml](.github/workflows/pages.yml). [ci.yml](.github/workflows/ci.yml) runs the checks on every push to the
base branch and on pull requests.
