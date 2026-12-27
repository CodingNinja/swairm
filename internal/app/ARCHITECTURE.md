---
type: architecture
status: current
---

# Architecture

How swairm is built: the parts, the file that holds each one, and what is on disk. This folder is all of swairm's
code. [PLAN.md](../../PLAN.md) says what swairm does, and [decisions/](../../decisions/README.md) says why.
[architecture.html](../../architecture.html) is the same map as an illustrated page: a change here updates it too.

## One binary

Everything is one command. [main.go](../../cmd/swairm/main.go) is the entry point, and all the code is one Go
package, this one (`internal/app`), on the Go standard library only. Agents and people run the same binary, and
the daemon is that binary running `swairm daemon`. The parts talk only through files in the state directory, so
no part depends on another one being alive.

## Who runs it

| Who | What it is |
| --- | --- |
| The owner's session | writes tickets when asked to plan; after that it is only a front end |
| Builder | a headless Claude Code agent, one per ticket, in the ticket's own worktree |
| Reviewer | started when tickets wait for review; accepts or bounces |
| Coordinator shift | started only when messages or questions need judgement; short, then gone |
| Answerer | one per question to the conductor; answers, then ends once the asker confirms |
| Investigator | started only for a ticket that looks stuck; one tool, a small model |

Each of them runs `swairm <command>`. Who is asking comes from the worktree the command runs in, or from `--as`
([app.go](app.go)). The four role cards ([builder](roles/builder.md),
[reviewer](roles/reviewer.md), [conductor](roles/conductor.md),
[planner](roles/planner.md)) are built into the binary by [roles.go](roles.go).

## A ticket's life

A ticket is one JSON file: id, title, milestone, epic, priority, deps, scope, acceptance lines and a brief. Its
states are `ready` (deps landed), `building`, `review`, `landed`, `hold`, `cancelled` and `away`: a paired machine
builds it as part of the project (Other machines, below). An away ticket owns no file and is not started here; `on`
is the machine, and `there` its state there as last seen. One that landed there stays `away` until its line's merge
lands here. A builder moves it with
four commands:

| Command | What happens | It prints |
| --- | --- | --- |
| `swairm start <id>` | claims the ticket, creates or resumes its worktree and branch | `STARTED`, `RESUMING` or `BUSY` |
| `swairm save "note"` | commits, locks the changed files, adds the note to the ticket's log | `BUSY <file> is owned by <id>` when another ticket owns a file |
| `swairm done` | runs every acceptance command, then lands | `LANDED`, `NOT DONE`, `SUBMITTED` or `CONFLICT` |
| `swairm review <id>` | the reviewer's packet; `accept` lands it, `bounce "why"` sends it back | `LANDED` or `BOUNCED` |

## The parts

### Commands and identity

[app.go](app.go) holds the command table, the caller's identity and the help text. The help names every
command in groups of lines within 120 characters, because agents cut long lines when they read them;
`help <command>` and `<command> --help` print that command's group ([help_test.go](help_test.go)). Every command
first prints up to five unread messages for whoever runs it, unless that is a daemon agent with the hook, whose
messages come through it (decision 0065).

### Tickets

[ticket.go](ticket.go) holds the ticket record, its states and the `ticket` commands (new, import,
list, show, set, export, and schema, which prints [tickets.schema.json](tickets.schema.json)). [search.go](search.go) is `ticket search`: the tickets about some words, in any state,
ranked by how rare each word is and where it was found; the board's search box asks it too (`GET /api/search`).
[epic.go](epic.go) groups tickets by feature, type and label. [sizing.go](sizing.go) checks a ticket's `effort`
and `weight`, the planner's guesses at its length and load (decision 0058). [limits.go](limits.go) works out an
agent's context limits: its ticket's `max_context`, else `type_context` for its type, else the repository's, held
to three quarters of the model's context window as the agent command last reported it (decision 0068), and
multiplied with its token budget by `handover_grow` for each hand-over of the ticket (decision 0080).
[focus.go](focus.go) is the owner's focus: the tickets some filter terms match, and their deps, start first.
[schedule.go](schedule.go) holds tickets the same terms match until an event (the usage reset, a time, a ticket
landing) and releases them from the daemon's 30-second pass; it also keeps the machine's usage limit, read from the
agents' `rate_limit_event`, during which no repository launches (decision 0076). A reading of the plan's usage that
falls before its window's reset, as when the owner uses a limit reset, ends the wait early, and the owner is told
once for the machine when a wait starts, with a click that opens Claude's usage settings (decision 0091). A ticket
that is away when its schedule comes due is released on the machine that builds it (`releaseThere`); the entry stays,
`DUE` in `swairm schedule`, until that machine has answered.
[ticketset.go](ticketset.go) finds unfinished tickets and their dependencies. Other ready work fills free lanes.
[work.go](work.go)'s `startOrder` is the one place that ranks what starts next.

### File ownership, checks and landing

[work.go](work.go) holds `start`, `save`, `done` and `review`.

