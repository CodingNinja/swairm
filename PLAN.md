---
type: specification
status: current
---

# Swairm: the plan (simplified 2026-11-29)

One small Go binary that lets a large team of agents build one repository together without colliding, while
spending as few tokens as possible on coordination. It replaces the bash/Python kit in `~/.claude/skills/swairm`
once it is working in real projects. The old plan (8 milestones, 83 tickets, 22 decisions, a service, installers,
signing, a website, a conformance suite against the kit) was dropped.

This file is the whole scope: what swairm does. Why each choice was made is in [decisions/](decisions/README.md),
how the code is laid out is in [internal/app/ARCHITECTURE.md](internal/app/ARCHITECTURE.md), and what is not in yet is in
[IDEAS.md](IDEAS.md).

## What the past sessions showed (3,135 transcripts, 13-28 Nov 2026)

Used heavily (calls): `job` 8,040 · `ticket` 6,759 (show 2,007, new 521, list 334, wait 270) · `role` 3,393 ·
`task-start` 3,350 · `checkpoint` 2,304 · `slot` 1,600 · `task-land` 1,524 · `review` 1,321 · `answer` 1,230 ·
`task-submit` 1,215 · `oncall` 1,194 · `task-verdict`/`task-verify` ~1,000 each · `tell` 811 · `status` 652 ·
`ask` 534. Rarely or never: `screen`, `quiet`, `deps-link`, `warnings`, `stubs`, `backup`, `clean-caches`,
`reap`, `workflow`, `peek`, `steward-digest`, `config`, `doctor`, `checkin`.

Where the tokens went:
- Role cards averaged 7.3 KB and were read 3,393 times (15 MB of output, the largest single cost). `task-start`
  printed 7.7 KB per call.
- Waiting: subagents ran `sleep` 3,864 times, plus 8,040 `job` calls; `job` had the most errors (253), mostly
  usage mistakes. Waiting must be one obvious blocking command with a deadline.
- Process roles were mostly coordination: lead dev, git, PM, QA, senior and architect agents spent 55-81 % of
  their tool calls on swairm itself. 548 lead-dev agents were spawned to check tickets; most tickets could have
  landed on their own checks.

What the owner kept asking for:
- "this was meant to be a simple tool to help agents communicate" · "can we hack something smaller rather than
  build a whole project" · "it's a bit out of control now".
