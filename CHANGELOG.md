# Changelog

What changed in each release of swairm. Newest first. The main new things in each release, with pictures, are
on the website's [What's new](https://codingninja.github.io/swairm/whats-new.html) page.

## 0.22.1 (2026-12-27)

### Fixed

- **A card of a ticket built on another machine no longer cuts off when its builder was last heard from.** The
  card's status line ended with that time, and a narrow card cut the line's end: beside a long machine name the
  time did not show at all. It now stands at the end of the line, where it is never cut, and the words before it
  are shorter (`builder at work`, `no agent on it there`). The lines for a waiting builder, a reviewer and a
  start that was cut off show their whole text when you point at them.
- **A project's init that ended is written to the activity list once.** When the init ended on a machine the
  project had arrived on, the daemon and the command that had waited for it could both record it, and the
  activity list said `INIT passed` (or `INIT failed`) twice.
- **Remote Control follows the Claude account you sign in to.** Its server stayed with the account it was started
  under: after you signed Claude Code in to another account or organisation, Claude Code paused its session, the
  new account's claude.ai showed nothing of the machine, and the phone fell silent. The daemon now restarts the
  server within half a minute of the new sign-in, and one that was waiting for a sign-in is tried again at once
  ([decision 0098](decisions/0098-the-remote-control-server-follows-the-login.md)). The new account gets a session
  of its own, under the same name, and what waited for your phone is told through it.
- **A Remote Control session that ended in the middle of a turn no longer keeps the server from restarting.** Its
  record said busy for ever, so the server was never restarted for new settings or a new swairm. A session that
  says it is busy now counts as in use for 30 minutes after its last word.

## 0.22.0 (2026-12-27)

The main new things in this release, with pictures: <https://codingninja.github.io/swairm/whats-new.html#v0.22>

### Added

- **One project is built on two machines.** Only one ticket at a time may change a file, so in a project whose
  tickets want the same files, more builders only waited for each other. A paired machine can now build a part of
  the project on a line of commits of its own while the rest is built here, and swairm merges the two
  ([decision 0097](decisions/0097-a-part-of-a-project-is-built-on-another-machine-and-merged-back.md)).
  The website has [a page about it](https://codingninja.github.io/swairm/features/parts.html).
  - **Sending.** `swairm send <machine> <terms>` sends the tickets the terms pick, as `swairm focus` picks them
    (`epic:<feature>`, `label:`, `id:`), with the unfinished tickets they wait for. Only their builders are stopped,
    and what those had not committed goes along. A ticket in review stays here. A machine builds one part of a
    project at a time.
  - **Watching.** The tickets show here as `away`, with the machine's name and their state there, in `swairm status`
    (`PART on <machine>`) and in every view of the board, which lists that machine's builders too. What you do to one
    of them here (hold, edit, message, review, answer) is done there; when that machine is off, swairm says so.
  - **Coming home.** The part comes back by itself when nothing of it can go on there, with
    `swairm send here [<machine>]`, or with Bring home in the board's machines menu.
    `swairm send here <machine> --lost` gives up a machine that is gone for good: you keep what was fetched from it.
  - **The merge is a ticket**, `merge-1`. When git finds no conflict its checks run and it lands with no agent.
    Otherwise a builder resolves it (`agent_models.merger`, default `fable`) from what landed on each side and the
    files both changed. It lands as one merge commit. The new setting `merge_check` is a command it must pass. The
    part's tickets are landed when it is.
  - **By itself.** With `swairm config spread.<machine>=6` swairm sends that machine (6 builders there) the
    feature with the most tickets that can start without the rest of the project, at least `spread_min` (5).
  - A schedule that comes due releases its tickets on the machine that builds them. `swairm schedule` lists it as
    `DUE` until that machine has answered.
  - Not covered: what lands here is not brought into the other line while it is out, so a long part makes a larger
    merge. Tickets cannot be added to a part that is out. `spread` does not judge which feature gains most. Nobody
    reads a merge without conflicts: without a `merge_check` its only check is for conflict markers. Logs and
    transcripts of what was built there stay there, and so do messages to a role, such as the conductor. A schedule
    comes due only while the project's agents are on here. Both machines need this release.

- **Control swairm from your phone.** The board and its notifications are on the machine that builds, and you are
  often not. The daemon keeps one Claude Code Remote Control server running for every project on the machine, so
  claude.ai and the Claude app hold a session that says what is building, answers your questions, and plans, holds
  and prioritises tickets ([decision 0094](decisions/0094-the-owner-controls-swairm-from-claude-ai.md)).
  - It is on with nothing to turn on
    ([decision 0096](decisions/0096-remote-control-is-on-unless-the-owner-turns-it-off.md)). Before its first start
    on a machine Claude Code asks you two questions, once: click the notification swairm sends, or run
    `swairm rc on` in a terminal. `swairm rc` shows how it stands and its link, `swairm rc off` turns it off for
    good, and the board has the same in its header. Agents cannot turn it on or off.
  - The session has no shell and cannot change files; a change of a setting asks you first. It speaks to swairm
    through `swairm mcp --stdio`, which needs no address and no token
    ([decision 0093](decisions/0093-a-claude-session-on-this-machine-speaks-mcp-over-stdio.md)).
  - A question, message or alert nobody has dealt with after `rc_after` minutes (default 2, -1 never) is pushed to
    your phone, once notifications are on in Claude Code's `/config`.
  - `rc_awake` (default true) keeps a Mac on mains power awake while the server runs. `swairm doctor` says
    beforehand what would stop it: a sign-in about to end, an old Claude Code, a setting that refuses it.
  - Paired machines each have their own session, listed on the others. A machine that builds a project for another
    one tells your phone itself what that one has not fetched in time, when Remote Control is on there.
  - It needs a Claude plan sign-in, not an API key, and Anthropic stores the conversation.
  - Not covered: Windows, and a closed laptop sleeps, whatever `rc_awake` says.

- **A project says how a machine is set up for it.** A project sent to another machine arrived with its code and
  tickets, not its tools: on a machine without them its builders would have started and failed their checks. A
  project now has `init` in its `swairm.json`: the command that installs everything it needs (runtimes, tools,
  dependencies). It installs what it can. What only you can do (a login, a licence, a password) it prints on its
  last lines and exits non-zero. It must be safe to run again
  ([decision 0092](decisions/0092-a-project-says-how-a-machine-is-set-up-for-it.md)).
  - It runs when the project arrives on a machine, in the project's folder, as a job named `init`. Until it has
    passed, no agent starts for the project on that machine.
  - `swairm send` prints how it went: `INIT passed on <machine>`, or `INIT FAILED on <machine>` under the
    command's last lines. A run that fails also tells you once, on the machine you sent from, and `swairm status`
    and the board say the same. When you have done what it asked, `swairm init` runs it again, from either
    machine.
  - On a machine that is paired, a repository without `init` is a health finding (`commands:no-init`).
  - Not covered: swairm cannot tell whether an `init` is complete, and a changed `init` is not run by itself on
    the machine the project is already on (`swairm init` runs it).

- **git's author travels with a project.** Every builder commits, and a machine whose git knew no author could
  not. Such a machine now takes the author you commit as on the machine you sent from, for that project's folder
  alone. With none on either machine, `swairm send` warns.

### Fixed

- **The board's actions on a project built on another machine work.** Each was refused (403), because the page's
  own header was not passed on to that machine.

### Changed

- **`swairm send <machine>` refuses a project without `init`.** 0.21.0 sent any project. Set one first:
  `swairm config init='<command>'`. A project that is already built on another machine is not affected, and comes
  back as it is.

## 0.21.0 (2026-12-23)

The main new things in this release, with pictures: <https://codingninja.github.io/swairm/whats-new.html#v0.21>

### Added

- **A project is built on another machine.** A second machine on your network takes whole projects off the
  first, with its own cores, memory, heavy slots and Claude login, while you watch and steer from the machine you
  sit at ([decision 0090](decisions/0090-a-project-is-built-on-another-machine.md)).
  - **Pairing.** `swairm pair` on one machine shows an eight-character code for ten minutes. `swairm pair CODE`
    on the other finds that machine with a broadcast on the same network, or is given its address (`swairm pair
    CODE ADDRESS`). From then on every call between the two is TLS both ways, each side accepting only the
    other's certificate. A machine listens for others, four ports above the board's (8774), only once it is
    pairing or paired. `swairm machines` lists the paired machines with what each builds: `OK`, `UNREACHABLE`,
    or `OLD` when its build speaks another version of the link. `swairm machines forget NAME` unpairs one. The
    new machine setting `machine_name` is what other machines call this one (default: the host's name).
  - **Moving.** `swairm send <machine>`, in the project's folder, moves the project there: its tickets,
    features, messages, questions, locks, focus, schedules, the gate's state and its logs, with the commits the
    other machine lacks. The project's agents and the jobs they started are stopped; a job your own session runs
    in the checkout runs on. What a builder had not committed travels on its ticket's branch, and that ticket
    starts first on the other machine. The project is built there with the lanes it had, or with its agents off
    if they were off. A move that fails leaves it built here as before. `swairm send here` brings it back, and
    `swairm send here --lost` takes it back as it was when sent, for a machine that is gone. Only the owner
    sends a project: an agent is refused.
  - **Following.** The checkout you sent from stays and follows the other machine's base every 15 seconds, both
    ways: what lands there arrives here, and commits made here go there, rebased first when both moved. An alert
    says when the two cannot be brought in step. swairm's commands in that checkout (tickets, focus, schedule,
    answers, review, the gate, conduct, config, jobs, wait) act on the machine that builds the project, and
    `swairm status` begins `AWAY built on <machine>`; `start`, `save` and `done` are refused there. The board
    shows that machine's state of the project, tagged `on <machine>`, and passes every action on; All projects
    includes it. Its questions, messages, alerts and ticked events are told on the machine that sent it, where
    a question is answered from its notification. With that machine off they are kept and delivered when it is
    back.
  - **Apart.** Neither machine waits for the other. The board's header lists each paired machine with how many
    of this machine's projects it builds, in red with `down` when it does not answer. The board then keeps the
    project's last state, with a note saying how old it is, and the commands say `UNREACHABLE`.
  - Not covered: one project on two machines at once, or only some of a project's tickets. Machines that are
    not on one network. Files git does not track, except `swairm.json`: the other machine needs git, the agent
    command logged in and the project's own tools. Check logs, job logs and transcripts from before the move,
    which stay on the machine that made them. `swairm activity`, `swairm tokens` and the MCP `image` tool, which
    in a checkout built elsewhere read this machine's older copy. git LFS and submodules, which were not tried.
    Both machines must run releases that speak the same version of the link. It was run between two Macs; Linux
    and Windows compile.
- **A limit reset you use ends the wait for the usage limit, and you are told when the limit stops building.**
  After an agent was refused for the Claude plan's usage limit, every repository waited until the reset time the
  refusal gave, days for the weekly limit, even if you had used one of the limit resets Anthropic sometimes
  gives (Claude's Settings, then Usage). Now, while an account waits, swairm reads the plan's usage every minute.
  When the usage falls before its window resets, launching starts again within a minute (`RESUMED usage limit
  reset early`), and tickets parked with `swairm schedule reset` start too. When building stops for the limit
  you get one notification for the machine, "Swarm: usage limit reached", which says until when and opens
  Claude's usage settings when clicked. It goes away when building starts again. Turn it off with the new
  `usage-limit` box in `notify_tags`. swairm never uses a reset for you and cannot tell whether you have one; to
  keep building past the limit with nobody at the machine, turn on Claude's extra usage or use an API key. Not
  seen: a reset used before the daemon has any earlier reading of that account, and a fall of less than one
  point ([decision 0091](decisions/0091-a-limit-reset-used-by-hand-ends-the-usage-wait.md)).

### Docs

- **A What's new page on the website.** The main new things in every release since 0.1.0, newest first, each
  with a few lines and a picture or a terminal example where there is one, a filter by feature area, and a link
  to the page that explains it in full. The home page shows the last three releases, and each feature page
  lists what is new in it.
- **A feature page for More machines**, with pictures of the board while a project is built elsewhere.

## 0.20.0 (2026-12-22)

### Added

- **Heavy slots of a repository's own.** Heavy jobs (builds, test suites) took one of the machine's heavy slots,
  three by default, shared by every repository: one number for a repository whose builds fill the machine's
  memory and for one whose suites take minutes, and the second queued behind the first's long jobs. A
  repository can now have its own: `swairm config heavy_own=2`, or the board's settings. Its heavy jobs and
  checks take one of those, whatever other repositories run, and nobody else's job takes one. A repository
  without it shares the machine's `heavy_slots` as before, so nothing changes until you set it. `swairm jobs`
  and the board's Jobs view show the slots that repository's jobs take
  ([decision 0088](decisions/0088-a-repository-can-have-heavy-slots-of-its-own.md)).

## 0.19.1 (2026-12-22)

### Fixed

- **A start cut off by a restart no longer loses the ticket's messages.** Starting a ticket makes its card and
  marks the messages on it read. When the daemon was restarted before the builder ran, by a deploy while a
  `worktree_reset` was still running, the ticket was started again with a card that had no message left: what
  was sent to the ticket before it started, and the day's messages to everyone, never reached a builder. The
  start mark now keeps how far the ticket had read, and a start that takes over from a cut-off one hands the
  same messages out again
  ([decision 0087](decisions/0087-a-start-that-was-cut-off-gives-its-messages-back.md)).

## 0.19.0 (2026-12-22)

### Changed

- **Builders read their instruction files from the prompt cache.** A builder works in its ticket's own worktree,
  and Claude Code names each instruction file by its path in the agent's first message. That one line made every
  builder store the files again, at twice the price of input, though the words were the same: the median builder
  stored about 18k tokens at its first call, where an answerer stores none. A builder now gets the user's
  `CLAUDE.md` and the `CLAUDE.md` at its worktree's root at the end of its system prompt, the same words in every
  worktree, and Claude Code is told to leave those two out (`claudeMdExcludes`). Every builder of one model in a
  repository reads them from the cache, side by side too, and stores only what is its own: on real builders a
  median 4.8k tokens. Worktrees keep their names, and nothing changes for other roles or other agent commands.
  A file that is empty, over 64 KB or pulls in another with `@path` is loaded by Claude Code as before, and so
  are rules and `.claude/CLAUDE.md`
  ([decision 0084](decisions/0084-a-builders-instruction-files-go-in-its-system-prompt.md)).
- **A message to everyone reaches tickets that start within a day.** A ticket that starts has read no message, so
  its card listed every message ever sent to `all` as not yet acted on: a call to stop for a restart long done,
  a rule for one day three weeks after the day. A ticket that starts is now shown the last 24 hours of them; a
  message to the ticket itself is on its card whatever its age, and a builder at work gets every message as it
  is sent, as before. `swairm msg all` says how far it reaches and that a rule for every later builder goes in
  `brief_common`. If a rule of yours lives only in an old message to everyone, put it there
  ([decision 0086](decisions/0086-a-message-to-everyone-reaches-tickets-that-start-within-a-day.md)).
- **A message shows its date when it was not sent today**: `MSG main>all 12-13 13:26: ...`. A card showed weeks
  of messages with only a time each.

### Fixed

- **A new card no longer lists every red gate run.** The gate tells everyone when the base turns red, and every
  new card carried all of those notices since the repository began, 18 on each card in one repository, fix
  tickets long landed. A card now carries only the gate's newest notice, and only while the base is red
  ([decision 0085](decisions/0085-a-card-carries-only-the-gates-newest-notice.md)).

## 0.18.1 (2026-12-22)

### Fixed

- **One repository never holds up another.** The daemon ran every repository's supervisor in one loop, one pass
  after another, and a pass ran `worktree_reset` before each builder it started. A repository whose reset takes
  minutes, filling many lanes after a restart, kept every other repository from starting or reaping a builder or
  taking up a lane change for as long, and its own agents' context limits went unchecked meanwhile. Each
  repository's supervisor now runs on its own, its startup included, and `worktree_reset` runs beside the pass:
  the builder starts when the reset ends and counts towards the lanes meanwhile. A restart waits for the resets
  still running ([decision 0083](decisions/0083-each-repositorys-supervisor-runs-apart.md)).

## 0.18.0 (2026-12-22)

### Added

- **A model and an effort level per ticket.** A ticket could already name its model; it now also says how hard its
  agent thinks: `effort_level` (`low`, `medium`, `high`, `xhigh` or `max`), set with `ticket new --effort-level`,
  `swairm ticket set <id> effort_level=xhigh`, an imported file, or the ticket's form on the board before it
  starts. Its agent starts with Claude Code's `--effort`. Any other word is refused when the ticket is written,
  since Claude Code ignores one with only a warning, and `effort=high` (the time guess) points to `effort_level`
  ([decision 0082](decisions/0082-a-ticket-sets-its-agents-effort-level.md)).
- **Scheduled tickets, and work that waits for the usage limit to reset.** An agent refused for the Claude plan's
  usage limit puts its ticket back with no try counted, and no agent starts until that account's limit resets
  (`LIMITED`, then `RESUMED`); log in with another account and work goes on. `swairm schedule
  <reset|landed:ID|03:00|2h|2026-12-24T09:00> <terms>` puts the matching open tickets on hold, and the daemon
  starts them when the time comes: at the usage reset, once a ticket lands, or at a time. `swairm schedule` lists
  what is scheduled, `schedule off` drops every schedule and leaves its tickets on hold, and `schedule reset-at T`
  says when the usage resets. A ticket on hold or being built is taken only when a term names it by `id:`
  ([decision 0076](decisions/0076-work-waits-for-the-usage-reset-and-a-schedule-releases-held-tickets.md)).
- **A remote agent commands the machine's projects over MCP.** `swairm mcp` turns on a small MCP server in the
  daemon, two ports above the board (8772), on 127.0.0.1 only and at a secret address (`/mcp/<token>`, or a
  Bearer header); `--new` changes it and `off` turns it off. Its tools: `projects`; `swairm`, which runs one of
  the owner's commands in a project (status, tickets, features, focus, schedules, messages and answers, jobs, the
  gate, doctor, config read only), with stdin so a whole plan imports in one call, and `run --now` or `run --stop`
  on a job the project already has; and `image`, which lists a project's pictures by words or folder, newest
  first, and returns one. Each command is stopped after two minutes
  ([0072](decisions/0072-a-remote-agent-commands-swairm-over-mcp.md),
  [0073](decisions/0073-a-remote-agent-sees-a-projects-images-over-mcp.md),
  [0074](decisions/0074-a-remote-agent-finds-older-images-by-words-folder-and-page.md),
  [0075](decisions/0075-a-remote-agent-starts-a-queued-job-now-or-stops-one.md)).
- **A builder can move an acceptance line to its follow-up.** `swairm ticket new --follow-up --takes a3` moves the
  line to the follow-up, which must pass it there. The builder's ticket lands on the lines it keeps (at least
  one), and the move is recorded on both tickets and in the reviewer's packet
  ([decision 0081](decisions/0081-a-builder-may-move-an-acceptance-line-to-its-follow-up.md)).
- **`light_checks`.** Words that keep a check, gate or job command light whatever `heavy_checks` or `heavy_alone`
  words it has, such as a flag that only lists a suite's tests. `--heavy` still makes a command heavy
  ([decision 0071](decisions/0071-a-light-word-keeps-a-command-light.md)).
- **`swairm help <command>`** prints that command's lines, as `<command> --help` does.

### Changed

- **A hand-over grows the ticket's limits.** Each time a ticket's agent hands over at its limit, the ticket's
  context limit and token budget are multiplied by `handover_grow` (default 4), the limit up to three quarters of
  the model's context window: 150k, then 600k, then 750k on a million-token model. Below its limit an agent is
  told at every `max_context` that it carries a lot (`TOKENS`): read only what it needs, and a builder files what
  is left as follow-up tickets. `handover_grow=1` keeps the old behaviour
  ([decision 0080](decisions/0080-a-hand-over-grows-the-tickets-limits.md), superseding 0010).
- **A ticket whose builder ended waiting waits for the same thing.** A builder that ended `BLOCKED` in a `swairm
  wait` cost its ticket a try and a back-off, then restarted only to wait again in a lane. Its `landed:`, `free:`,
  `answer:` and `job:` conditions now go on the ticket: no try, no back-off, `start --next` skips it until one
  holds, and it still counts as waiting for status, the board, the start order and deadlocks
  ([decision 0077](decisions/0077-a-ticket-whose-builder-ended-waiting-waits-for-the-same-thing.md)).
- **Help lines stay within 120 characters**, in groups, with `schedule` on a line of its own, so a cut-off read
  never hides a command.
- **The board is lighter on the browser.** A refresh changes only what changed on the page, and looping
  animations move only transform and opacity, so an open board on a busy build no longer keeps repainting.
- **The daemon decodes a record again only when its file changes.** With thousands of tickets it no longer sits
  near a full core.
- **The token log records the plan's weekly use to a tenth of a percent**, where the usage reply has it.

### Fixed

- **A landing never undoes a commit made on the base while it lands.** Landing read the base branch by name twice,
  and a commit made between the two reads was silently reverted by a squash or merge landing (and failed a
  rebase landing with a message blaming the main checkout). Each try now builds on the base it read once, moves
  the base only from that commit, and builds the landing again if the base moved, up to five times. A landing
  commit that would change a path the ticket's own commits do not is refused
  ([decision 0078](decisions/0078-a-landing-changes-only-what-the-ticket-changed.md)).
- **Each conflict resolution is checked.** A builder that resolved a conflict by keeping only its own side dropped
  the lines the base had added, and the result passed as its own work. Swairm now records the ticket's head when
  it reports a conflict, and the next `swairm done` compares the resolved patch with it in the files that
  conflicted: a base line taken out, or a removed line brought back, stops it with `NOT DONE`, naming the file,
  the lines and the base commits. `swairm done --undoes <file>`, or the ticket's `undoes` key, records that losing
  them is meant ([decision 0079](decisions/0079-a-conflict-resolution-is-checked-against-the-builders-own-patch.md)).
- **The gate's fix ticket is the one it filed.** When an imported plan already had the gate's next `fix-N`, filing
  failed silently while the gate announced the ticket, and status took the old landed ticket for the red base's
  fix. A numbered ticket (the gate's `fix-N`, `ticket new`'s `t-N`) now skips a number already taken, the fix
  ticket carries the gate run that filed it (`gate_run`), and only the ticket with that mark is the fix. A filing
  that fails is announced as failed and tried again on the next run.
- **A review that fails to land bounces with the real reason**, not always "conflict".
- **Scopes are compared a directory at a time**, so a glob is no longer read as the prefix before its first
  wildcard: `src/*_test.go` no longer overlaps `src/tide/`.
- **The board appears once its port is free.** A daemon whose board port was taken when it started ran with no
  board until its next restart. It now tries the port every 10 seconds and serves the board as soon as it is free;
  `swairm doctor` warns and names the process on the port, and the development binary uses the port above
  `board_port`.

## 0.17.1 (2026-12-07)

### Fixed

- **A hand-over keeps the ticket's files and its turn.** A builder that ended at its context limit left its
  ticket ready with a back-off of minutes and its files free, like a ticket that had failed. A review ticket one
  command from landing lost a file to another ticket ten seconds later, then to three more, and sat ready for an
  hour. A ticket whose builder ended after `WRAP UP` now has no back-off, keeps its files (its scope and its
  locks) until its next builder starts, and starts before any other ticket. The run still counts towards
  `max_tries`. If no builder takes it up for 30 minutes its files are free again. A builder that ends any other
  way backs off as before ([decision 0070](decisions/0070-a-hand-over-keeps-the-tickets-files-and-its-turn.md)).
- **`swairm status` says why a ready ticket does not start.** A ready ticket that waits for a file another
  ticket holds is named with that ticket and the file: `ready, waiting for files: m2-04 for m2-01
  (docs/index.md)`. Only the board said so before.

## 0.17.0 (2026-12-07)

### Added

- **A context limit per ticket and per type.** Every agent used to hand over at one context size, `max_context`
  (150k). A ticket that must hold more at once, such as a review of a whole group of tickets, was cut off half
  way, and the agent that carried on read the same files again. A ticket now takes its own limit: `swairm ticket
  set <id> max_context=300k`, `ticket new --max-context 300k`, the ticket's form on the board, or `max_context` in
  an imported file. The new setting `type_context` gives one to every ticket of a type: `swairm config
  type_context.review=300000`. The ticket's own comes first, then its type's, then `max_context`. The stop
  (`stop_context`) keeps its share above the limit, and a raised limit raises the ticket's token budget
  (`token_warn`) by the same share. A limit set while the ticket is being built reaches its builder within ten
  seconds, unless it was already told to wrap up. A builder cannot change its own ticket's limit.
- **Limits follow the model's context window.** A raised limit holds up to three quarters of the context window
  of the model the agent runs on. Swairm reads the window from the usage the agent command reports as a run
  ends, keeps the last one for each model in `windows.json`, and reads the runs already on disk once. On a model
  that has not ended a run in the repository yet, the repository's limit stays; the board's context row and the
  event log (`LIMIT ...`) say why a limit was cut. Every agent is now started with
  `CLAUDE_CODE_AUTO_COMPACT_WINDOW=1000000`, which Claude Code cuts to the model's window, so it never shortens
  an agent's conversation by itself before swairm's wrap-up and stop act (left alone it does so at about 367k on
  a 1M model).
- **A limit that cannot hold in full says so as it is set.** `ticket set <id> max_context=900k`, `ticket new
  --max-context` and `ticket import` print a `NOTE` when the limit is above three quarters of the context window
  of the ticket's model (or of the largest model seen in the repository, when its model is an alias), or when no
  model has reported its window there yet.
- **Images in a transcript.** The images in a tool result (a screenshot an agent took or read) show small in the
  step; the transcript used to say only how many there were. A click shows one over the page, scaled to fit the
  window; a click on one that was scaled down shows it at its real size, and a click beside it, its × or Esc
  closes it.
- **Token log:** `swairm tokens` writes a CSV of what each agent run used, to find which work is expensive. Every
  10 minutes, when the daemon reads the Claude plan's usage, each project's `tokens.csv` gets a row for each
  running agent: the plan's weekly and five-hour percent, how many agents run, which tickets are building, and the
  run's model, minutes, tokens, turns and context so far, with its ticket's title, feature, type, labels, effort
  and weight. A run's last row says how it ended, so a ticket whose builder was restarted five times shows as five
  runs, each with its tokens. `--runs` keeps one row per run, `--all` covers every project, and runs that ended
  before the upgrade are filled in from the agents' records.
- **The board gets a berth address.** When the daemon has bound the board, and `berth` is installed (on PATH, or in
  `/usr/local/bin` or `/opt/homebrew/bin`), it runs `berth proxy <name> <board port>` with a description and an icon, so
  `https://swairm.<your berth domain>` reaches the board. The new machine setting `board_name` is the name (default
  `swairm`; `swairm-dev` for the development binary, which adds `-dev` to a name you set; `board_name=""` or `off`
  turns it off; read at the daemon's next restart). No berth: nothing happens. A refusal or timeout is one log line
  and the board is not delayed. The board checks no Host or Origin, so it works behind the proxy.
- **Health: long instruction files.** The files every agent loads at its start (`CLAUDE.md`, `.claude/CLAUDE.md`
  and `CLAUDE.local.md` for Claude Code, `AGENTS.md` for another agent command) are a finding once they are over
  16 KB together: the size, about how many tokens that is, and what to do. Every agent stores them when it starts
  and reads them again on every call; in one repository a 33 KB file was half of what each agent started with.
  `swairm doctor --ignore instructions` keeps it out
  ([decision 0067](decisions/0067-long-instruction-files-are-a-health-finding.md)).

### Changed

- **A ticket's history says what a key was and what it became.** A change used to be dated as the key's name
  alone (`modified: max_context`), so three changes in a row read the same. A short plain value now shows both
  sides: `max_context 300000 -> 900000`, `priority none -> 1`. A list or a long text is still named only, and a
  brief never shows.
- **`swairm ticket show` prints `<`, `>` and `&` as written.** They came out as `\u003c`, `\u003e` and `\u0026`,
  so a check with `&&` or a note with an arrow was hard to read. The output is the same JSON.
- **The ticket format is one command away.** Agents about to write a ticket ran `swairm ticket new --help`, got
  the general list of ticket commands with no key in it, and then read existing tickets to copy their format:
  the JSON schema was a file in the skill's folder that only the skill mentioned, and the agents the daemon
  starts never load the skill. `swairm ticket schema` now prints the schema. `ticket new --help`, `ticket import
  --help` and the other ticket commands print their own usage, with every flag, and name `swairm ticket schema`
  for the keys. The planner's card, the skill and the error for a ticket file that does not parse name it too.
- **Answerers and investigators start from the cache.** Each stored its whole start again (about 14k tokens of
  instructions and role, at twice the price of input), because its task, different every time, was its first
  message. They now get one fixed first message and fetch the task with `swairm task`, so one that starts within
  an hour of another reads its start from the cache and stores only the task. It costs each one short call
  ([decision 0066](decisions/0066-an-answerer-and-an-investigator-fetch-their-task.md)).

### Fixed

- **No `HURRY` on top of a `WRAP UP`.** A builder already told to wrap up for its context was also told to hurry
  (or that it blocks other tickets) two minutes into its hand-over. It could act on neither, and the message
  cost it a turn with a full context. A builder that is wrapping up is now told neither; the builder that takes
  over is ([decision 0069](decisions/0069-a-builder-told-to-wrap-up-is-not-hurried.md)).
- **A job's CPU counts the runs it detached.** A test started its project's pipeline, whose chained runs each
  start in a session of their own and outlive their starter. The job's own processes waited at 0% CPU while those
  runs did the work, so the stuck watcher called a 35-minute heavy job hung and its investigator tried to stop it.
  A job's command now runs with `SWAIRM_JOB_PID`, and a process whose parent has ended and whose environment
  carries it counts with that job: in the watcher, `swairm jobs`, the board's cards and the machine pill. The
  watcher names those processes to the investigator, which is told that a log written in the last few minutes is
  progress whatever the CPU. Not covered: a run started outside the job (through `launchd` or `open`), and on
  Linux one whose parent became a subreaper rather than pid 1.
- **An answer reaches the builder that takes over.** A builder asked a question as it wrapped up at its context
  limit and ended before the answer came; the fresh builder never saw the answer and waited 30 minutes. A starting
  builder's card now carries what was sent to its ticket since the last save: every unread message, and up to five
  that its builder read without saving a note afterwards. It also names the ticket's questions still without an
  answer, with the wait for each. A `WRAP UP` meant for the builder before is never passed on
  ([decision 0065](decisions/0065-the-next-builder-is-handed-what-was-sent-since-the-last-save.md)).
- **`swairm wait answer` waits on a real question.** With no number it is the caller's latest question. A number
  with no such question is refused, and the refusal names the questions the caller did ask. It used to wait on
  question 0, which never exists, until its deadline, again and again.
- **A pipe cannot cut off an agent's messages.** A daemon agent with the message hook now gets its messages
  through the hook only. At the top of a command's output they were lost to `swairm ... | tail` and still marked
  read. A session without the hook gets them at the top of its commands as before.
- **An answer does not hide other messages.** When `swairm wait answer:<n>` ended on its answer it marked every
  unread message read; it now prints the others with the answer.

## 0.16.0 (2026-12-03)

### Added

- **A JSON schema for ticket files.** `tickets.schema.json` describes what `swairm ticket import` reads: one
  ticket, a list, or a plan with `tasks`. `swairm install` and `doctor --fix` write it beside the skill, and the
  skill names it.

### Fixed

- **The main checkout is never detached by the worktree sweep.** A folder written at a retired worktree's path is no
  repository to swairm's git commands, which used to walk up and act on the main checkout. Such a folder is left
  alone, as `doctor` already reports it.
- **One builder per ticket.** Releasing a ticket from hold while its paused builder still runs keeps it building
  under that builder, instead of starting another in the same worktree. A builder that ends while another builder
  of the ticket still runs no longer reopens it, and no new builder starts on a ticket that has a live one.

## 0.15.0 (2026-12-03)

### Fixed

- **Stopping a job stops its children too.** `swairm run --stop`, Stop on the board, and Restart now clean up
  descendants even when they create separate process groups or sessions. On macOS and Linux, processes get
  two seconds to stop before survivors are killed. Stop reports success only after cleanup, records the job as
  ended, and Restart waits before launching the replacement. Windows uses process-tree termination.
- **Worktree cleanup respects running work.** A landed worktree stays while a job or agent still runs there,
  including during `doctor --fix`.
- **Fewer false health findings.** New files under existing folders, the gate's worktree, and long jobs without
  a heavy-command classification no longer produce misleading findings. Generated and ignored files are never
  locked.
- **More accurate board activity.** A build tile times its current builder, a new command appears immediately,
  and an agent between tool calls shows Thinking.
- **Local rebuilds restart the daemon.** An uncommitted build's version includes its build time.

### Added

- **Repository health checks.** Daily checks find configuration, ticket, file-ownership and worktree problems.
  Findings appear in `doctor` and on the board, including All projects, with fixes to copy, Ignore and Check now.
- **Checks appear live in the transcript.** While a builder runs `swairm done`, each acceptance check shows in its
  transcript as it starts and ends, passed ones too, with a link to its full log. Earlier attempts are kept.

### Changed

- **Focus is the only scheduling mode.** Focused tickets and their dependencies go first while other ready work
  fills free lanes. Focus also puts their heavy jobs first in the repository’s queue.
- **Builders get time to start.** A builder is not told to hurry during its first ten minutes on a ticket.
- **The header's Jobs button shows two lines,** like CPU, Mem and Net: the daemons running, then the one-shot jobs.

## 0.14.0 (2026-12-01)

### Added

- **Activity log:** `swairm activity` writes a CSV of where the time went.
- **Effort and weight:** a ticket carries a guess at its effort (`20m`) and weight (`light`/`medium`/`heavy`).

### Changed

- **Builders edit with Edit/Write and read with Read:** Bash only runs commands. A Bash script that writes files
  is about ten times slower per edit.
- **The conductor makes few, big calls:** one `ticket list` or `ticket export` instead of many `ticket show`, and
  one long wait instead of many short ones.
- **The planner files contract changes up front:** as an earlier ticket the others depend on, so a builder never
  finds one mid-build and waits on it.

## 0.13.0 (2026-12-01)

### Added

- **Watch a ticket:** every notification about it is sent to you, whatever Settings tick, in the ticket's own
  thread: its events, jobs, waits, messages, questions and alerts. Routine ones come up as silent banners; with
  Herald's style set to Alerts they stay until you close them. The Watch button is on the ticket sheet, as a bell on
  its build card, and in its agent transcript; `swairm ticket set <id> watch=true` from your own session. Agents
  cannot set it.
- **Failed check runs are kept, with why.** Each run of a ticket's checks that fails is kept on the ticket (the
  newest 12) with the end of each failed check's output. A card's "N failed checks" button opens them, newest
  first; the agent's transcript shows each run at its time, with its output in place.
- **Timeline dates can link to what they are about.** A failed check run is a red "Checks failed" date; its dot on
  the card's timeline opens that run.
- **`checks-failed` notification box** (off by default; on for a watched ticket).

### Changed

- **A card's network is a running total:** a ticket's, a job's and a running command's network is what they sent
  and received so far, not KB per second. The header's machine meter stays a rate.

### Fixed

- A timeline popover showed seconds with a long fraction ("51.513 s ago").

## 0.12.0 (2026-12-01)

### Added

- **A landed ticket's worktree is kept for the next ticket.** Once a ticket lands, its clean worktree becomes a
  spare (`.worktrees/_spare-<id>`, up to one per lane), and the next ticket takes it on its own branch. Only the
  files that differ change; installed packages and caches stay, so they are not made and deleted once per ticket.
- **`worktree_reset` in swairm.json:** a command the daemon runs in a ticket's worktree just before its builder
  starts, for what a moved worktree needs redoing (a virtualenv, for one). The builder is told the result and the
  end of its log. Without it nothing runs.
- **Network beside CPU and memory, on macOS:** on a ticket's card, on job cards and their totals (sortable), on a
  transcript's running command, and as a Net pill in the header that opens the same breakdown with a Network
  column. Measured with `nettop` every 15 seconds; a process that starts and ends between two samples is not seen.
- **A card's tokens and context as two lines** over the last ten minutes, tokens above context, each label in its
  line's colour (orange or red past its limit).

### Changed

- **Tokens are priced as input:** output ×5, cache writes ×1.25, cache reads ×0.1, so an agent re-reading its
  cached context no longer looks like it is going round in circles. `token_warn` defaults to 1.5M, and the warning
  says how many agents a ticket's total covers.

### Fixed

- **A card's step timer** counts from when the step began. It restarted whenever the agent's log grew, so a long
  command never showed more than a minute.

- **Messages to an agent show in its transcript.** Every message sent to it (from you, swairm, the gate, another
  agent) sits in its timeline at the time it was sent, like its own messages, with *not read yet* until a running
  agent has read it.
- **Jobs are cards, by type.** The Jobs menu shows one card per job: what it is, how long it has run, CPU, memory,
  last output, how many wait on it, and its whole command on the left (two lines, click for all), its notes on the
  right, its actions along the bottom. Pills pick One-shot (the default), Daemons or All, each with its count. A job is a daemon
  when it was started with `swairm run --daemon` (or `stuck.servers` names it); any other job is one-shot. Make
  daemon / Make one-shot on its card, or `swairm run --name N --daemon|--oneshot`, changes it. A
  daemon never counts as stuck. Newest first by
  default, so long-running servers no longer fill the top.
- **A ticket held back hurries what holds it, in the tone of its priority.** A ticket that has not started, kept
  back two minutes by a building ticket it needs landed or whose files it wants, now tells that ticket's builder,
  as a waiting builder already did. Focused work and waiting builders get `HURRY focused` (core change, no extra tests or
  heavy builds). Plain work gets one `BLOCKING` nudge per start. What the builder left out reaches the next builder
  as `HANDOFF`, on its start card and in `wait landed:`.

### Docs

- **A card's timeline**, with a screenshot, in the README and on the website: each card's dates as dots on its top
  edge, what the colours and hollow dots mean, and what hovering one shows. Pictures more than twice as wide as
  they are high, this one and the map, span the website's galleries so their text stays readable.

## 0.11.0 (2026-12-01)

### Changed

- **A question to the conductor gets its own answerer agent.** A coordinator shift no longer answers it. The
  daemon starts one agent per question, Opus unless `agent_models.answerer` says otherwise, at most `answerers`
  at once (default 3, `-1` for none). The agent answers, then waits at no token cost. The asker runs
  `swairm confirm <n>` when the answer settles it, or `swairm followup <n> "..."` to get a further answer from the
  same agent. The answerer also ends when the asker's ticket stops building, or after 15 minutes with no
  follow-up. When two answerers end without answering a question, a coordinator shift takes it.

### Fixed

- **A live card's moving edge light** no longer shows as a blue wedge over the whole card on the board: the light
  is drawn without the mask some browsers dropped.

## 0.10.3 (2026-12-01)

### Docs

- **Ticket dates on the website and in the README**, with a screenshot: everything that happened to a ticket, when,
  and who did it.
- **The website's icons keep their size in Safari**, where an arrow was drawn as wide as its card. The why section
  says what agent swarms spend tokens on in general.

## 0.10.2 (2026-12-01)

### Docs

- The changelog lists the long-title fix once, under 0.10.1, where it shipped.

## 0.10.1 (2026-12-01)

### Fixed

- **Long ticket titles on the board.** A red base's fix ticket was titled with every landing since the base went
  red, hundreds of ids in one line that broke the board's layout. Its title and the status line now name the first
  three and how many more ("a,b,c and 397 more"); the brief keeps the whole list. Every title on the board wraps,
  a card's stops at three lines and the ticket sheet's at four (the whole title on hover).
- **`swairm help`** shows `ticket new --follow-up`, `run --now` and `wait free:PATH`, which it left out.

### Docs

- The README says how swairm helps a ticket that other builders wait on (files give way, a lent lane, `HURRY`
  and follow-ups) and that a heavy run that must queue returns `QUEUED`, with a table of every feature area. The
  architecture page and its code map cover notifications, settings, queued runs and Run now.
- **A new website.** A feature showcase and a page for each of eleven areas, each with its features, commands,
  settings and the decisions behind it, and screenshots retaken with the current board.

## 0.10.0 (2026-12-01)

### Added

- **Answer any question from its notification.** The "Asked" notification, when a ticket's agent asks another
  agent (tick `asked` to get it), and the alert when a ticket has waited too long for an answer now have the reply
  box, Yes and No, and the asker's default, as a question to you already had. The alert brings the question back
  with a sound.

- **Run a waiting job now.** A job waiting for a heavy slot has a Run now button on the board's Jobs, and
  `swairm run --now <name>` does the same from the owner's own session. It starts at once and holds no slot, so the
  machine runs one heavy job more than `heavy_slots` until it ends. Agents are refused: it is the owner's call.

### Changed

- **A waiting builder lends its lane.** When every lane is busy, a builder waiting on a ticket that has not landed
  (`swairm wait landed:<id>`, `ticket:`, `free:`) lends its lane: the ticket it waits on starts beside the full
  lanes, and no other work does. A full board no longer stalls on a ticket everyone waits for.
- **A ticket's files give way to the ticket it waits on.** A building ticket's scope and locks no longer keep one
  of its deps, or a ticket its builder waits for, from starting and editing those files. Two tickets that wait on
  each other still both hold.
- **A run that must queue returns at once.** `swairm run --heavy -- <cmd>` no longer blocks while the job waits
  for a heavy slot: it prints `QUEUED job:N`, its place in line and `swairm wait job:N`. The job starts by itself.
  You see which job holds a builder up and can start it with Run now. A `swairm run` inside a check, the gate or
  another job still waits for its result.

## 0.9.0 (2026-12-01)

### Added

- **A ticket that holds up a builder is told to hurry.** When a builder has waited two minutes on a ticket that is
  being built (`swairm wait landed:<id>`, `ticket:`, a `free:` file it holds, or a ticket that needs it), that
  ticket's builder gets one `HURRY` message: land what its acceptance lines need now, and file the rest with
  `swairm ticket new --follow-up`. A follow-up waits for its ticket, joins its feature and, while someone waits on
  that ticket, goes into the focus so it starts first once its ticket lands. `hurry_after` sets the two minutes;
  `-1` turns it off.

## 0.8.3 (2026-12-01, not released)

Its release build never started: GitHub had no macOS runner free for it. 0.9.0 includes it.

The 0.8.2 tag has no release: its build failed on a test that ended while a job it started was still running.
0.8.3 is 0.8.2 with that test fixed.

## 0.8.2 (2026-12-01, not released)

### Fixed

- **Links in angle brackets.** A URL written as markdown's autolink, `<http://127.0.0.1:8601>`, in a job's
  description is a link now, without its brackets; it was shown as plain text.

## 0.8.1 (2026-12-01)

### Fixed

- **The board refused the owner's focus** ("focus is the owner's to set") after an update. A new version restarts
  the daemon from the next swairm command, often an agent's, and the daemon kept that agent's identity. It now
  keeps no agent's identity and no directory inside a project on its PATH, and an agent restarts launchd's job
  as it is. A daemon launchd did not start is stopped on a restart, so launchd's own runs.

## 0.8.0 (2026-12-01)

### Added

- **Notifications through Herald.** A question from an agent arrives as a macOS notification you answer from: type
  a reply or click Yes or No. Ticket events, jobs and new waits are notifications too. Each ticket is one thread in
  Notification Center, its questions, messages and alerts included, and each event is told once.
- **Pick your notifications.** In the board's Settings, under Notifications, pick a profile: Quiet (only what is
  for you), Standard (the default: also what needs a look) or Verbose (everything). Custom opens the list of boxes,
  one per kind of notification and ticket priority, each saying what it sends, with Select all, Deselect all and a
  box per group. `swairm config notify_tags=quiet` does the same from the command line.