- **Ownership.** A live ticket owns a file by its scope or by a lock taken at `save`. A ticket that changes six or
  more files in one directory locks the directory. [neverlocked.go](neverlocked.go)'s `neverLocked` is the one test
  of what is never locked, used by save, scope waits and overlap checks alike: files matching `shared` in
  `swairm.json`, files git ignores (`git check-ignore`) and tracked files that say they are generated
  (`linguist-generated`, or a marker in the first lines). A scope entry naming only such files claims nothing. Its
  answers are kept until the main checkout's index, `.gitignore` or `shared` change (decision 0062). A
  ticket's files give way to a ticket it waits on, by deps or a `wait landed:` (`holders`, decision 0046).
- **Checks.** `done` runs each acceptance command in a cut-down environment: `PATH`, `HOME` and the like, plus the
  repository's `env`. The same checks refused twice sends `STUCK` to the conductor.
  Each run that fails is kept on the ticket (`CheckFails`, the newest 12) with the end of each failed check's
  output, as a `checks failed` date linked to the run (`DateLink`) (decision 0056).
  [checklog.go](checklog.go) records every attempt under `runs/<id>/attempt-*/`: a manifest updated before and
  after each command and separate stdout/stderr logs. The transcript follows these while checks run, showing
  pending, running, passed, failed, interrupted and manual checks. Polls carry the latest 64 KB per check;
  `GET /api/agent/check-log` serves its full log. Earlier attempts survive retries (decision 0063).
- **Landing.** Under one lock the ticket is rebased and lands as `merge_strategy` says: squashed into one commit
  titled `<id>: <title>` with an `Agent-Task` trailer (default), its own commits, or a merge commit over them; the
  base is fast-forwarded. Each try reads the base once, as a commit, builds on it (`landingCommit`), refuses a
  commit that changes a path the ticket's own commits do not (`beyondOwn`), and moves the base only from that
  commit (`moveBase`); a base that moved meanwhile gets the landing built again (decision 0078). A conflict goes
  back to the builder with the files and the tickets that changed them on the base (`changedBy`), and is recorded
  on the ticket with its head ([conflict.go](conflict.go)): the next `done` compares the resolved patch with that
  one and refuses a resolution that lost the base's change, unless the ticket's `undoes` names the file
  (decision 0079).
- **Merge tickets.** [merge.go](merge.go) (decision 0097): a ticket of type `merge` with `merges`, a commit that
  left the base some time ago and went its own way (the line of a part that came home). `fileMerge` files it as
  `merge-N`, priority 1, on `agent_models.merger` (default `fable`) with high effort; its brief (`mergeBrief`) is
  what landed on each side since the fork and the files both changed. Its checks: no conflict marker is left, and
  the repository's `merge_check`. Its worktree starts with the merge begun (`beginMerge`), it owns no file, and it
  is never rebased: a base that moved is merged in (`ontoBase`). It lands as one commit with two parents, the base
  and the line, whatever `merge_strategy` says (`mergeLanding`). When git finds no conflict (`cleanMerge`) the
  supervisor runs `swairm done` as the job `land-<id>` in place of a builder (`landMerge`). That has one try: a
  merge that does not land by it goes back to ready and a builder takes it. `merged` then ends the part.

### Jobs and heavy slots

[job.go](job.go) runs a command detached, with its output in a log, so it outlives the agent's tool call.
`--heavy` takes one of the machine-wide slots (three unless the machine's `heavy_slots` says otherwise). Slots are
file locks, so a dead job frees its slot, and a free slot goes to the waiting repository that holds the fewest.
A repository that sets `heavy_own` has that many slots of its own, in a folder of their own, and its jobs take
those (`slotPool`, decision 0088); `heavyUse` lists one folder's holders, `heavyEverywhere` all of them.

- **Stopping.** `run --stop`, the board's Stop and Restart use `stopJobProcess` in `jobstop_*.go`. Unix captures
  descendants and their process groups before signalling, tracks process identities through reparenting, and
  kills survivors after two seconds. Windows uses `taskkill /T /F`. The job is marked ended after cleanup;
  Restart waits before starting a replacement. Daemon restarts keep their separate `stopPid` behavior.
- **Queueing.** A `run` that must queue for a slot returns at once with `QUEUED job:N` instead of blocking
  (decision 0045). One inside a check, the gate (both run through `runShell`, which sets `SWAIRM_CHECK`) or another
  job (`SWAIRM_JOB`) still waits for its result.
- **Run now.** The owner can start a waiting job at once without a slot (`run --now`, the board's Run now; decision
  0044). The waiting process, which has not started the command yet, is stopped, and the job is started again
  marked `now`, so it takes no slot. A waiting process started before a deploy needs nothing new for this.
- **Descriptions.** A job's description (`--desc`, set at its start or while it runs, from a terminal or the
  board) is markdown shown under it on the board's Jobs. The job's process keeps it when it saves its own state
  (`saveJob`, under the job's lock).

[load.go](load.go) holds the default slot count, `swairm jobs` and the one use of the machine's load:
`run --quiet` runs only on a quiet machine.

### Waiting

[wait.go](wait.go) blocks inside the binary until a condition holds or the deadline passes, then
prints one line. Live waits are recorded, so a ring of tickets waiting on each other is reported as a deadlock.
[hurry.go](hurry.go) uses them too: a building ticket that has held up a builder's wait, or a focused
ticket that has not started (through its deps or the files it holds), for `hurry_after` minutes is told once, never
in its builder's first 10 minutes (`minBuild`) and never while its builder is wrapping up for its context (decision
0069), in
the tone of the most pressing ticket it holds up (focused, or a plain `BLOCKING` nudge). `ticket new --follow-up` files the rest, focused while someone is held up, and `handOff` shows what it
left out on the held ticket's card and in `wait landed:`. With `--takes a3` the follow-up takes acceptance lines
from the builder's ticket, which keeps at least one and records the move (`takeChecks`, `moveChecks`; decision
0081).
[machine.go](machine.go) sets how long a wait lasts (9 minutes, or 55 for agents the daemon starts)
and keeps Claude Code's command timeouts long enough for it.