- A board that costs no tokens: on-disk data, Jira-like, grouped by milestone, completed work hidden after a while.
- Questions answered without the owner, and the owner notified when only they can answer ("are you watching its
  questions?", "no senior on call").
- "Can I close you now without losing anything?" (asked in most sessions): all state on disk, any session can
  take over.
- Short polling cycles are "insane token waste"; agents with huge contexts should hand over; minimal tests during
  build; timing checks only warn.
- Global, not installed into each repo; `--help` per tool instead of teaching every tool up front.

## The product

**One binary, one machine daemon, nothing to run by hand.** Install the `.pkg` (`make pkg`): it puts `swairm` in
/usr/local/bin and, for the logged-in user, writes the Claude Code skill (`~/.claude/skills/swairm/SKILL.md`)
and registers a launchd agent running `swairm daemon`. The daemon serves the board for every repository on the
machine and supervises agents for each one; any swairm command starts it if it is not running and restarts it
when the binary is newer. Creating tickets in a repository turns its agents on (`conduct off` or
`"conduct": false` says no). So the owner tells any session "plan this", the agent writes tickets, and they get
built. macOS first, Linux runs the daemon as a detached process, Windows compiles untested. Go standard
library only. State is plain JSON files under `<git common dir>/swarm/`, shared by
every worktree, never committed, so it never conflicts or dirties the main checkout.

**Tickets** (`tickets/<id>.json`: `id, title, milestone, epic, priority, deps,
scope, accept[{text, run}], brief, review, model, effort_level, effort, weight, max_context, undoes`). `model` and
`effort_level` (`low` to `max`) are what its agent runs with, passed to the agent command as `--model` and, for
Claude Code, `--effort` ([decision 0082](decisions/0082-a-ticket-sets-its-agents-effort-level.md)). `effort` (how long it should take: `20m`, `2h`) and
`weight` (its load on the machine: `light`, `medium`, `heavy`) are the planner's optional guesses; nothing schedules
by them yet ([decision 0058](decisions/0058-a-ticket-carries-a-guess-at-its-effort-and-weight.md)). `max_context` is a ticket's own
context limit (`300k`), for one that must hold more at once than the repository's, such as a review of a whole group
([decision 0068](decisions/0068-a-ticket-can-have-its-own-context-limit.md)). Stored in the state dir; `ticket import` reads swairm's own ticket files
or directories (`-` for stdin), `ticket export` writes them back out for backup or commit, and `ticket schema` prints the JSON schema of a ticket
file, which `ticket new --help` and `ticket import --help` point to with their own usage. States: `ready` (deps landed), `building`,
`review`, `landed`, `hold`, `cancelled`, and `away` for one that a paired machine builds as part of the project (below). A ticket is a document: those keys are the ones swairm reads, and any other
key is the ticket's own (`ticket set <id> size=120`, `ticket new --design "..."`, or in an imported file). It is kept
as written, shown by `ticket show` and on the opened card, named on the builder's card, and removed with `key=`. An
epic (a feature, `epics/<id>.json`) keeps its own keys the same way; it is made with `epic new` and a description
before a ticket can name it ([decision 0028](decisions/0028-a-feature-is-made-with-a-description.md)); one with
none gets it from the on-device model ([decision 0029](decisions/0029-a-feature-without-a-description-gets-one-from-the-on-device-model.md)). `import --replace` replaces a ticket's definition and keeps everything that has
happened to it (state, results, cost, the owner's watch setting). Each ticket keeps its `dates`: what happened to it
and when (created, modified, started, review, bounced, landed, hold, released, reopened, cancelled, updated,
messaged, asked, answered, stopped, resumed, stuck, investigated, focus), with a note where there is one and who did
it (an agent by name, the owner, or swairm). What swairm does without changing the ticket's file is dated too: an
agent stopped for its context, a takeover of a quiet ticket, the stuck-work watcher, a focus. The board shows them
as a timeline of dots on each card and Build tile.

**Focus** (the owner's, from their own session or the board). `focus epic:<e> label:<l> type:<t> area:<a>
milestone:<m> id:<ticket>` picks tickets the way the board's filters do. The tickets it matches, and the unlanded
tickets they wait for, start before any other ready ticket. Other work fills a lane only when none of them is ready.
Each `focus` adds a group to what is focused, and a ticket any group picks goes first; each group ends by itself once
its tickets have landed, `focus off <terms>` ends one sooner and `focus off` ends them all
([decision 0030](decisions/0030-focus-adds-a-group.md)). Tickets start in this order: a red base's fix, a merge ticket (below), a ticket someone waits
on and its deps, the focus and its deps, the rest. When every lane is busy, a builder waiting on a ticket that has not landed lends its lane, and the ticket it waits on starts beside the full
lanes ([decision 0048](decisions/0048-a-waiting-builder-lends-its-lane-to-the-ticket-it-waits-on.md)). Fixes, awaited and focused work
goes head of the longest chain first, the rest by priority
([decision 0033](decisions/0033-the-order-tickets-start-in.md)).

`ticket search <words>` lists the tickets about some words, in any state, best first: an agent runs it before it
writes a ticket, so no work is planned twice, and to see what exists on a subject. It ranks, it does not filter: a
ticket with only some of the words counts. A word finds its other forms (tickets, landed) and, from four letters
on, a longer word it begins; it is worth more the fewer tickets hold it and counts for more in the title than in
the brief, the checks, the scope or the log. Listed are the tickets whose words are worth at least half of the best
ticket's and a quarter of the whole query, ten unless `--limit N`, each found outside its title with the text
around the word.

**The builder loop is four commands:**

| Command | Does |
| --- | --- |
| `swairm start <id>` / `--next` | claim (refused while another live builder holds it), create or resume the worktree and branch, print a short card |
| `swairm save "note"` | commit, take file locks, append the note to the ticket's log, rebase onto the base when clean |
| `swairm done` | run every `accept` command, then land under one lock: rebase, then `merge_strategy` (squash by default, rebase or merge), fast-forward the base. After a reported conflict it first refuses a resolution that lost the base's change (`--undoes <file>` when that is meant). A check without a `run` (or `review: true`) sends it to `review` instead |
| `swairm review <id> [accept \| bounce "why"]` | the reviewer's packet (diff stat, checks, results) and verdict |

**Talking:** `msg <to> "text"` (to = ticket, role, `all`, `human`) · `ask <to> "q" [--default "x"]` ·
`answer <n> "text"` · `confirm <n>` · `followup <n> "text"` · `inbox`. Every command prints up to five unread lines for whoever is running it at the top
of its output; a daemon agent gets its messages through its hook after each tool call instead, where no pipe cuts
them off. A starting builder's card carries what was sent to its ticket since the last save, and its questions
still without an answer. A message to `all` is news: a ticket that starts is shown the last day's, never an older one, and a
rule for every later builder goes in `brief_common`, which `msg all` says when it sends
([decision 0086](decisions/0086-a-message-to-everyone-reaches-tickets-that-start-within-a-day.md)); a message not sent today shows its date
([decision 0065](decisions/0065-the-next-builder-is-handed-what-was-sent-since-the-last-save.md)). A question to `human` notifies the owner through Herald, who can answer it from the notification
(a reply, Yes or No, or the asker's default), and, with a default, never blocks. Every ticket event, job start and
end and new wait is a notification in its ticket's thread, routine ones silent
([decision 0037](decisions/0037-notifications-go-through-herald-and-a-question-is-answered-from-one.md)). A
ticket's questions, messages and alerts are in its thread too, each told once
([decision 0038](decisions/0038-a-ticket-is-one-notification-thread-each-event-told-once.md)). The "Asked"
notification, when an agent asks another, and the alert when a ticket waits too long for an answer are answered
from too
([decision 0047](decisions/0047-every-notification-about-an-open-question-is-answered-from.md)). The owner picks
a profile (quiet, standard, verbose) or ticks the notifications they want, by kind and ticket priority, in the
board's Settings (`notify_tags`); by default
questions, messages, alerts and what needs a look
([decision 0041](decisions/0041-notifications-are-picked-with-boxes-to-tick.md)).

**Waiting and long commands:** `wait [--for MIN] <cond>...` blocks inside the binary (no tokens) until one of
`landed:<id>`, `ticket:<id>`, `answer:<n>` (`answer` alone: the caller's latest question; a question that does
not exist is refused), `msg`, `question:<role>`, `job:<name>`, `ready` happens, or the deadline
(default 9 minutes, under the tool timeout) passes, then prints one line. A ticket anyone waits on (`landed:`,
`ticket:`, a `free:` file's holder, a `job:`'s ticket), the owner's own session included, starts first with the deps
it waits for (only a red base's fix goes before it), its checks go first for a heavy slot, and the
board marks it focused. `run [--heavy] [--name N] -- cmd` runs a command with its output to a log, prints the tail and exit code; past the deadline it leaves the command
running and says `RUNNING job:N`. `--heavy` takes one of a few machine-wide slots so ten builds do not thrash the
machine. A repository's `heavy_alone` words name commands that work on data outside their worktree: jobs and
checks whose command has the same word are heavy and run one at a time there, the later one waiting for the first.
A server (a job whose name `stuck.servers` matches) is left out: it runs for hours beside the jobs on the same data.
A wait asked again after its deadline keeps the time it first began. A ticket being built that has held another up
for `hurry_after` minutes (default 2), and has been building for 10, is told once: a builder waited on it, itself or through a ticket that needs
it, or a ticket that has not started needs it landed or wants files it holds. The tone follows the most pressing
ticket held up: `HURRY focused` (any waiting builder too: write the core change, stop extra tests and heavy builds) or
`BLOCKING` (only plain tickets wait: work fast, file non-critical parts), once per start. A builder already told to
`WRAP UP` is told neither; the builder that takes over is
([decision 0069](decisions/0069-a-builder-told-to-wrap-up-is-not-hurried.md)). Each asks for what was left
out in the done summary and the rest filed with `ticket new --follow-up` (`--takes a3` moves acceptance line a3 to it, which must pass
there; the ticket keeps at least one line, [decision 0081](decisions/0081-a-builder-may-move-an-acceptance-line-to-its-follow-up.md)). The follow-up waits for it, joins its
feature and, while it holds up focused work or a waiting builder, goes into the focus as `id:<new>`. The held ticket's start card and a waiting builder's `wait
landed:` show that summary and the follow-ups as `HANDOFF`
([decisions 0043](decisions/0043-a-ticket-that-holds-up-a-builder-is-told-to-land-what-it-has.md),
[0050](decisions/0050-a-ticket-held-back-hurries-what-holds-it.md)).

**Seeing it:** `status` (one screen: counts, who is building what and how long since they were heard from, open
questions, base red or green, stale claims) · `board` (one web page for every repo on the machine, milestone
swimlanes, landed work hidden after 3 h, the owner answers questions there; a Plan/Build switch, Build showing only
the work in progress, live; every agent links to its transcript, read from Claude Code's session file, with the
command that resumes it; acceptance checks appear live with their commands, stdout and stderr, elapsed time and
status, with full logs retained for each attempt; a Jobs view of every running job with how long it has run, its CPU, memory, network, heavy slot and
when it last wrote output, sortable, for one repository or all; one machine pill in the header with CPU, memory,
network, jobs, builders and the week: CPU, memory and network (macOS, decision 0053) over ten minutes, the machine's against the project's (or every
project's), measured as Activity Monitor measures them
([decision 0036](decisions/0036-cpu-and-memory-are-measured-as-activity-monitor-measures-them.md)), each opening a
table of what makes up the project's share: its agents, each with the jobs it started, its other jobs, and every
other program running in its folder, such as the owner's own sessions and a build left running; how many builders run
of how many may, with a stepper; how much of the Claude plan's weekly limit is left, read every 10 minutes
([decision 0034](decisions/0034-the-week-meter-reads-claude-codes-login.md)); every view, filter, transcript and
menu it opens is a history entry, so Back works; a card opens its ticket in a side sheet: all of it, its actions, and
an editor that runs `ticket set` as the owner, where what the builder works from locks once the ticket has started
([decision 0035](decisions/0035-the-board-changes-what-a-ticket-asks-only-before-it-starts.md)); a search box (key /) that lists what `ticket search` finds, best
first, each the board's card with the text the words were found in) · `jobs [--all]` (the same in the terminal, for this
repository or every one on the machine) · `activity [--since 7d] [--all]` (the owner's: a CSV with one row for each
thing that took time, written as it ends: agent runs with their tokens and cost, jobs and their wait for a heavy
slot, waits, each check, each ticket's time in each state, questions to their answer, gate runs, worktree resets and
the events log, to hand to a model to find where time went;
[decision 0057](decisions/0057-an-activity-log-records-where-the-time-went.md)) · `tokens [--since 7d] [--all]
[--runs]` (the owner's: a CSV per repository of what each agent run used, to find which work is expensive: at every
reading of the Claude plan's usage a row for each running agent, with the plan's weekly and five-hour percent, how
many agents run, the tickets building, which run of its ticket it is, its model, minutes, tokens, turns and context
so far, and its ticket's title, feature, type, labels, effort and weight; a last row as a run ends says how it
ended; `--runs` keeps one row per run;
[decision 0064](decisions/0064-a-token-log-records-what-each-agent-run-used.md)).

**Commanding it from elsewhere:** `swairm mcp` prints the address of a small MCP server the daemon runs on its own
port (8772, two above the board's), so a remote agent such as Claude Duet can command the machine's projects: a
`projects` tool, and a `swairm` tool that runs one of the owner's commands or a role card in a project and returns
its output (of `run`, only `run --now NAME` and `run --stop NAME` on an existing job:
[decision 0075](decisions/0075-a-remote-agent-starts-a-queued-job-now-or-stops-one.md)); it can pass the command's stdin, so a whole plan imports in one call (`ticket import -`); and an `image`
tool that lists a project's newest images (its worktrees' included) and returns one to look at, such as a test's
screenshot ([decision 0073](decisions/0073-a-remote-agent-sees-a-projects-images-over-mcp.md)); the list narrows by
words or folder and pages ([decision 0074](decisions/0074-a-remote-agent-finds-older-images-by-words-folder-and-page.md)).
The address carries a random token, and nothing answers until it exists; `--new` replaces it, `off` ends it. It is
local: the owner puts a tunnel in front of the port to reach it from the cloud
([decision 0072](decisions/0072-a-remote-agent-commands-swairm-over-mcp.md)). A Claude session on this machine needs
neither address nor token: it starts `swairm mcp --stdio` and gets the same tools over the pipes, and one more,
`swairm_confirm`, for what the owner agrees to with a tap (a changed setting, `rc off`)
([decision 0093](decisions/0093-a-claude-session-on-this-machine-speaks-mcp-over-stdio.md)).

**Controlling it from your phone:** the daemon keeps one Claude Code Remote Control server running on the machine
unless the owner turns it off
([decision 0096](decisions/0096-remote-control-is-on-unless-the-owner-turns-it-off.md)), so the owner commands every project from claude.ai or the Claude app: what is building, answers,
new tickets, reviews, lanes. Its session has swairm's tools and no shell, cannot change files, and asks the owner
before it changes a setting. The server is the login's it was started under, so when Claude Code is signed in to
another account or organisation the daemon restarts it there
([decision 0098](decisions/0098-the-remote-control-server-follows-the-login.md)). A question, message or alert nobody has dealt with after `rc_after` minutes is told
to the session, which can push it to the phone: the other notifications come first and are unchanged, a `notify`
command or no Herald makes no difference, and an answer given anywhere takes a question back. A question no session
watches for stays queued, and `swairm rc` says how many wait. Before its first start on a machine Claude Code asks two
questions, which only the owner answers: the notification about them opens a terminal that asks (`swairm rc on`). `swairm rc` shows the link, how many sessions there are, or what the server waits for;
`swairm rc off` ends it. With more than one machine each runs its own session, named after it and turned on there;
`swairm rc` and the board's Phone menu list the others' under this one's. A machine that builds a project for
another one tells its own session what the other has not fetched after `rc_after` minutes, so questions reach the
phone while the owner's machine sleeps; that machine still shows them when it wakes. It takes a claude.ai plan and only outgoing HTTPS: no port, no tunnel. No agent can turn it
on or off ([decision 0094](decisions/0094-the-owner-controls-swairm-from-claude-ai.md)).

**Building on another machine:** two machines on one network are paired once: `swairm pair` on one shows a code,
`swairm pair CODE` on the other finds it with a broadcast, or is given its address. From then on they talk over
TLS, each accepting only the other's certificate. `swairm send <machine>`, in a project's folder, moves the whole
project there: its tickets, messages, questions and the branches of its unfinished tickets, with what its builders
had not committed. That machine builds it from then on with its own daemon, lanes, jobs, heavy slots and Claude
login, and `swairm send here` brings it back. Meanwhile the checkout here follows it: the swarm's commands run in
it act there, the board shows the project as that machine has it, with the machine's name beside the project's,
the base takes what lands there and gives the commits made here, and what its agents need of the owner is told
here, a question answered from its notification. Each machine goes on with what it holds while the other is off: the board's header shows each paired machine
and whether it answers. `swairm machines` lists them with what each builds
([decision 0090](decisions/0090-a-project-is-built-on-another-machine.md)).
A project says how a machine is set up for it: `init` in its `swairm.json` is the command that installs everything
it needs, and `swairm send` refuses a project without one. It runs in the main checkout when the project arrives
on a machine, and no agent starts there until it has passed. What only the owner can do (a login, a licence, a
password) it prints on its last lines and exits non-zero: the owner is told those lines on the machine that sent
the project, `swairm status` and the board say the same, and `swairm init` runs it again. A machine whose git knows
no author takes the one the sender commits as, for that project alone, so its builders can commit
([decision 0092](decisions/0092-a-project-says-how-a-machine-is-set-up-for-it.md)).

**One project on two machines:** a project whose ready tickets wait for files that tickets being built own gains
nothing from more lanes. `swairm send <machine> <terms>` sends a part of it instead: the tickets the terms pick, as
`focus` picks them, with the unfinished tickets they wait for. A ticket in review stays here, and a part with a
ticket that waits for one in review is refused. A machine builds one part of a project at a time, until that part's
merge has landed. It builds the part on a line of its own, its
copy of the base branch, with its own file locks, lanes and Claude login, so no ticket there waits for a file a
ticket here owns. Here each of those tickets is `away`: it owns no file, is not started, and `status` and the board
show it with the machine's name and its state there, followed every 15 seconds; `ticket show` and `set`, `msg`,
`review`, `answer`, `confirm` and `followup` run there when they name one, and say `UNREACHABLE` when it is off. Ids and question numbers made there come from a block of their own, so each means one thing on both
machines. A part comes home when nothing of it can go on there, or with `swairm send here [<machine>]` (or Bring home
on the board); `swairm send here <machine> --lost` goes on without a machine that is gone for good, with what was
fetched from it. An id made by hand on both machines comes home as `<id>-<machine>`. swairm then files a
merge ticket (`merge-N`), whose brief is the context of both sides: what landed on each since the part left, and
the files both changed. A merge without conflicts is checked and landed with no agent; if a check fails, a builder takes it. Any other gets an agent on
`agent_models.merger` (default `fable`) that resolves it in a worktree where the merge is begun; it owns no file,
and lands as one merge commit after its checks: no conflict marker left, and the repository's `merge_check`. The
part's tickets land here when it does, and its unfinished ones, home again, wait for it. A repository that sets `spread` (`{"<machine>": 6}`: the machine and its
builder lanes there) has the supervisor send a feature by itself: the feature with the most tickets that have not
started and wait for nothing outside it, at least `spread_min` (5), to a machine that builds no part of the
project. A machine that refuses is asked again after ten minutes, and `status` says why it waits. A schedule that
comes due releases its tickets on the machine that builds them ([decision 0097](decisions/0097-a-part-of-a-project-is-built-on-another-machine-and-merged-back.md)).

**Keeping the base healthy:** `gate` runs the full test command on the base on request (`swairm gate`, the board's
button) and by itself in the repository's `gate_mode`, which the supervisor checks on its loop; in every mode only
when tickets have landed since the last run
([decision 0025](decisions/0025-the-gate-has-a-mode-per-repository.md)):

- `schedule` (default): once a day at `gate_at` (local "HH:MM", default 03:00); a machine that was off then runs it
  at its next tick.
- `idle`: when the machine's 1-minute load is under `gate_load` percent of its cores (default 50), at most once an
  hour and at the latest a day after the last run.
- `every`: after `gate_every` landings (default 5).
- `manual`: never by itself.

The board's gate control picks a mode and its value for one project, or under All projects for every project with
a gate; the pick is kept in the repository's state and holds until one of those settings is changed in
`swairm.json` or with `swairm config`. A landing itself never
starts the gate, nor does the fix ticket's. On red it files a priority-1 fix ticket naming the landings since the last
green and tells everyone; tickets keep landing while the base is red. A ticket that starts later is shown only the
newest of those notices, and only while the base is red
([decision 0085](decisions/0085-a-card-carries-only-the-gates-newest-notice.md)). The fix ticket checks only the tests that
failed (read from the log by the repository's own `gate_rerun` rules; none matching: the full gate); landing it does not rerun the gate: status
says "red, fix landed, not re-tested yet" until the next run. No ticket checks with the gate command: it would run the full suite beside the gate and pass only on a
green base. `doctor [--fix]` returns stale claims to `ready` (worktree kept, so the next builder resumes),
drops locks of finished tickets, and retires landed worktrees (kept as spares for the next ticket: decision 0052)
once no job or agent runs in them.
It then runs the health checks (`health.go`, plain Go, no tokens) that report how the repository is set up for
swairm and its tickets (deps that cannot land, scope globs in a folder that does not exist, long holds, unordered overlapping
scopes, whole-suite checks on older tickets, instruction files over 16 KB that every agent loads at its start:
[decision 0067](decisions/0067-long-instruction-files-are-a-health-finding.md)), each finding one line `HEALTH <id> <message>. fix: <command>`; they never edit the repository's files.
`doctor --ignore <id>` keeps a finding out, `doctor --ignored` lists them. The daemon runs the checks for every
repository daily and after each gate run, keeps the findings in `health.json` and notifies the owner of new ones
(tag `health`); a `doctor` run by an agent (`SWAIRM_AGENT` set) notifies too, the owner's own does not
([decision 0059](decisions/0059-a-daily-health-check-reports-how-a-repository-is-set-up.md), [0060](decisions/0060-a-doctor-run-by-an-agent-notifies-new-health-findings.md)).
The board shows them: a Health count beside the project's name (a colour only for a warning) opens each finding with its
fix in a copyable line and an Ignore button, plus Check now and when the checks last ran. Under All projects it holds
every project's findings, each named with its project, and Check now checks them all.

**Running the swarm without a long-lived coordinator:** the daemon's per-repository supervisor (also
`swairm conduct --until-idle` in the foreground) is a plain loop (no model,
no tokens), one per repository, each on its own, with `worktree_reset` run beside it
([decision 0083](decisions/0083-each-repositorys-supervisor-runs-apart.md)). It keeps N builder lanes full (claiming each ticket and passing its card in the prompt), starts a
reviewer when the review queue has work, starts an answerer agent (Opus unless `agent_models.answerer` says
otherwise) for each question to the conductor, which answers it and ends once the asker confirms
([decision 0049](decisions/0049-a-question-to-the-conductor-gets-its-own-answerer.md)), and starts a coordinator
only when there are new messages or other questions for it. Every agent is a fresh headless `claude -p` session; the loop reads each one's context size from its
stream and sends `WRAP UP` at `max_context` (150k), stopping it at `stop_context` (1.4x). Each hand-over multiplies the ticket's limit
and token budget by `handover_grow` (4), and below its limit an agent is told every 150k to be token efficient (`TOKENS`; a builder:
file what is left as follow-up tickets) ([decision 0080](decisions/0080-a-hand-over-grows-the-tickets-limits.md)). A ticket's own `max_context` comes first,
then `type_context` for its type; a raised limit holds up to three quarters of the model's context window, raises the stop and the
ticket's token budget with it, and reaches a running agent ([decision 0068](decisions/0068-a-ticket-can-have-its-own-context-limit.md)). An agent that ends without finishing
puts its ticket back with a back-off (on hold after `max_tries`, four); one that ends after `WRAP UP` has handed over, so its
ticket has no back-off, keeps its files and starts before any other ([decision 0070](decisions/0070-a-hand-over-keeps-the-tickets-files-and-its-turn.md)); an agent that dies within a minute pauses
launching (usage limits; `pause_minutes`, five, doubling up to an hour). Agent cost is recorded per ticket. The session the owner talks to is then only a
front end.

**Stuck work:** a builder blocked in `run`, `done` or `wait` is heard from every second, so it never goes stale.
Every 30 seconds the loop checks three plain rules on building tickets (no model): a job of the ticket has run 30
minutes (not counting its wait for a heavy slot, and never a job whose name matches `stuck.servers`); the ticket
has waited 30 minutes (waits for a landing or a job do not count); nothing was saved for 60 minutes with no job or
wait running. For a ticket that trips one, the loop starts a short investigator agent (one tool, a small model,
`agent_models.investigator`): it may only stop a useless, duplicate or hung job (`run --stop`) or message the
builder, and ends with `fixed: ...` or `not fixed: ...`. The owner is notified of what was not fixed, and of a
wait for an answer at once (no agent). What was looked at is left alone for two hours; `status` shows it as
`SUSPECT`. At most three investigators run at once, each stopped after 15 minutes. A fresh claude agent loads only the tools it uses (`agent_tools`, default Bash, Read, Edit, Write) and no MCP
servers (`agent_mcp`), and has the git status snapshot and auto memory off: about 38k tokens at the first call
became about 8k. Left (about 9k): the system prompt, CLAUDE.md files, the skills list and SessionStart hooks.
An answerer and an investigator get one fixed first message and fetch their task with `swairm task` (it prints the
task of the agent that runs it), so each one after the first of an hour reads its whole start from the prompt cache
and stores only its task ([decision 0066](decisions/0066-an-answerer-and-an-investigator-fetch-their-task.md)).
A builder works in its own worktree, and Claude Code names that folder in its first message, so builders shared
nothing after the system prompt. A builder therefore gets the user's `CLAUDE.md` and the one at its worktree's root
at the end of its system prompt, the same words for every builder, and Claude Code is told to leave both out
(`claudeMdExcludes`): each builder after the first of an hour reads them from the cache and stores only its card
([decision 0084](decisions/0084-a-builders-instruction-files-go-in-its-system-prompt.md)).

**Roles:** four short cards (`role builder | reviewer | conductor | planner`), each about 2 KB or less. The architect,
PM, senior, git and QA roles fold into the conductor and reviewer; conflicts are resolved by the builder whose
landing hit them, by rebasing (never merging the base in); the `CONFLICT` names the tickets that changed those files.

**Settings:** `swairm config` lists every setting with its value in effect and where it comes from (its default,
`swairm.json`, or the machine's file); `swairm config key=value` sets one (`key=` puts the default back, `stuck.job=45`
sets one part), checks its type and says when a value cannot be used. The board's cog opens the same settings in
one window, each with its help and an editor for its type; saving runs `swairm config` with what changed. A limit swairm acts on is a setting, not a
constant ([decision 0024](decisions/0024-every-limit-is-a-setting.md)). Machine settings, in `~/.swarm/config.json`,
shared by every repository: `heavy_slots` (3; a repository that sets `heavy_own` has that many heavy slots of its own instead, [decision 0088](decisions/0088-a-repository-can-have-heavy-slots-of-its-own.md)), `board_port` (8770), `board_name` (`swairm`: the daemon registers the board with berth under it, "" or `off` for none), `machine_name` (what other machines call this one; the host's name unless set), and for Remote Control `rc` (false; `swairm rc on` sets it), `rc_after` (2 minutes until what waits for the owner is told to its session, -1 never) and `rc_awake` (true: a Mac on mains power stays awake while the server runs). Repository settings (`swairm.json`, all
optional): `base`, `merge_strategy` (`squash`, `rebase` or `merge`), `gate` (command), `gate_mode`, `gate_at`, `gate_load`, `gate_every`, `gate_rerun`
(rules by a name you pick: `{"unit": {"match": "^FAILED (\\S+)", "run": "runtests {tests}"}}`; on the gate log, colours stripped,
each line `match` fits is one failed test, its one group's text, once each in order; the fix ticket's check is `run`
with `{tests}` replaced by the quoted tests, one check per rule that found any, rules in name order; a plain string
value has no `match` and is ignored, status says so; one line per test in the log), `heavy_checks`, `heavy_alone`,
`stale_minutes`, `init` (the command that sets a machine up for the project; needed to send it to one), `spread` (the machines its features may be built on, each with its builder lanes there), `spread_min` (5), `merge_check` (a command a merge ticket must pass), `stuck` (`{"job": 30, "save": 60, "wait": 30, "again": 120, "servers": "<pattern>"}`, minutes, -1
turns a rule off; `investigators`, 3 at once, and `investigator_minutes`, 15), `dir_lock_at` (6), `max_context`,
`stop_context`, `type_context` (`{"review": 300000}`), `max_tries`, `stop_blocks` (2, how often the Stop hook sends a builder back), `pause_minutes`,
`review_every` (15 minutes), `review_batch` (10 tickets), `conductor_away` (10 minutes), `agent_tools` (list; the tools a claude agent loads, default Bash, Read, Edit, Write), `agent_mcp`
(true leaves MCP servers on for agents; costs about 13k tokens a call), `notify` (command), `ports_per_ticket`, `env` (variables for every check, the gate and every job; checks and the gate take nothing else from the
caller's environment but PATH, HOME and the like).

## Out of scope (and why)

None of these helped an agent land a ticket, so they are out. Any of them comes back only when a real project
needs it ([decision 0002](decisions/0002-a-feature-goes-in-only-when-a-real-project-needs-it.md)).

- A service and API.
- Harness adapters.
- Signing and notarising the package: the `.pkg` is not signed. `make deploy` signs only the local binary.
- Self-update: the daemon restarts when the binary is newer, but nothing downloads a new one.
- A tray app.
- The differential conformance suite against the kit.
- On-disk format migrations.
- Cutover gates.
- A documentation gate.
- Kit commands: `screen`, `quiet`, `deps-link`, `warnings`, `stubs`, `backup`, `clean-caches`, `steward-digest`,
  `peek`, `decide`, `checkin`, `oncall`, and separate `sync` and `task-land`. (`config` has come back as
  `swairm config`.)
- Nine of the kit's ten role cards: the architect, PM, senior, git and QA roles fold into the conductor and the
  reviewer.

An installer and a website were on this list and have come back: `make pkg` builds the `.pkg`, and `site/` is the
website.

## Build order

1. **Core** (this session): state store, tickets, `start`/`save`/`done`/`review`, locks, messages and
   questions, `wait`, `run`, `status`, `role`. End-to-end tests drive real git repos in temp dirs: two builders on
   two tickets both land, a file collision is refused with the owner's name, a question is asked and answered,
   a stale claim is resumed.
2. **Board, daemon, installer** (built; the dev daemon is `com.swairm.dev`, the installed one `com.swairm.daemon`).
3. **Trial:** a scratch repo with a small real swarm (Claude Code subagents), then one real project when its
   current kit swarm is idle. Fix what hurts.
4. **Move in** (done 2026-11-29): this repository is `~/.claude/skills/swairm`, the binary `~/bin/swairm`, the
   daemon `com.swairm.daemon`. Both repositories that ran the old kit moved over on 2026-11-29; the kit, its archive and the
   migration code are deleted.

Until step 4, the development binary is `bin/swairm-dev` and never reachable as `swairm` on the PATH; the board
defaults to port 8770 (the kit's board is on 8767); state lives in `.git/swarm/`, not the kit's `.git/swairm/`,
so the two never touch.