- **A notification opens what it is about:** the ticket, the job, or the question with its answer box.
- **Job descriptions.** `swairm run --name N --desc "..."` gives a job a description in markdown, shown under the
  job on the board with its links clickable. Change it later with the same command and no command after it, or
  with the job's Describe button.
- **Every setting in one window.** The cog on the board opens all of a repository's settings and this machine's,
  to edit and save.

### Changed

- **One question notification at a time.** A question waits its turn on the machine, and one closed by a stray
  click is shown again quietly, so an answer is never lost.
- `swairm help` shows `done --for MIN`.

## 0.7.0 (2026-12-01)

### Added

- **Merge strategy per repository.** `merge_strategy` in `swairm.json` says how a ticket lands: `squash` (the
  default, one commit per ticket, as before), `rebase` (the ticket's own commits) or `merge` (a merge commit over
  them). Every strategy rebases the ticket onto the base first and only fast-forwards the base.
- **A conflict names who changed the files.** `CONFLICT` adds the tickets (id and title) or commits that changed
  those files on the base, and `swairm ticket show <id>` to read why. It and the builder card say to rebase,
  never to merge the base in.
- **A ticket card opens in a side sheet** with an editor, and the board searches every ticket.
- **A waiting builder's card says what it waits for**, with a button to it.