### Talking

[talk.go](talk.go) holds `msg`, `ask`, `answer` and `inbox`; [answerer.go](answerer.go) holds `confirm`,
`followup` and the answerer agent. Messages are numbered files with a read cursor for
each reader. A question to `human` notifies the owner. [notify.go](notify.go) tells the owner through Herald, or
through the repository's own `notify` command when it sets one; with neither, no notification is sent (decision 0037).

- **Where the owner is told.** Every question, message and alert for them passes through `tellNow`, on their
  machine, also for a project built elsewhere (`tellFrom`). Whatever notifier runs, or none, it first queues the
  event for the Remote Control session (`rcTell`, when `rc` is on), which hears of it only after `rc_after` minutes.
  An answer takes the event back (`rcWithdraw`, from `stopReply`). `asked`, ticket events, jobs and the usage limit
  (the session runs on the same plan) are not queued (decision 0094).
- **Answering.** A question is a notification the owner answers from, and so is every notification about an open
  question: the "Asked" one when an agent asks another, and the alert when a ticket waits too long for an answer
  (decision 0047).
- **Answerers.** The supervisor starts one answerer agent for each open question to the conductor, instead of a
  coordinator shift. It answers, waits in `wait settled:<n>`, answers a follow-up, and ends when the asker
  confirms, stops building or says nothing more for 15 minutes (decision 0049).
- **Threads.** Every ticket event, job and new wait is a notification in its ticket's thread, with the ticket's
  questions, messages and alerts, each event told once (decision 0038).
- **What is sent.** The repository's `notify_tags` is the boxes ticked in the board's Settings, or a profile naming
  a set of them: what a notification is about and the ticket priorities sent (decision 0041).
- **One question at a time.** One question notification is shown on the machine at a time, because Herald does not
  say which notification a click was for (decision 0040).
- **Clicks.** A click opens the board at what a notification is about: a ticket's sheet, a job in Jobs, a question
  ready to answer (decision 0042).

[hook.go](hook.go) is the hook the daemon gives its agents: after every tool call an agent's unread messages are
added to its context. A starting builder's card ([work.go](work.go)'s `card`) carries what [talk.go](talk.go)'s
`handover` finds: the messages sent to its ticket since the last save, and its questions still without an answer
(decision 0065). Of the gate's notices to everyone it keeps only the newest, and only when that one is RED
(`gateNow`, decision 0085): a ticket that starts is told of the base as it is now. Of what people and tickets sent
to everyone it keeps the last day's (`staleNews`, decision 0086); `fmtMsg` puts the date on a message that was not
sent today, and `cmdMsg` tells the sender of one to everyone how far it reaches.

### The gate and doctor

[gate.go](gate.go) runs the repository's full test command on the base, by itself when the repository's gate mode
says (daily at a set time, when the machine is quiet, after a number of landings, or never) and on request, and
files a priority-1 fix ticket when it turns red. The fix ticket takes the next free `fix-N`, as `ticket new` takes
the next free `t-N` (`addNumbered`: an imported plan may hold the number already). The ticket carries the gate
run that filed it (`gate_run`) and `gate.json` names that run (`fix_run`): only the ticket with the mark is the
fix, whatever its id or title, and a definition imported over it keeps the mark only if it has it. It also
refuses a ticket check that runs a command the gate runs. `doctor` checks the machine's setup and, inside a repository, what crashed or forgotten agents left behind;
`doctor --fix` returns stale claims to `ready` and cleans up finished worktrees.

[health.go](health.go) is the health check (decision 0059): a registry of plain Go checks, each `run(r)
[]Finding`, that report how a repository is set up for swairm and never edit it. A check in another file joins the
registry from an `init()` there. `doctor` runs them and prints their findings; the daemon's `healthLoop` runs them
for every registered repository a day after the last run and after each gate run, keeps them in `health.json` and
notifies the owner of new ones; so does a `doctor` run by an agent (`SWAIRM_AGENT` set, decision 0060), not the
owner's own. The board's state carries the findings
not ignored and when the checks ran (`health`, `health_ran`); `POST /api/health/ignore` and `/api/health/check` are
`doctor --ignore` and `doctor` for the owner (board.go).

[health_shared.go](health_shared.go) adds the checks of `shared`: a glob that matches no tracked file (said as not
needed when git ignores what it names), files with 3+ waits or conflicts in a week,
and files at least half of the last 20 landed tickets changed that no scope names. The hotspot check reads two
`events.log` lines: `WAITED <ticket> <file>` (`swairm wait free:` in wait.go) and `CONFLICTED <ticket> <files...>` (a
landing conflict in work.go).

