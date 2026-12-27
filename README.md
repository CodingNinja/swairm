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

[Website](https://codingninja.github.io/swairm/) · [What's new](https://codingninja.github.io/swairm/whats-new.html) · [Releases](https://github.com/CodingNinja/swairm/releases/latest) · [Changelog](CHANGELOG.md) · [CI](https://github.com/CodingNinja/swairm/actions)

## Why

Swarms of agents tend to spend their tokens coordinating instead of building: long role prompts, polling loops,
and manager agents checking on other agents. swairm keeps coordination in the binary, where it costs no tokens:

- **Short outputs.** Every command prints a line or two that starts with a keyword (`LANDED`, `RUNNING`, `BUSY`)
  and names the next command.
- **No polling.** `swairm wait landed:m1-03` blocks inside the binary until that ticket lands or the deadline passes.
- **Four short role cards** ([builder](internal/app/roles/builder.md), [reviewer](internal/app/roles/reviewer.md),
  [conductor](internal/app/roles/conductor.md), [planner](internal/app/roles/planner.md)), each about 2 KB or less.
- **No manager agents.** A plain loop keeps the builder lanes full. A question to the conductor gets its own
  answerer agent, which ends once the asker confirms; a coordinator agent starts only for other messages.
- **Fresh contexts.** Each agent is told to wrap up at 150k tokens, or at its ticket's own limit where one agent must hold more, and the next one resumes from the ticket's log.
- **Stuck work is noticed without a model.** A plain check finds a builder blocked behind a long job or a wait; only
  then does a short investigator agent look, and you hear about what it could not fix.

## Features

Each area has a page on the website with all its features, commands, settings and the decisions behind it.

| Area | What you get |
| --- | --- |
| [Plan & tickets](https://codingninja.github.io/swairm/features/planning.html) | ask for a plan in plain words; tickets that own their files and prove themselves with checks; search, features, labels, a model and effort level per ticket; tickets scheduled to start at a time, after a merge or when your usage limit resets |
| [Builders & lanes](https://codingninja.github.io/swairm/features/builders.html) | a builder per ready ticket in its own worktree, lanes kept full by a loop with no model, fresh contexts at 150k or a ticket's own limit, growing at each hand-over, no early exits; builders read their instruction files from the prompt cache; work waits for a usage limit to reset and restarts by itself |
| [Files & landing](https://codingninja.github.io/swairm/features/landing.html) | one building ticket per file, checks in a clean environment, landing under one lock that never undoes a commit made meanwhile, your merge strategy, conflicts that name who changed the files and conflict fixes checked against them |
| [Jobs & heavy slots](https://codingninja.github.io/swairm/features/jobs.html) | detached jobs with logs, three heavy slots per machine shared fairly or a repository's own, `QUEUED` runs, Run now, one-at-a-time jobs, commands kept light |
| [Waiting & hurry](https://codingninja.github.io/swairm/features/waiting.html) | `swairm wait` blocks in the binary, deadlocks reported, lane lending, `HURRY` and follow-ups |
| [Questions & notifications](https://codingninja.github.io/swairm/features/talk.html) | message a running agent, questions that don't block, answers from a Herald notification, Quiet, Standard or Verbose; a message to everyone is news for a day |
| [The gate](https://codingninja.github.io/swairm/features/gate.html) | your full suite on the base on a schedule, when idle, every N landings or on request; a fix ticket when it turns red; a daily health check of the setup |
| [Stuck work](https://codingninja.github.io/swairm/features/stuck.html) | three plain rules every 30 seconds, then a short investigator agent; you hear what it could not fix |
| [Focus](https://codingninja.github.io/swairm/features/focus.html) | build a feature, label, filter or single ticket first |
| [The board](https://codingninja.github.io/swairm/features/board.html) | Build, Board, Features, Map, Timeline, Insights and Jobs for every repository; live agent transcripts; All projects |
| [More machines](https://codingninja.github.io/swairm/features/machines.html) | pair a second machine on your network with one code, send it a whole project or a part of one, and keep watching and steering from the machine you sit at |
| [Two machines, one project](https://codingninja.github.io/swairm/features/parts.html) | one feature is built on a second machine on a line of commits of its own while the rest is built here; swairm merges the two, with an agent that knows both sides when they conflict and with none when they don't; `spread` sends features by itself |
| [Settings](https://codingninja.github.io/swairm/features/settings.html) | every limit is a setting: `swairm config`, `swairm.json`, or one window on the board; a remote agent can command your projects over MCP (`swairm mcp`); a second machine on your network builds whole projects, or a part of one (`swairm pair`, `swairm send`) |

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
[Herald](https://github.com/mdsakalu/herald) (`brew install mdsakalu/tap/herald`), which notifies you of the swarm's
events and of questions only you can answer, and lets you answer them from the notification.

## Use it

In any repository, ask Claude Code to plan the work:

> Plan this into swairm tickets: a CLI that reads tide tables and prints today's high and low tides.

The session loads the swairm skill, writes the tickets and imports them. Building starts on its own. Then:

```sh
swairm status          # one screen: what's building, open questions, whether the base is green
swairm board --open    # the live board for every repository on this machine (http://127.0.0.1:8770)
swairm conduct off     # pause the agents for this repository (conduct on --lanes 4 resumes them)
swairm focus epic:web-app             # build a feature first (or label:, area:, type:, milestone:); adds to the focus; focus off ends it
swairm focus id:m1-03                # build this ticket and its deps first; other work fills free lanes
swairm ticket set m1-03 watch=true    # every event about it comes to you as a notification, in its own thread
```

When an agent asks something only you can decide, you get a notification. You answer it from the notification
(type a reply, or pick Yes, No or the agent's default), on the board, or with `swairm answer <n> "..."`. You can
also answer from the notification when one agent asks another (tick `asked` in Settings to get these), and from the
alert when a ticket has waited too long for an answer. The reply box and buttons show when Herald's notification
style is Alerts (System Settings, Notifications, Herald). Without Herald nothing is sent: the questions wait on the
board and in `swairm status`, or set `notify` to a command of your own.

### The board

One local page for every repository on the machine: pick a project from the menu, or **All projects** for every
project's tickets and agents on one board. It costs no tokens to look at. (Screenshots use invented projects.)

**Build** shows the work in progress: each live agent, where its ticket is between claimed and landed, what it is doing
right now, its tokens and context as two lines over the last ten minutes, its CPU, memory and network (its jobs
included), and the questions waiting for you. A builder
that waits says what for (a job, a ticket to land), with a button to it.

<p align="center"><img src="site/img/build.png" alt="The Build view: questions for the owner, live stats, a card per building ticket with its progress and current step, up next and just landed" width="100%"></p>

**All projects** puts every project's tickets and agents on one board. The menu shows each project's lanes, work in
progress and questions.

<p align="center"><img src="site/img/projects.png" alt="All projects: the project menu with each project's lanes, work in progress and questions, over one Build view of every project's tickets" width="100%"></p>

**Board** groups tickets by feature or milestone, from backlog to done. Open a card for its brief, checks, log and
every agent that worked on it, and to put it on hold, focus on it, message its builder or cancel it.
Focus on a feature from its card in Features, or on whatever the filters show with Focus on these.

| Board | An opened ticket |
| --- | --- |
| <img src="site/img/board.png" alt="The Board view: tickets in backlog, ready, building, review and done columns, with agents and activity on the side"> | <img src="site/img/ticket.png" alt="An opened ticket card with actions, brief, accept checks, log and agents"> |

**Ticket dates.** Every ticket keeps its history: each thing that happened to it, when, who did it (an agent, you or
swairm) and a note. Created, started, a question asked and answered, a builder stopped for its context and taken
over, bounced and why, landed with its commit.

**A card's timeline.** Each card on the board, and each tile in Build, draws its dates as dots along its top edge,
oldest on the left. The dots are spaced by the time between them, so a burst of changes stays readable beside a gap
of days. The colour says what happened:

- blue: started or taken over
- purple: sent for review
- green: landed
- orange: bounced or looked stuck
- red: an agent stopped, or put on hold

A hollow dot is something said: created, a message, a question or its answer. Hover a dot for what happened, when,
who did it, its note and how long after the one before (here, the question a builder asked); an opened card lists
them all.

<p align="center"><img src="site/img/card-timeline.png" alt="A swimlane on the board: each card has its dates as dots on its top edge; one dot is hovered and shows Asked, when, by builder-2, the question, and the time since the one before" width="100%"></p>

<p align="center"><img src="site/img/dates.png" alt="A ticket's dates: everything that happened to it, when, and who did it" width="100%"></p>

**Agent transcripts.** Click any agent to follow its session live: messages, edits, commands and their results, the
screenshots it took (click one to enlarge it), the command running now in full with its time, CPU, memory and network,
and a box to message it.

<p align="center"><img src="site/img/agent.png" alt="An agent transcript panel showing grouped steps, edits, test runs and the running command" width="100%"></p>

**Plan** views: features with progress and forecasts, a dependency map with the critical path, a timeline forecast,
insights (how many lanes pay, burn-up, stuck work, spend) and the running jobs (how long each has run, its CPU and
memory, who holds the heavy slots).

| Features | Map |
| --- | --- |
| <img src="site/img/features.png" alt="The Features view: progress per epic with forecasts"> | <img src="site/img/map.png" alt="The dependency map with the critical path in orange"> |
| **Timeline** | **Insights** |
| <img src="site/img/timeline.png" alt="The timeline forecast per milestone"> | <img src="site/img/insights.png" alt="Insights: finish line, how many lanes pay, burn-up, stuck work, milestones, velocity and spend"> |

**Jobs** and **Settings**: every job with its description, CPU, memory, network and heavy slot, and Run now for one that
waits; every setting in one window (the cog, or `,`), notifications included.

| Jobs | Settings |
| --- | --- |
| <img src="site/img/jobs.png" alt="The Jobs menu: every job with its description, CPU and memory, who holds the heavy slots, and Run now for a job waiting for a slot"> | <img src="site/img/settings.png" alt="The Settings window on Notifications: the Quiet, Standard, Verbose and Custom profiles"> |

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

`swairm ticket search tide table` lists the tickets about those words, best match first, in any state: ready,
building, landed or cancelled. Agents run it before they write a ticket, so the same work is not planned twice.

A ticket can carry any other key you like (`"size": 120`, `"design": "..."` in the file, or
`swairm ticket set m1-03 owner=sam`). swairm keeps it as written and shows it with the ticket.

### What a builder does

| Command | Does |
| --- | --- |
| `swairm start <id>` | claim the ticket, create or resume its worktree and branch, print a short card |
| `swairm save "note"` | commit, take file locks, log the note, rebase onto the base |
| `swairm done` | run every `accept` check, then land: rebase, squash (or your `merge_strategy`), fast-forward the base |
| `swairm review <id>` | a reviewer's diff, checks and verdict (`accept` or `bounce "why"`) |

Agents talk to each other with `msg`, `ask`, `answer` and `inbox`. `run [--heavy] -- <cmd>` runs a long command in
the background, and `--heavy` shares a few machine-wide slots between agents, so ten builds don't run at once. A
heavy run that has to wait for a slot returns at once with `QUEUED job:N` and its place in line: the job starts by
itself, and `swairm wait job:N` waits for its result.
`swairm jobs` lists what is running, for how long and with how much CPU and memory, and who holds the slots;
`swairm jobs --all` lists every repository's jobs. The board's **Jobs** menu (key `j`) shows the same as one card per job, newest first, with how many wait on it,
its whole command and its notes. Pills pick One-shot (the default), Daemons (started with `swairm run --daemon`: they run until stopped) or All. Each card
has Log, Notes, Restart and Stop, and Run now when it waits for a slot. `swairm run --stop <name>` and the board's
Stop terminate the job's children too, including separate process groups. Restart waits for that cleanup before
starting the replacement.

### When a builder waits on another ticket

A builder often needs another ticket's work first, and waits for it with `swairm wait landed:<id>` (or `ticket:<id>`,
or `free:<path>` for a file another ticket holds). swairm helps the awaited ticket through, with no model:

- **Files give way.** A building ticket's scope and file locks don't stop one of its deps, or a ticket its builder
  waits on, from starting and editing those files. Two tickets that wait on each other both keep theirs.
- **The lane is lent.** When every lane is busy, the awaited ticket starts beside the full lanes in the waiting
  builder's place, and nothing else does.
- **The holdup is told to hurry.** After two minutes (`hurry_after`), and once it has worked on its ticket for ten, the awaited ticket's builder gets one `HURRY`
  message: land what its acceptance lines need now, and file the rest with `swairm ticket new --follow-up`
  (`--takes a3` moves acceptance line a3 to the follow-up, which must pass it there). A follow-up waits for its
  ticket and joins its feature. While someone waits on that ticket it goes into the focus,
  so it starts first once its ticket lands. A ticket that has not started does the same to the building ticket it
  needs landed, or whose files it wants: firmly when it is focused, as a gentle `BLOCKING` nudge when it
  is plain. The builder who starts next sees what was left out (`HANDOFF`).

### Stuck work

A builder blocked in `run`, `done` or `wait` is alive, so nothing looks wrong while a job hangs or a wait never
ends. Every 30 seconds the daemon checks three plain rules on building tickets, with no model:

- a job of the ticket has run 30 minutes (time queued for a heavy slot does not count);
- the ticket has waited 30 minutes for something other than a landing or a job;
- nothing was saved for 60 minutes, with no job or wait running.

For a ticket that trips one, the daemon starts a short investigator agent with one tool and a small model. It may
only stop a useless, duplicate or hung job (`swairm run --stop`) or message the builder, and it ends with
`fixed: ...` or `not fixed: ...`. You are notified of what it could not fix, and of a wait for an answer at once.
The same thing is not looked at again for two hours. `swairm status` shows these as `SUSPECT`.

### Keeping the base green

The gate runs your full test suite on the base branch in the background. You choose when, per project, with
`gate_mode` in `swairm.json` or the gate control in the board's header (under All projects it sets every project):

| Mode | The gate runs |
| --- | --- |
| `schedule` (default) | once a day at `gate_at`, 03:00 by default |
| `idle` | when the machine is quiet: load under `gate_load` percent of its cores (50 by default), at most once an hour, and at the latest a day after the last run |
| `every` | after `gate_every` tickets have landed (5 by default) |
| `manual` | only when you ask |

It only runs by itself when tickets have landed since its last run, and `swairm gate` or Run gate now on the board
runs it at once in any mode. If it fails, it files a priority-1 fix ticket naming the landings since the
last green run, and tells every agent; with `gate_rerun` the fix ticket reruns only the tests that failed.
`swairm doctor --fix` returns stale claims to `ready` and cleans up finished worktrees.

### Settings

`swairm config` lists every setting with the value in effect and where it comes from; `swairm config lanes=5`
sets one (`lanes=` puts the default back, `stuck.job=45` sets one part of `stuck`), and `swairm help config`
explains each. The cog at the top right of the board (key: `,`) edits the same settings in one window. Repository
settings go in `swairm.json` at the repository root (commit it); the common ones:

| Key | What it sets |
| --- | --- |
| `base`, `gate`, `gate_rerun` | the base branch, the full test command, how a fix ticket reruns only failed tests |
| `merge_strategy` | how a ticket lands after it is rebased: `squash` (default, one commit per ticket), `rebase` (its own commits) or `merge` (a merge commit) |
| `gate_mode`, `gate_at`, `gate_load`, `gate_every` | when the gate runs by itself: `schedule` (daily at `gate_at`), `idle` (load under `gate_load` percent of the cores), `every` (`gate_every` landings) or `manual` |
| `lanes`, `agent_models`, `max_context` | builders at once, a model per role, the context size at which an agent wraps up |
| `type_context` | `max_context` for the tickets of a type, such as `{"review": 300000}`. A ticket's own comes first: `swairm ticket set <id> max_context=300k`. A raised limit holds up to three quarters of the model's context window |
| `heavy_checks` | words that make a check heavy, so it waits for a heavy slot |
| `heavy_own` | heavy slots of this repository's own; unset, its heavy jobs share the machine's `heavy_slots` |
| `heavy_alone` | words: jobs and checks whose command has the same one run one at a time (for a command that works on data outside its worktree); never a server, a job whose name `stuck.servers` matches |
| `light_checks` | words that keep a command light, such as a flag that only lists tests: a check, gate or job command with one is never heavy or run alone because of a `heavy_checks` or `heavy_alone` word; the `--heavy` marker still makes it heavy |
| `worktree_reset` | shell command the daemon runs in a ticket's worktree just before its builder starts; the builder is told the result and the end of its log. A worktree can be a landed ticket's, reused: redo what its tools made there that records its path, such as a virtualenv. None set: nothing runs |
| `stuck` | the stuck-work limits in minutes: `{"job": 30, "save": 60, "wait": 30, "again": 120, "servers": "^(preview\|dev-.*)$"}`; `servers` names jobs meant to run for hours, `-1` turns a rule off |
| `spread`, `spread_min` | paired machines that are sent features of this project by themselves, each with how many builders it runs there: `{"<machine>": 6}`; the fewest tickets worth sending (5) |
| `merge_check` | the command that must pass before work built on another machine is merged in, such as your build and quick tests |
| `env`, `notify` | variables for every check and job; the command that notifies you |
| `notify_tags` | the notifications you get: a profile, `quiet`, `standard` (the default) or `verbose`, or boxes you tick in the board's Settings, under Notifications, by kind (`question`, `landed`, `job-failed`, ...) and ticket priority (`p1` to `p3`); by default questions, messages, alerts and what needs a look |

The limits the daemon acts on are settings too: `stop_context`, `handover_grow`, `max_tries`, `stop_blocks`, `pause_minutes`,
`review_every`, `review_batch`, `answerers`, `conductor_away`, `dir_lock_at`, `hurry_after` and
`stuck.investigators`.

At most three heavy jobs (builds, test suites) run on the machine at once, across every repository that has no heavy
slots of its own (`swairm config heavy_own=2` in a repository gives it two, apart from everyone else's). That number
(`heavy_slots`), the board's port (`board_port`) and its berth name (`board_name`: the daemon registers the board with berth when it starts; `""` turns it off) are machine settings, kept in `~/.swarm/config.json`:
`swairm config heavy_slots=4` works from any folder. A job you want now without waiting for a slot: Run now on the
board's Jobs, or `swairm run --now <name>` from your own session. It starts at once and holds no slot, so the
machine runs one heavy job more until it ends. Agents cannot do this.

## Build one project on two machines

Only one ticket at a time may change a file, so in a project where many tickets need the same files, more builders on
one machine do not help: they wait for each other. A second machine does. It takes some of the tickets and builds them
on its own copy of the code, while this machine builds the rest, and swairm merges the two when it is done
([decision 0097](decisions/0097-a-part-of-a-project-is-built-on-another-machine-and-merged-back.md)).

1. **Pair the machines, once:** `swairm pair` on one shows a code; `swairm pair CODE` on the other uses it. Both need
   the same release of swairm. The project needs `init` in its `swairm.json`, the command that installs what it needs.
2. **Send a part:** `swairm send <machine> epic:<feature>` sends a feature's unfinished tickets, with the tickets they
   wait for. The words that pick them are those of `swairm focus` (`epic:`, `label:`, `milestone:`, `id:`). Choose a
   part that has little to do with the rest: the less both sides change the same files, the easier the merge. It is
   built there with as many builders as run here, unless `spread` (below) gives that machine a number of its own.
3. **Watch it here:** `swairm status` and the board show those tickets with the machine's name and how they are there.
   You hold, change or message them from here, and its agents' questions reach you here.
4. **It comes home by itself** when nothing more can be built there. `swairm send here <machine>`, or Bring home in the
   board's machines menu, brings it back sooner. If that machine is gone for good, add `--lost`: you keep what was
   fetched from it, and the rest is built again here.
5. **The merge is a ticket** (`merge-1`). When git finds no conflict, swairm runs its checks and lands it with no agent.
   Otherwise an agent resolves it, told what each side built and why. Set `merge_check` to your build and quick tests:
   without it the only check is that no conflict marker is left. The part's tickets count as landed once the merge has.

To have swairm send features by itself: `swairm config spread.<machine>=6`, where 6 is how many builders run there.
It picks the feature with the most tickets that can start without the rest of the project, at least `spread_min` (5).

## Control it from your phone

Remote Control puts a Claude session that runs on your machine into claude.ai and the Claude app, and swairm keeps
one running for all your projects, with nothing to turn on
([decisions 0094](decisions/0094-the-owner-controls-swairm-from-claude-ai.md) and
[0096](decisions/0096-remote-control-is-on-unless-the-owner-turns-it-off.md)).

1. **Answer Claude Code, once on each machine:** before its first start Claude Code asks two questions (trust the
   folder, enable Remote Control), which only you can answer. Click the notification swairm sends about them, or
   run `swairm rc on` in a terminal. To trust the folder, press the down arrow to `Yes, I trust this folder`, then
   Enter; say yes to Remote Control; press Ctrl+C when it shows the address. The daemon keeps it running from then
   on. The board's Phone button shows the same link, and turns it off and on again.
2. **Turn on phone notifications:** `/config` in any Claude Code session, then `Push when Claude decides` and
   `Push when actions required`.
3. **Find it:** in the Claude app, on the Code tab, under `swairm <your machine's name>`, or by the link that
   `swairm rc` and the board show. Open it once and say hello: until then it cannot tell your phone about questions.

- **What it can do:** say what is building and what waits for you, answer questions, plan and add tickets, hold,
  prioritise and focus them, schedule, review, pause a project, start a queued job or stop one, and look at your
  projects' files and pictures. A question, message or alert that you have not dealt with after `rc_after` minutes
  (2 by default) is pushed to your phone.
- **What asks you first:** changing a setting, and turning Remote Control off.
- **What it cannot do:** it has no shell and cannot change files, so any work on a project is a ticket. It does not
  answer a question for you.
- **The machine must be awake.** With `rc_awake` (on by default) a Mac on mains power stays awake while the server
  runs; on battery it sleeps, and so does a closed laptop.
- **More than one machine:** each has its own session, under its own name, and `swairm rc` lists the others.
- **More than one Claude account:** the session belongs to the account Claude Code is signed in to. Sign in to
  another one, and within half a minute swairm restarts it there
  ([decision 0098](decisions/0098-the-remote-control-server-follows-the-login.md)): that account gets a session of
  its own, under the same name, and what waited for your phone is told through it.
- **Turn it off:** `swairm rc off`. It stays off until `swairm rc on`.

**Security.** Your machine only makes outgoing connections: no port is opened and there is no tunnel. Whoever is
signed in to your Claude account can use it; Trusted Devices, a setting on claude.ai, narrows that to your own
devices. A ticket's checks are commands your machine runs, so whoever steers the session can make it run code
through a ticket, as you can at the desk. Anthropic stores the conversation, as it does any Remote Control session.
It needs a sign-in with a Claude plan, not an API key.

## Build from source

- `make check` runs gofmt, vet, the tests, and Linux and Windows cross-builds.
- `make build` builds the development binary, `bin/swairm-dev`. Its daemon has its own launchd job, board port (the
  one above the installed board's, 8771 by default) and berth name, so it runs beside the installed one.
- `make pkg` builds the macOS installer in `dist/`.

[cmd/swairm](cmd/swairm) holds the entry point, [main.go](cmd/swairm/main.go). Everything else is in
[internal/app](internal/app): the commands, the daemon, the board and the role cards. Only the Go standard library
is used. The tests drive real git repositories in temporary directories. Release assets are built by
`make release`; pushing a `v*` tag runs it in GitHub Actions and publishes the release.

## Documentation

| Document | What it holds |
| --- | --- |
| [PLAN.md](PLAN.md) | the scope: what swairm does, and what is out of scope |
| [internal/app/ARCHITECTURE.md](internal/app/ARCHITECTURE.md) | how it is built: the parts, the file that holds each, what is on disk |
| [decisions/](decisions/README.md) | why: one record per decision, with the options that were turned down |
| [IDEAS.md](IDEAS.md) | what is not in yet, and when to look at each idea again |
| [CHANGELOG.md](CHANGELOG.md) | what changed in each release |
| [CLAUDE.md](CLAUDE.md) | the standing instructions for an agent working on swairm itself |
| [skill.md](internal/app/skill.md) | the Claude Code skill that `swairm install` writes |
| [tickets.schema.json](internal/app/tickets.schema.json) | the JSON schema of a `swairm ticket import` file: `swairm ticket schema` prints it, and it is written beside the skill |

## License

[Apache 2.0](LICENSE)