### Changed

- **Start order.** A red base's fix, a ticket someone waits on, the focus, then
  the rest. A ticket anyone waits on starts first, with what it depends on.
- **CPU and memory are measured as Activity Monitor measures them.**

## 0.6.0 (2026-11-30)

### Added

- **The running command, whole.** An agent's transcript ends with a card for each tool call it is waiting on. A
  shell command is shown in full, not cut to one line, with how long it has run and the CPU, memory and number of
  processes it uses now.

### Changed

- **Closing a transcript.** A click outside the transcript panel closes it, as well as Esc and ×. A click on another
  agent opens that one.

## 0.5.0 (2026-11-30)

### Added

- **Focus.** `swairm focus epic:web-app` builds a feature first: its tickets, and the tickets they wait for, start
  before any other ready ticket. Other work fills a lane only when none of them is ready, so no lane sits idle. A
  focus takes the board's filter groups too, so it can be a label, an area, a type, a milestone or one ticket
  (`label:backend area:ui`, `id:m1-03`). Each focus adds to what is already focused, so several features can go
  first together. Each one ends by itself once its tickets have landed; `swairm focus off epic:web-app` ends one
  sooner, `swairm focus off` ends them all, and `swairm focus` shows them. On the board, a feature's card in Features
  has a Focus button, the filter row has Focus on these, and a ticket has Focus: each adds to the
  focus. A strip under the header lists what is focused, each with its own ×, and Stop focusing; its tickets carry
  a focus pill. Only the owner sets it.