[health_tickets.go](health_tickets.go) adds the ticket checks: deps that cannot land or form a cycle,
scope globs that match no tracked file, holds of 7+ days and reviews of 1+ day (a plain date in a hold reason defers
it), open tickets with overlapping unordered scopes, and older tickets whose check runs the gate command. They reuse
`shown`'s dep rules, `match`/`scopesOverlap` and `refuseGateChecks`.

[health_instructions.go](health_instructions.go) adds the check of the instruction files the agent command loads at
every start: over 16 KB together they are one finding, with about how many tokens every agent pays for them.

### The supervisor

[conduct.go](conduct.go) is the loop the daemon runs for each repository, with no model, each in a goroutine of
its own ([daemon.go](daemon.go)'s `daemonSup.run`), so one repository's slow pass never holds up another's
(decision 0083). It fills the builder lanes (three by default); a ticket's `worktree_reset` runs beside the pass
and its builder starts when the reset ends, counting towards the lanes meanwhile (`startReset`, `resetsEnded`). When they are full, a builder waiting on a ticket that has not landed lends its lane, and
the ticket it waits on starts beside them (decision 0048). It starts a reviewer when the review queue has work
(a ticket that waits for its part's merge, `waitsMerge`, is not work for one yet),
an answerer for each question to the conductor, and starts a coordinator shift only when there are messages or
other questions for the conductor, and never while a conductor
session of the owner's is active.

Each agent writes its stream to a log file, so it outlives a daemon restart and the next daemon adopts it. On
SIGTERM (a deploy) each supervisor finishes its pass and starts the builders whose reset still runs before the
daemon exits; a ticket whose start was cut off anyway (see
`starting/<id>`) counts as never heard from and is started again in the next free lane, with the messages its
lost card had marked read unread again (`markStart`, decision 0087). The loop reads each log as
it grows: below the agent's limit it sends `TOKENS` at every `max_context` (be token efficient; a builder: file
follow-ups), at the limit (`max_context`, or its ticket's own, grown by hand-overs: [limits.go](limits.go)) it
sends `WRAP UP`, at `stop_context` (1.4 times that) it stops the agent. Unfinished
work goes back with a back-off, and on hold after `max_tries` (four). A ticket whose builder ended after `WRAP UP`
was handed over: no back-off, it keeps its files and starts first until its next builder starts (`handedOver` in
[work.go](work.go), decision 0070). A ticket whose builder ended in, or just after, a `swairm wait` that had not
ended keeps what it waited on (`awaits`): no try is counted, and it starts once that holds (`awaitsOn` in
[wait.go](wait.go), decision 0077).

[stuck.go](stuck.go) is the watcher for stuck work: three plain rules on building tickets every 30
seconds, and a short investigator agent only for a ticket that trips one.

[task.go](task.go) holds the fixed first message of an answerer and an investigator, and `swairm task`, which prints
the task the daemon wrote to `agents/<name>.task` when it started the agent: their start is the same every time, so
it is read from the prompt cache.

[instructions.go](instructions.go) gives a builder its instruction files where builders can share them: the user's
`CLAUDE.md` and the one at the worktree's root go at the end of its system prompt (`builderInstructions`, called by
`launch`), and its settings tell Claude Code to leave both out (`claudeMdExcludes`, written by `hookSettings`). A
file that is empty, over 64 KB or pulls in another with `@path` is left for Claude Code to load as before.

### The daemon and the install

[daemon.go](daemon.go) is the machine daemon: a launchd agent on macOS, a detached process on Linux.
Any swairm command starts it, and restarts it when the binary is newer. Whoever's command that is, often an
agent's, the daemon keeps no agent's identity and no directory inside a registered repository on its PATH
(berth.go) registers the board with berth once it is bound (the `board_name` setting; a pure `boardName` and `berthArgs` decide whether and what, `registerBoard` runs it on its own goroutine with a timeout). [install.go](install.go) is
`swairm install`: it writes the Claude Code skill from [skill.md](skill.md), with the JSON schema of a ticket import file
([tickets.schema.json](tickets.schema.json)) beside it, and registers the daemon.
The macOS package runs it for the logged-in user ([postinstall](../../packaging/scripts/postinstall)).

### The board

[board.go](board.go) serves one local web page, [board.html](board.html), for every
registered repository, on port 8770 by default. [allrepos.go](allrepos.go) is its All projects view. A card opens
its ticket in a side sheet; its editor posts to `POST /api/ticket/edit`, where `boardEdit` runs `ticket set` as the
owner and refuses what a started ticket's builder works from (decision 0035).
[boardrc.go](boardrc.go) is Remote Control on the board, the header's Phone control: `GET /api/rc` gives the server's
phase, link, reason and sessions, `POST /api/rc` is `swairm rc on|off` without a terminal, or a retry, and every
board state carries the little of it the header shows, this machine's own even for a project built elsewhere; the popover
lists the paired machines' under it (rcpeer.go). A paired machine may read it, never change it, nor set the `rc` settings (settings.go).
[transcript.go](transcript.go) reads an agent's transcript from Claude Code's session file; `GET /api/agent/image`
serves an image of a tool result from it, by the call's id, and only as PNG, JPEG, GIF or WebP.
[summary.go](summary.go) writes a one-line description of each ticket in the Build view with the
Mac's on-device model, through a small helper ([summarize.swift](summarize.swift)). It also describes each feature
with no description of its own, from its name and its tickets' titles, into the epic's record (`brief_by: "ai"`),
and writes it again when those change.
[usage.go](usage.go) samples the machine's CPU, memory and network every 15 seconds in the daemon, with each
repository's share and every repository's together, for the header's machine pill (`GET /api/usage`).
[hoststat.go](hoststat.go) measures them as Activity Monitor does: a process's CPU from its CPU time since an
earlier snapshot, and on macOS each process's footprint and the machine's CPU from one `top` that runs for the
daemon's life (decision 0036). [netsample.go](netsample.go) adds each process's network rate on macOS from two
`nettop` reports in a row (decision 0053), and its count so far, which `netTotal` keeps in a tally per card
(an agent, a job, a running command) so the cards show a total (decision 0055). Every view shares one snapshot
(`machineProcs`). [detach.go](detach.go) adds to a job the runs it detached from itself (setsid, then its
starter exits): a job's command runs with `SWAIRM_JOB_PID`, and an orphan whose environment carries it counts with
that job wherever a job is added up; each orphan's environment is read once while it runs. A share is
the repository's live agents, what they started and its running jobs, then every other process whose working
directory is inside the repository's folder, with what that started (read with one `lsof` call on macOS, from
`/proc` on Linux): a process whose parent has ended is under no agent or job. It also keeps what makes up each
share in the latest sample (one row per agent, job or program, each process counted once, an agent's detached
jobs in its row); the last ten minutes
are kept in memory only.
[quota.go](quota.go) reads how much of the Claude plan's weekly limit is used every 10 minutes (every minute while
the account waits for its usage limit), with Claude Code's own login (never refreshed here), for the same pill
(decision 0034). It keeps each reading as the account's latest, to see the usage fall early (schedule.go,
decision 0091), and has the token log written after a reading, at most every 10 minutes.
[status.go](status.go) is the same picture as one screen in the terminal.
[activity.go](activity.go) is the activity log: a row in `activity.csv` for each agent run, job, slot wait, wait,
check, ticket state, question, gate run, reset and event, written where each ends, and `swairm activity`, which
prints it for one repository or all (decision 0057).
[tokenlog.go](tokenlog.go) is the token log: at each reading of the plan's usage a row in `tokens.csv` for each
running agent, with the plan's numbers, the tickets building, the run so far and its ticket, a last row as a run
ends (the supervisor's `reap`), and `swairm tokens`, which prints it for one repository or all (decision 0064).

### MCP

[mcp.go](mcp.go) is a small MCP server (streamable HTTP, a JSON reply per POST, no sessions) the daemon serves on
its own port, two above the board's (`listenMCP`, `mcpPortFor`). `serveMCP` answers only the token `swairm mcp`
wrote to the machine's home (`mcp-token`), from the path or a Bearer header; `mcpCall` handles `initialize`,
`ping`, `tools/list` and `tools/call`; `mcpRun` runs one allowed command (`mcpCommands`) with the swairm binary in
the project's main checkout as "human" (no agent's variables), with the call's `input` as its stdin and a time limit (decision 0072);
of `run` it takes only `run --now NAME` and `run --stop NAME` on a job the project has (`mcpRunAllowed`, decision 0075).
`mcpImage` lists a project's newest images (`mcpImageList`: by `query` words and `dir`, paged by `limit` and
`offset`, a hidden copy's same picture folded into the checkout's by `mcpImageCopyOf`) or returns one as image
content: image files only, inside the project and under `mcpImageMax` (decisions 0073, 0074). `mcpRepo` finds a call's project.

