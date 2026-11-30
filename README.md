<p align="center">
  <img src="site/img/banner.png" alt="swairm: Write the tickets. A swarm of agents builds them." width="100%">
</p>

# swairm

**Write the tickets. A swarm of agents builds them.**

swairm lets many [Claude Code](https://claude.com/claude-code) agents build one git repository at the same time
without getting in each other's way. It is one Go binary plus a small background daemon. You (or the Claude session
you talk to) write tickets. The daemon starts a fresh builder agent for each ticket that is ready, in its own git
worktree. A ticket's work lands on your base branch only after its checks pass, and a live board in your browser
shows all of it.

[Website](https://codingninja.github.io/swairm/) · [Releases](https://github.com/CodingNinja/swairm/releases/latest) · [CI](https://github.com/CodingNinja/swairm/actions)

## Why

Swarms of agents tend to spend their tokens coordinating instead of building: long role prompts, polling loops,
and manager agents checking on other agents. swairm keeps coordination in the binary, where it costs no tokens:

- **Short outputs.** Every command prints a line or two that starts with a keyword (`LANDED`, `RUNNING`, `BUSY`)
  and names the next command.
- **No polling.** `swairm wait landed:m1-03` blocks inside the binary until that ticket lands or the deadline passes.
- **Four short role cards** ([builder](internal/app/roles/builder.md), [reviewer](internal/app/roles/reviewer.md),
  [conductor](internal/app/roles/conductor.md), [planner](internal/app/roles/planner.md)), each about 2 KB or less.
- **No manager agents.** A plain loop keeps the builder lanes full. A coordinator agent starts only when there are
  messages or questions to handle.
- **Fresh contexts.** Each agent is told to wrap up at 150k tokens, and the next one resumes from the ticket's log.

## Install

macOS is the main platform.

```sh
curl -LO https://github.com/CodingNinja/swairm/releases/latest/download/swairm-macos.pkg
sudo installer -pkg swairm-macos.pkg -target /
```

The package puts `swairm` in `/usr/local/bin`. For the logged-in user, it also writes the Claude Code skill
(`~/.claude/skills/swairm/SKILL.md`) and starts the launchd daemon. The package is not signed yet. Downloading it
with `curl` avoids the Gatekeeper prompt that a browser download gets.

With Go 1.27 or later:

```sh
go install github.com/CodingNinja/swairm/cmd/swairm@latest
swairm install
```

Each [release](https://github.com/CodingNinja/swairm/releases/latest) also has archives for Linux (amd64, arm64)
and Windows (amd64), with `SHA256SUMS`. On Linux the daemon runs as a detached process. The Windows build compiles
but has not been tested.

**You need:** git, the [Claude Code](https://claude.com/claude-code) CLI (`claude`) on your PATH, and optionally
`terminal-notifier` (`brew install terminal-notifier`), which sends you a notification when an agent has a question
only you can answer.

## Use it

In any repository, ask Claude Code to plan the work:

> Plan this into swairm tickets: a CLI that reads tide tables and prints today's high and low tides.

The session loads the swairm skill, writes the tickets and imports them. Building starts on its own. Then:

```sh
swairm status          # one screen: what's building, open questions, whether the base is green
swairm board --open    # the live board for every repository on this machine (http://127.0.0.1:8770)
swairm conduct off     # pause the agents for this repository (conduct on --lanes 4 resumes them)
```

When an agent asks something only you can decide, you get a notification. You answer it on the board or with
`swairm answer <n> "..."`.

### The board

One local page for every repository on the machine. It costs no tokens to look at. (Screenshots use an invented project.)

**Build** shows the work in progress: each live agent, where its ticket is between claimed and landed, what it is doing
right now, its context and cost, and the questions waiting for you.

<p align="center"><img src="site/img/build.png" alt="The Build view: questions for the owner, live stats, a card per building ticket with its progress and current step, up next and just landed" width="100%"></p>

**Board** groups tickets by feature or milestone, from backlog to done. Open a card for its brief, checks, log and
agents, and to put it on hold, message its builder or cancel it.

| Board | An opened ticket |
| --- | --- |
| <img src="site/img/board.png" alt="The Board view: tickets in backlog, ready, building, review and done columns, with agents and activity on the side"> | <img src="site/img/ticket.png" alt="An opened ticket card with actions, brief, accept checks, log and agents"> |

**Agent transcripts.** Click any agent to follow its session live: messages, edits, commands and their results, and a
box to message it.

<p align="center"><img src="site/img/agent.png" alt="An agent transcript panel showing grouped steps, edits, test runs and the running command" width="100%"></p>

**Plan** views: features with progress and forecasts, a dependency map with the critical path, a timeline forecast
and insights (how many lanes pay, burn-up, stuck work, spend).

| Features | Map |
| --- | --- |
| <img src="site/img/features.png" alt="The Features view: progress per epic with forecasts"> | <img src="site/img/map.png" alt="The dependency map with the critical path in orange"> |
| **Timeline** | **Insights** |
| <img src="site/img/timeline.png" alt="The timeline forecast per milestone"> | <img src="site/img/insights.png" alt="Insights: finish line, how many lanes pay, burn-up, stuck work, milestones, velocity and spend"> |

It follows your system's dark mode.

<p align="center"><img src="site/img/build-dark.png" alt="The Build view in dark mode" width="100%"></p>

### A ticket

```json
{"id": "m1-03", "title": "Parse the tide table", "milestone": "M1", "priority": 2,
 "epic": "tide-app", "type": "feature", "labels": ["backend"],
 "deps": ["m1-01"], "scope": ["src/tide/**", "tests/tide/**"], "read": ["docs/tides.md#format"],
 "brief": "Input: ... Output: ... Example: ...",
 "accept": ["parses the sample table :: go test ./src/tide/...", "the README documents the format"]}
```

- `scope` is the set of files the ticket owns. Tickets whose scopes overlap never build at the same time.
- `accept` lines ending in `:: <command>` are checked by swairm, and the ticket lands without a reviewer when they
  pass. Lines without a command go to a reviewer agent.
- `deps` must land first. Until they have, the ticket waits.

Import tickets with `swairm ticket import tickets.json`. Tickets are stored in `.git/swarm/`, which is shared by
every worktree and never committed. `swairm ticket export` writes them out.

### What a builder does

| Command | Does |
| --- | --- |
| `swairm start <id>` | claim the ticket, create or resume its worktree and branch, print a short card |
| `swairm save "note"` | commit, take file locks, log the note, rebase onto the base |
| `swairm done` | run every `accept` check, then land: rebase, squash, fast-forward the base |
| `swairm review <id>` | a reviewer's diff, checks and verdict (`accept` or `bounce "why"`) |

Agents talk to each other with `msg`, `ask`, `answer` and `inbox`. `run [--heavy] -- <cmd>` runs a long command in
the background, and `--heavy` shares a few machine-wide slots between agents, so ten builds don't run at once.

### Keeping the base green

Every few landings, `swairm gate` runs your full test suite on the base branch in the background. If it fails, it
files a priority-1 fix ticket naming the landings since the last green run, and tells every agent.
`swairm doctor --fix` returns stale claims to `ready` and cleans up finished worktrees.

### Settings

`swairm.json` at the repository root is optional: `base`, `gate` (the full test command), `gate_every`,
`stale_minutes`, `env`, and [a few more](PLAN.md). At most three heavy jobs (builds, test suites) run on the
machine at once, across every repository.

## Build from source

- `make check` runs gofmt, vet, the tests, and Linux and Windows cross-builds.
- `make build` builds the development binary, `bin/swairm-dev`.
- `make pkg` builds the macOS installer in `dist/`.

[cmd/swairm](cmd/swairm) holds the entry point, [main.go](cmd/swairm/main.go). Everything else is in
[internal/app](internal/app): the commands, the daemon, the board and the role cards. Only the Go standard library
is used. The tests drive real git repositories in temporary directories. Release assets are built by
`make release`; pushing a `v*` tag runs it in GitHub Actions and publishes the release.

[PLAN.md](PLAN.md) is the scope and design; [IDEAS.md](IDEAS.md) holds what's not in yet.

## License

[Apache 2.0](LICENSE)