- **A ticket's dates.** Each ticket's file has `dates`: one entry per thing that happened to it, oldest first, with
  its time, what happened (created, modified, started, review, bounced, landed, hold, released, reopened,
  cancelled, updated, messaged) and a note where there is one (the keys changed, the hold reason, the bounce, the
  commit, who sent a message and what it said). They are added as the ticket is saved, so every command that
  changes one records it. A ticket from before starts with the times it already kept. An agent's `ticket show`
  leaves them out. Each date also says who did it: an agent by name (`conductor-12`), the owner, or swairm. What
  swairm does to a ticket without changing its file is dated as well: a builder stopped for its context and the
  ticket going back with what it last said, a new builder taking over a quiet ticket and why, swairm's warnings to
  a builder, a question it asked and the answer, the stuck-work watcher's look and what it found, a focus set or
  ended, including the dependencies it brings into focus.
- **A timeline on each card.** On the board and in Build, a card's dates are dots on its top border, oldest on the
  left, spaced by the log of the time between them with a minimum gap, so a burst of changes stays readable beside
  a gap of days. Hovering a dot shows what happened, when, its note and how long after the one before; an opened
  card lists them all.
- **`swairm ticket search <words>`.** It lists the tickets about some words, best match first, in any state, so an
  agent can see what exists before it writes a ticket: work that has landed or was cancelled is found too. A
  ticket with only some of the words still counts. A word finds its other forms (`tickets`, `landed`) and a longer
  word it begins, is worth more the fewer tickets hold it, and counts for more in the title than in the brief, the
  checks, the scope or the log. A ticket found outside its title is shown with the text around the word. Ten are
  listed unless `--limit N` says otherwise. The planner and conductor cards and the coordinator's prompt say to run
  it before a new ticket.