[mcpstdio.go](mcpstdio.go) serves the same tools to a session on this machine: `swairm mcp --stdio` reads one
JSON-RPC message a line, runs each request through `mcpCall` on its own goroutine and writes the replies to stdout
under one lock, until stdin closes (decision 0093). `mcpVia` tells `mcpCall` the transport: only over stdio is there
`swairm_confirm` (`mcpConfirm`: `config key=value` and `rc off`), marked so that the client asks the owner first.
`dropCaches` makes each `projects` there read afresh, since no daemon keeps that process's state current.

**Deploying a change to it.** The HTTP server is the daemon, so a change ships as any other: `make deploy` from the
landed base, whose `doctor --fix` restarts the daemon on the new binary. The address stays: the port follows
`board_port` and the token file is kept, so never run `swairm mcp --new` or `off` for a deploy. Agents and jobs run
in sessions of their own and the next daemon adopts them, so the restart stops none. A client sees the new tools
at its next `tools/list` (no sessions). Check it: `daemon.json` in the machine's home names the new version, and a
`tools/call` of the changed tool answers the new way. A stdio server is its client's: it stays on the version it
started with until the client starts it again, though the commands it runs are the installed binary's.

### Remote Control

One `claude remote-control` server per machine lets the owner command swairm from claude.ai or the Claude app
(decision 0094). `rc` is on unless the owner turned it off, and off by default in a `SWAIRM_HOME` of its own
(`rcDefault`, decision 0096), so the daemon starts the server by itself.

- [rc.go](rc.go) is `swairm rc`: `rcStatus` is each phase's line, `rcTurnOn` checks Claude Code and its login
  (`rcReady`), sets `rc` and waits for the server, and `rcAnswer` runs it once in the owner's terminal for Claude
  Code's two first questions. `rcLoop` is the daemon's part: each second one `tick` of the server, under
  `start.lock`, which `rcAnswer` holds to keep the daemon off. `rcTellOwner` sends the machine's one notification
  about it: for the two questions a click opens a terminal that runs `swairm rc on` (`rcAskFile`), and where `rc`
  is on only by default nothing else it needs is told (`rcTells`). `rcUninstall` stops it and removes its folders. The development binary runs one only with a
  `SWAIRM_HOME` of its own (`rcServes`).
- [rcserver.go](rcserver.go) is that server: `tick` starts it, adopts the one a previous daemon left, interrupts it
  when `rc` is off, and restarts it for new settings or a new swairm while no session is in use (`outdated`; a
  session that says it is busy counts for 30 minutes after its last word). It follows the login Claude Code works
  under (decision 0098): `moved` restarts it at once when another one is signed in than it was started under, and
  `relogged` has one that waits or needs the owner tried again then. `rcReason` sorts
  the end of its log into what only the owner can put right (told once); anything else is tried again, later each
  time. `keepAwake` runs `caffeinate` beside it (`rc_awake`).
- [rcstate.go](rcstate.go) holds the paths and records the others share, changed under locks: the server
  (`rcState`) and its sessions (`rcSession`).
- [rcfiles.go](rcfiles.go) writes what a session loads: `rc/.mcp.json` (`swairm mcp --stdio`), `rc/CLAUDE.md`
  ([rc.md](rc.md)) and, in `rc-state/`, `settings-<hash>.json`, what it may do, must ask and cannot do; a changed
  setting is a new file, as Claude Code starts no more sessions once the file in use has changed.
- [rcwake.go](rcwake.go) tells the owner's phone. `rcTell` queues what waits for the owner in `rc-state/events/`. The
  sessions' hooks are `swairm _rc` (`cmdRCHook`): `start`, `busy`, `idle` and `end` keep a session's record (`end`
  removes it, which ends its watcher), and `wake` is the watcher. One watcher speaks for the machine (`wake.lock`):
  its exit code 2 wakes the session with what has waited `rc_after` minutes. `Run` starts no daemon and prints
  nothing before a hook, as any other 2 would block the owner's prompt.
- [rcpeer.go](rcpeer.go) is Remote Control with more than one machine. Each runs its own server, and none can turn
  another's on (`setConfig` refuses a command another machine sent, `POST /api/rc` a paired machine). `rcMachines`
  asks every paired machine for its `GET /api/rc` at once, 3 seconds at most: `swairm rc` lists the answers, and the
  board shows the daemon's last look (`rcLookAtPeers`). On the machine that builds a project for another one,
  `rcOutboxes` queues what that machine has not fetched after `rc_after` minutes as an event for the session here,
  once; the notification stays in the outbox. `servePull` marks what it hands over (`rcFetched`, in `outbox/rc`):
  that is never told here, and what the session here already told goes along as `Phoned`, which the other machine
  shows without telling its own session.

### Other machines

[peer.go](peer.go) is what one machine knows of another (decision 0090): its own key and self-signed certificate
(`machineIdentity`), the machines it is paired with, pairing by a code (`cmdPair`, `servePair`: a proof over both
certificates under a key stretched from the code), finding a machine with a UDP broadcast (`findMachines`,
`answerFinds`), the client that talks only to the certificate it was paired with (`peerHTTP`, `Peer.reach`), and
the listener the daemon opens once its machine is pairing or paired, four ports above the board's (`peerLoop`,
`peerHandler`: only `/pair` answers a machine that is not paired). `swairm machines` lists them.

[send.go](send.go) moves a project (`swairm send`). `pack` stops the project's agents and the jobs they
started (`stopWork`; the owner's own jobs in the checkout run on),
commits what its builders had not saved, and writes the state that moves (`moveDirs`, `moveFiles`) with a git
bundle of the commits the receiver lacks. `stageMove` unpacks it beside the receiver's live state and moves its
base forward. `release` marks the sender's checkout away, and `promoteMove` puts the staged state in place and
turns the agents on; the newest tag the base is built on comes along in the pack's description (`newestTag`,
`takeTag`). A move not released in 15 minutes is given up, and `settleIncoming` finishes or drops a
staged project whose move was cut off, as its sender says.

[away.go](away.go) is a project that is built on another machine. `awayRoute`, called by `Run`, sends the
swarm's commands there (`forward`, `serveRun`) and keeps a checkout's own here (`send`, a job and the wait for
it). `conductFlag` is off for a project that is away or on its way, so nothing starts here. `cachedBoard` takes
the board's state of it from that machine (`awayBoard`), and `awayProxy`, around the board's API, passes every
other request about it on. `followAway`, the daemon's pass every 15 seconds, looks at each paired machine
(`boardMachines` is what the header shows of them) and its Remote Control (rcpeer.go), brings each away checkout's base in step (`followBase`: a
fast-forward, a push, or a rebase and then a push) and tells the owner what the project's agents kept for them:
`outbox` on the machine that builds it as a guest, `tellFrom` here, and `answerOwner` takes an answer back. What is
not fetched in time is told to the building machine's own Remote Control session (`rcOutboxes`).