### Changed

- **Features is a gallery of cards.** Each feature is a card: its name, state, description, how far it is built,
  when it should land and what landed in the last two weeks. A card opens the feature's tickets on the board.
- **A new feature needs a description.** `swairm epic new` refuses a new feature without `--brief`, and a ticket
  can only name a feature that exists: `ticket new`, `import` and `set epic=` refuse a new one and give the
  `epic new` command that makes it.
- **A feature without a description gets one from the Mac's on-device model**, written from its name and its
  tickets' titles. It is written again when a ticket joins the feature, and its card marks it "AI". A description a
  person gives is never replaced. Without Apple Intelligence the card says "No description yet".
- **The board's filters are menus in one sticky row.** Epic, Type, Area and Label are each a menu beside the
  milestone, in place of rows of pills that filled the screen on a big project. A menu ticks values and stays open
  for more, lists every value with the tickets it would show, has a find box when the list is long, and says
  whether its values combine as any one or all. Its button names what is chosen, with an × beside it that clears
  that group without opening the menu. Clear empties every filter and shows all milestones again. The toolbar stays
  under the header as the page scrolls; on a phone it scrolls away with it.

### Fixed

- **The header's CPU and memory count everything a project runs.** A project's share was its agents, what they
  had started and its jobs, found by following each process to its parent. A process whose parent had ended was
  left out (a build a hook started in the background, a browser a test left behind), and so was everything the
  owner ran in the project themselves, so a busy project read at a fraction of what it used. The share now also
  counts every other program working inside the project's folder, with what that started. The table behind CPU
  and Mem lists them as programs, one row per program however many times it runs, with the ticket whose worktree
  it runs in. Under All projects the share is every project's, no longer only what swairm started.