[init.go](init.go) is a project's `init` (decision 0092), the command in its `swairm.json` that sets a machine up
with everything it needs. `sendTo` refuses a project without one. `promoteMove` calls `arrived`, which marks the
init as due and starts it: `swairm init` (`cmdInit`) runs it as a job named `init` in the main checkout, waits
for it and records how it ended (`settleInit`, in `init.json`). While it is due the supervisor starts no agent
(`initWaits`, in `tick`). A run that failed tells the owner the end of what it printed, once; `status` and the
board show it (`initShown`). The daemon's pass records a run whose own process went away (`settleInits`).
What swairm itself needs on that machine travels with the project: when its git knows no author, `promoteMove`
sets the one the sender commits as, for that repository alone (`takeAuthor`), and warns when there is none.

A part of a project (decision 0097) is some of its tickets, built on a paired machine on a line of their own while
the rest is built here, and merged back by a merge ticket.

- [part.go](part.go) is the record of the parts: `partMark` in `parts.json` (the machine, its tickets, the base's
  commit the line left at, its block of numbers, and its state `sending`, `out` or `home`), and `partSet`, the
  tickets that some terms pick with the unfinished ones they wait for. A machine builds one part of a project at a
  time, until that part's merge has landed.
- [partsend.go](partsend.go) sends one (`sendPart`) in the four steps of a move: pack, stage, release, start.
  `mayPart` says why not, before anything is touched. Only the part's own builders are stopped (`stopPart`). A send
  that stops before release is given up and each ticket gets its state back (`givePartUp`, `settleParts`). Ids and
  numbers made on the other machine come from the part's block, so each means one thing on both.
- [partfollow.go](partfollow.go) follows it while it is out: every 15 seconds `followParts` asks that machine how
  the tickets are (`partPull` is its answer), takes its line's commits and tells the owner what its agents need.
  `partRoute` runs there a command that names one of its tickets or questions: `ticket show` and `set`, `msg`,
  `review`, `answer`, `confirm`, `followup`. `partLine` is `PART` in `status`.
- [parthome.go](parthome.go) brings it home (`bringHome`), when two passes in a row found nothing there that can go
  on, or by `swairm send here [<machine>]`. The other machine packs the part (`packHome`), writes that it ended and
  clears it away; here `partBack` puts it in place and files the merge ticket, and each unfinished ticket waits
  for that merge. An id made by hand on both machines comes home as `<id>-<machine>`. `partMerged` lands the
  tickets that landed there once the merge has. `partLost` is `--lost`: home goes on with what it had fetched, for
  a machine that is gone for good. A return cut off is finished by either daemon (`settleIncoming`, `settleEnded`).
- [spread.go](spread.go) sends by itself, for a repository that sets `spread`. `spreadNow` chooses and changes
  nothing: the first machine by name that is paired, answers and has no part, and the feature with the most
  tickets that are not started, that nobody waits for right now, that are not in the
  focus and that wait for nothing unfinished outside it, at least `spread_min`. The supervisor asks on every pass, before it fills the lanes, and sends in a
  goroutine of its own; until that ends `fill` starts none of the tickets it takes (`leaving`). A refusal is kept in `spread.json`, shown by
  `status` (`SPREAD to <machine> waits`), and tried again after ten minutes.
- [boardpart.go](boardpart.go) is the board's side: each away ticket with its state there, the agents there as
  `name@machine`, how the part stands (`partView`), and `servePart`, which has a request about one of them
  answered by that machine. `POST /api/machine/home` is the header's Bring home.

### Settings

[config.go](config.go) reads a repository's optional `swairm.json` and the machine's `config.json` (in the machine
home: `heavy_slots`, `board_port`, `board_name`, `machine_name`, and Remote Control's `rc`, `rc_after` and `rc_awake`, which no agent can set), holds `swairm help config`, which explains every key, and `swairm config`,
which lists the values in effect and writes `key=value` to the right file after checking its type. Its keys are
listed in `configHelp`'s order and found by reflection over `Config` and `MachineConfig`, so a new field needs
only its help line (a test checks). Building on two machines has three: `spread` (each machine with its builder lanes there),
`spread_min` (5) and `merge_check`; the merge's model is `agent_models.merger`. The daemon rereads `swairm.json` when it changes (`freshConfig`).
[settings.go](settings.go) is the board's Settings window (the header's cog): `GET /api/config` gives each setting
with its help (from `configHelp`), a type found by reflection, the value in effect and the value as written;
`POST /api/config` runs `setConfig` with the `key=value` pairs that changed, so the same checks hold, then reopens
the board's cached repository so it reads the new values. Under All projects it holds the machine's settings only.

### The store

[store.go](store.go) finds the repository and its state directory, writes each record as a whole
file (a temporary file, then a rename), and keeps the machine's registry of repositories. [jsoncache.go](jsoncache.go)
is `readJSON`: it keeps each record's decoded value and decodes the file again only when its size or time
changes, so the daemon's many reads of whole directories cost a stat per file; every caller gets its own deep copy. [git.go](git.go) runs
git for every part, with no editor and no terminal prompt.
[lock_unix.go](lock_unix.go) and [lock_windows.go](lock_windows.go) are the file locks.

## What is on disk

One repository's swarm is under `<git common dir>/swarm/`. Every worktree shares it, and git never sees it.

| Path | Holds |
| --- | --- |
| `tickets/<id>.json` | the ticket: state, log of notes, check results, attempts, cost |
| `epics/` | the names of the features tickets belong to |
| `locks/`, `files.lock` | who owns which file or directory |
| `msgs/`, `questions/`, `seen/` | numbered messages and questions, and a read cursor for each reader |
| `alive/<id>` | when a ticket's agent was last heard from |
| `starting/<id>` | the pid of the process starting a ticket, from claim until its builder runs |
| `jobs/`, `runs/<id>/` | detached jobs with their logs and exit codes; each check's output |
| `waits/` | live waits, for deadlock detection |
| `agents/` | each agent the daemon started: role, model, ticket, context size, tokens, turns, cost, stream log |
| `gate.json`, `gate.log` | the base's health, a gate mode picked on the board, and the last gate run |
| `health.json` | the health checks' last run, its findings with when each was first seen, and the ignored ids |
| `stuck.json` | what the stuck-work watcher has already looked at |
| `hurried.json` | which building tickets were told to hurry, for which waiter and start |
| `focus.json` | the owner's focus: the filter terms whose tickets start first, and since when |
| `schedule.json` | schedules: the tickets each put on hold and the event that releases them (`schedule.go`) |
| `events.log` | one line per event; the board shows it |
| `activity.csv` | one row per thing that took time, with its start, end and length (`swairm activity`) |
| `tokens.csv` | one row per running agent at each reading of the plan's usage, and one as a run ends (`swairm tokens`) |
| `windows.json` | each model's context window, as the agent command last reported it at the end of a run |
| `conduct.on`, `conduct.off` | whether the daemon runs agents for this repository |
| `away.json`, `away-sync.json` | the machine that builds this project in place of this one, and how far this checkout has followed it |
| `guest.json`, `outbox/` | the machine this project, or a part of it with its block, is built here for, and the notifications kept for it (`outbox/rc`: how far they were fetched, and told to the session here) |
| `moving.json`, `incoming/` | a move to another machine in progress, and a project staged here that is not live yet |
| `init.json` | how the project's `init` stands on this machine: due since it arrived, passed, or why it failed |
| `parts.json`, `parts.lock` | the parts of this project that other machines build, and the lock for changing them |
| `parts/` | for each such machine, the agents that run there as last seen (`<machine>-agents.json`), and the lock held while its part is brought home (`<machine>.lock`) |
| `part-ended.json` | on the machine that built a part: that it ended, until what is left of it there is cleared |
| `spread.json` | the last send by itself that each machine refused, with why and when |
| `land.lock`, `seq/` | the one-at-a-time landing lock; counters for ids (`seq/blocks`: how many blocks of 10,000 numbers were given to parts) |

A part's line is fetched to the git ref `refs/swairm/part/<machine>`, dropped once its merge has landed.

Each ticket's worktree is `<repo>/.worktrees/<id>` on the branch `swarm/<id>`. It is kept when a builder stops,
so the next one resumes. Once the ticket lands, a clean worktree becomes a spare, `.worktrees/_spare-<id>`, up to
one per lane, and the next ticket takes it (`spare.go`, decision 0052). `retireWorktree` waits, for every caller,
while a job whose folder is inside the worktree or a live agent on the ticket still runs. The machine's part is in `~/.swarm/`: the registry of repositories, the heavy-slot
locks, the daemon's record and log, `usage-limit.json`, when each Claude account's usage limit resets, and `machines/`: this
machine's key and certificate, the machines it is paired with, a pairing in progress and the moves staged here.
Remote Control has two folders there, both open to their owner alone: `rc/`, which its sessions work in, and
`rc-state/`, which they cannot read: the server's record and log (`state.json`, `server.log`), its settings files,
`sessions/` and `events/`.

## Tests

The tests in this folder drive real git repositories in temporary directories. One more test,
[nonames_test.go](../../cmd/swairm/nonames_test.go), fails on any tracked file that names a registered repository or a
path on this machine. A repository whose folder is called by a word the last release already uses (`build`) is
looked for by its path only (decision 0089). Timing checks only warn.

## Building and shipping

The [Makefile](../../Makefile) has every command:

- `make check` runs gofmt, vet, the tests, and Linux and Windows cross-builds.
- `make build` builds the development binary, which has its own daemon label and never replaces the installed one.
- `make deploy` builds and signs the installed binary; the next swairm command restarts the daemon on it.
- `make pkg` builds the macOS installer, and `make release` builds every release asset.

Pushing a `v*` tag runs `make release` in GitHub Actions and publishes the release
([release.yml](../../.github/workflows/release.yml)). The website is [site/](../../site/index.html): a home page,
a page per feature area in `site/features/`, and one stylesheet and script in `site/assets/`, all plain HTML,
published by [pages.yml](../../.github/workflows/pages.yml). [ci.yml](../../.github/workflows/ci.yml) runs the
checks on every push to the base branch and on pull requests.