## 0.4.0 (2026-11-30)

### Added

- **Gate modes.** Each project chooses when its full test suite runs by itself: `schedule` (once a day at
  `gate_at`, the default and what it did before), `idle` (when the machine's load is under `gate_load` percent of
  its cores, at most once an hour and at the latest a day after the last run), `every` (after `gate_every`
  landings) or `manual` (only when asked). Set `gate_mode` in `swairm.json`, or pick it on the board: the gate
  control in the header has a menu with the four modes and each one's value, and under All projects it sets every
  project that has a gate. A pick on the board holds until one of those settings is changed. The gate still runs
  only when tickets have landed since its last run, and `swairm gate` and Run gate now work in every mode.
  `swairm status` says when it next runs.
- **`swairm config`.** It lists every setting with the value in effect and where it comes from (its default,
  `swairm.json` or the machine's file), and flags keys in `swairm.json` that swairm does not know. `swairm config
  key=value` sets one, in the right file: `key=` puts the default back, `stuck.job=45` or `env.GOFLAGS=-mod=mod`
  sets one part, and a list takes words separated by commas. A value of the wrong type changes nothing, and one
  that cannot be used is pointed out. The daemon picks up a changed `swairm.json` at its next pass.
- **The limits that were constants are settings.** In `swairm.json`: `stop_context` (an agent is stopped at it,
  default 1.4 x `max_context`), `max_tries` (4), `stop_blocks` (2), `pause_minutes` (5), `review_every` (15),
  `review_batch` (10), `conductor_away` (10), `dir_lock_at` (6), `stuck.investigators` (3) and
  `stuck.investigator_minutes` (15). For the machine, in `~/.swarm/config.json`: `heavy_slots` (3) and
  `board_port` (8770).
- **Machine pill.** The board's header shows CPU, memory and jobs as one control. CPU and Mem chart the last ten
  minutes, the machine's against the project's (or all of swairm's); clicking either opens a table of what makes
  up the project's share, one row per agent or job with its processes, CPU and memory, adding up to the number in
  the pill, and the rest of the machine beside it. Header menus now hang from the part that opened them as one
  joined panel, without a pointer, and do not dim the page. With one open, a click on another part opens that
  part's at once. The daemon samples the machine every 15 seconds for
  it (`GET /api/usage`); memory in use is counted as Activity Monitor counts it.
- **Jobs view.** The board's header has a Jobs button with the number running. It opens a menu under the button,
  in Plan and in Build (also the `j` key, Build's jobs count and a `#jobs` address; a click beside it, its x or
  Escape closes it): every running job (`swairm run`,
  a ticket's checks, the gate) with the ticket or role that started it, how long it has run, its heavy slot or
  place in line, its CPU and memory (the job's process and everything under it), when it last wrote output and
  its command. Sort by time, CPU or memory. Under All projects it lists every project's jobs.
- **Manage jobs on the board.** Each job in the Jobs view has Log (its output, followed live under its row) and Stop
  (after a confirm it ends the job and everything it started, frees its heavy slot, records it, and tells the
  ticket that started it). Restart stops it and starts the same command again under the same name; a wait for
  it waits for the new run.
- `swairm jobs` prints each job's CPU and memory; `swairm jobs --all` lists every repository's jobs.
- **A ticket's own keys.** A ticket is a document: `swairm ticket set <id> key=value` and
  `swairm ticket new --key value` take any key swairm does not read itself (they used to be refused), next to the
  keys a file could always carry. A value that is JSON (a number, `true`, a list) is stored as that, anything else
  as text; `key=` removes it. `ticket show` and the opened card show them, the builder's card names them, and an
  epic keeps its own keys the same way. `ticket set` also takes `read`.
- `deps`, `scope` and `read` in a ticket file may be written `"a,b"`, as `labels` could.

### Changed

- **The agents' prompts are reworded.** The builder, reviewer and planner cards, the standing rule every agent
  the daemon starts is given, and the coordinator's prompt.
  - What a command already prints at that moment came off the cards, and each rule now gives its reason.
  - A reviewer reviews its queue and ends; it no longer waits for more work.
  - The planner card says what a ticket's `model` is, and that a builder sees only its ticket.
  - An agent is told why swairm's blocking commands need an hour's timeout, and to end with its one line and
    nothing after it.
- **`board_port` is a machine setting.** In `swairm.json` it only changed the board link in notifications; the
  daemon, which serves one board for the machine, never read it. It now lives in `~/.swarm/config.json`, and
  `swairm config` flags it when it is left in `swairm.json`.
- **The board's header is redesigned.** It was one run of text that wrapped where the window ended.
  - First row: the project and the Plan/Build switch on the left. On the right, the base's gate as one control
    (its state, the fix ticket and how far that ticket is, and Run gate now), then how many builders run, a
    stepper for the lanes, and Stop. The gate control shows in Build too, and no longer in Build's summary.
  - Second row (Plan only): the views as tabs, and how far the project is: a bar of every ticket by state, with
    the counts beside it.
  - In a narrow window the counts take rows of their own, and under 1560px the gate moves to a card at the end of
    the page. The page has a tab icon.
  - What Run gate now answered shows beside the gate for ten seconds; it used to stay until the page was reloaded.

### Fixed

- **A restart no longer strands a ticket it was starting.** A daemon restarted (by a deploy) between marking a
  ticket building and starting its builder left it building with nobody on it for `stale_minutes` (20), while the
  board said only "no daemon agent on it". The process starting a ticket now marks it until the builder runs; a
  ticket whose mark names a process that is gone, or that is building with no worktree, is started again in the
  next free lane, and the board says its start was cut off. On SIGTERM the daemon finishes what it is doing
  before it exits, so a deploy no longer cuts a start off.
- **Cleared runtime fields stay cleared.** A count of refused `done`s no longer stays after the checks pass.
- `swairm ticket import --replace` keeps what a ticket's agents cost.
- **The board on a phone.** The header scrolls away instead of covering a third of the screen, each filter group
  is one row that scrolls sideways, and the board's columns keep a readable width and scroll sideways. The
  Board, Map and Build views no longer run off the right edge.
- The page no longer jumps sideways when a header menu opens.
- `heavy_alone` never applies to a server, a job whose name `stuck.servers` matches. In 0.3.0 a long-running
  server whose command had one of the words became heavy and held the one-at-a-time place until it was stopped,
  so every other job with that word waited behind it.

## 0.3.0 (2026-11-30)

### Added

- **Stuck work is noticed.** A builder blocked in `swairm run`, `done` or `wait` is alive, so it never went
  stale while its job hung or its wait never ended. The daemon now checks three plain rules on building tickets
  every 30 seconds, with no model: a job running 30 minutes (time queued for a heavy slot does not count), a
  wait of 30 minutes (not for a landing or a job), nothing saved for 60 minutes with no job or wait running.
  - For a ticket that trips a rule it starts a short investigator agent (one tool, a small model, set with
    `agent_models.investigator`). It may only stop a useless, duplicate or hung job or message the builder, and
    ends with `fixed: ...` or `not fixed: ...`.
  - You are notified of what was not fixed, and of a wait for an answer at once, without an agent.
  - What was looked at is left alone for two hours. `swairm status` shows it as `SUSPECT`.
  - The `stuck` setting changes the limits and names jobs that are meant to run for hours (`servers`).
- **`heavy_alone`**: words in `swairm.json`. Jobs and checks whose command has the same word are heavy and run
  one at a time in the repository, for a command that works on data outside its worktree.
- **All projects.** The board has a project menu (each project's lanes, building, review, questions, gate,
  landed) and an All projects board with every project's tickets and agents.
- **More on each card.** Every agent that worked on a ticket, with how each turn ended; CPU and memory charts
  for the running agent; the markdown agents write is rendered.
- **`swairm help config`** lists every `swairm.json` key.

### Changed

- A card's CPU and memory now cover the agent, everything it started and its ticket's running jobs. Before, they
  showed only the agent's own process, so a heavy build did not appear.
- A wait asked again after its deadline keeps the time it first began, so `status` shows how long a builder has
  really waited.
- A `swairm save` without a note counts as progress.
- The planner card splits a long investigation into a notes-only ticket and small fix tickets.
- Times under 10 hours keep their minutes (1h41).
- `make deploy` signs the binary with the machine's code-signing identity, so macOS keeps its privacy answers
  across rebuilds.

### Fixed

- swairm resolves its own path through links, so the link agents use to find it can never point at itself.

### Removed

- The one-time migration from the older script kit.

## 0.2.0 (2026-11-30)

### Changed

- At most three heavy jobs run on the machine at once, whatever the load. Builders are no longer held back by
  the machine's load.
- A free heavy slot goes to the waiting repository that holds the fewest; none is kept for a repository that is
  not waiting.
- Checks queue for a heavy slot only when the repository says so (`heavy_checks`). No build tools or test
  runners are built in.
- A red gate's fix ticket reruns only the tests that failed, found by the repository's own `gate_rerun` patterns.
- Daemon agents load only the tools they use (Bash, Read, Edit, Write) and no MCP servers, which cuts the
  context each one starts with.
- Role cards: a check tests only the ticket's own changes, and builders do not run the whole suite by hand.

### Added

- Board: a "Run gate now" button.
- Website: screenshots open in a lightbox.

## 0.1.0 (2026-11-30)

The first public release: tickets, parallel builders in their own git worktrees, verified landing, messages and
questions, blocking waits, jobs with machine-wide heavy slots, the daily gate, the machine daemon and its
supervisor loop, and the live board.
