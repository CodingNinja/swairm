---
type: proposal
---

# Ideas

What is not in swairm yet. [PLAN.md](PLAN.md) is the scope, and an idea comes in only when a real project needs it
([decision 0002](decisions/0002-a-feature-goes-in-only-when-a-real-project-needs-it.md)). Each item is one idea:
its name, what it is, the evidence for it, and when to look at it again. What was decided against is under "Out of
scope" in PLAN.md.

## Deferred: kit features with no home yet

From the first two migrations (2026-11-29). Add one only when a repository's agents need it.

- Protected paths and regenerate: `protected` paths (contracts/** only by tickets of type contract) and
  `regenerate` (re-run a lockfile tool after landing). For now the rules go in `brief_common` and lockfiles in
  `shared`. Revisit when a repository's agents need it.
- Clean on land and a per-ticket gate: `clean_on_land`, and a `gate` key on a ticket, which is kept as an unknown
  field that nothing runs. Revisit when a repository's agents need it.
- A heavy-slot wrapper for Makefile recipes: `swairm run --heavy` is a job, not a transparent wrapper. With it,
  `wait job:N --until '<regex>'` and a status for one job. Revisit when a repository's agents need it.
- A Mac UI-test screen guard: an idle check, keep the app in front, rerun. Repositories do this with their own
  scripts for now. Revisit when a repository's agents need it.

## Deferred: watchers, warnings and shared builds

- A note when a new ticket looks like one that exists: `ticket new` and `ticket import` would run `ticket search`
  on each new title and name a close ticket in any state. Asked for on 2026-11-30 as a command agents run
  themselves; the planner and conductor cards and the coordinator's prompt tell them to. Revisit when the same
  work is ticketed twice anyway.
- Watcher agents: a roaming senior, architect or token reviewer, asked for on 2026-11-29. A role card plus a
  trigger (every N landings, or a schedule) in `swairm.json`, started by the daemon as a short shift like the
  coordinator, whose only output is tickets and messages. They were cut from the kit because process roles spent
  55-81 % of their calls on coordination. Revisit when a real project shows a problem the checks and the gate miss.
- Warn on a direct commit to the base while a ticket is in its final checks: on 2026-11-29 docs-only commits on
  the base kept making a fix's passing result stale. The cause was then removed (a pass survives a rebase that
  touched only other files). Revisit if a commit that does overlap keeps restarting someone's checks.
- Share build outputs between worktrees: every worktree builds its own `.venv`, `node_modules` and a ~1.5 GB
  clean Swift `.build` (2026-11-30). Load went to 142 on 10 cores and fseventsd to 136% CPU. Reuse one `.venv` and
  `node_modules` while the lockfiles are unchanged, and point Swift builds at a shared cache. Maybe put worktrees
  on their own APFS volume with `.fseventsd/no_log`. Measure the CPU saved first.

- Hurry more than decisions 0043 and 0050 cover: an awaited ticket in review (its reviewer goes first), and letting
  a hurried builder hand an acceptance line to its follow-up, with the waiter's say. Revisit when a lane is seen
  held that way.

## Deferred: seen once since the migration

From the investigation of 2026-11-30; tickets tok-01/02, gate-01..05 and stall-01/02 took the rest. One line of
evidence each. Build one only when it shows up again.

- Oldest waiter first for a freed file: `wait free:<file>` goes to whoever polls first, not who waited longest.
  One builder waited 18 min for a file, another landed, and a third took the lock first (2026-11-29 23:58). The
  records in waits/*.json have Since.
- Hand over earlier or later than 150k context. Measured 2026-12-22 over a week of builder runs (1,437): a third
  of the runs on the larger model reach the limit, every day and on two versions of it (204 of 620, 45 of 137).
  Priced from the runs' own usage, the next builder cost less than carrying on would have on the older version,
  which needed about 40 calls for what was left ($412 against $472 to $612), and the same on the newer, which
  needs about 12 ($43 against $40 to $55). With four times the room (decision 0080) none of the newer version's
  41 next builders reached its limit again. So 150k stays. Unmeasured: what a lower max_context costs in
  hand-overs. Look again when the price of reading the cache or the calls a run takes change.
- The rest of a builder's start: its two main instruction files are now shared (decision 0084). Still stored by
  every builder: the instruction files left to Claude Code (rules, `.claude/CLAUDE.md`, a file that pulls in
  another, a folder above the repository), about 1.5k tokens of working-directory and account notes, and the card.
  Revisit when a repository keeps most of its instructions in files swairm leaves alone.
- Warn before the disk fills: when free space is under some GB, tell the owner and pause launching. 21 agent runs
  hit ENOSPC on 2026-11-30 05:17-05:33. stall-02 removes landed worktrees; nothing warns.
- The board's lanes control logs every click: 71 LANES events in one repository, 13 in one minute
  (2026-11-30 09:15).
- Killed builders leave no cost: about 15 builder runs ended with no result line (exit -1, $0.00) in 20 h. Why
  each was stopped is not recorded anywhere.
- Park a builder on a long job: `swairm save --after job:N` ends the agent and the daemon restarts the ticket when
  the job ends, instead of a builder holding its context through a 30-minute suite (2026-11-30). Revisit once the
  55-minute waits (fixed 2026-11-30) have been seen under load.
- Gate every few hours: a gate mode that runs the full suite at a fixed interval, or at several times a day,
  beside schedule, idle, every and manual. Nothing asked for it when the modes were added. Revisit when a
  repository needs its base tested more often than daily on a machine that is rarely quiet.
- Raise a short timeout on swairm's blocking commands with a hook, not a rule: a hook that runs before a tool call
  could set the timeout of `swairm wait`, `run` and `done` to an hour, where the prompt only asks for it. 65 of 251
  builder runs gave less (2026-11-30). Revisit if the reworded rule leaves that count high.
- Check a ticket's `model` before an agent starts: of 1,577 tickets, 1,532 name a model and 15 carried a word that
  is not one (standard, easy, extreme). The value goes to the agent command as it is, and an agent that dies at
  once pauses launching. All 15 were cancelled before they started. Revisit when an agent dies on a bad model name.
- A default effort level per kind of agent (`agent_efforts`, beside `agent_models`): left out when a ticket got its
  own `effort_level`, which the owner wanted direct (decision 0082). Revisit when a repository wants every builder
  at one level. A setting's name is at most 14 characters: `swairm help config`'s table is read by column.
- Refuse a question to a role nobody plays: 1 of 99 questions went to "architect" and nobody was told
  (2026-11-30). `swairm ask` takes any name.
- Say when Claude Code does not trust a repository's folder: it loads a repository's `CLAUDE.md` only in a folder
  it has been told to trust, also when run with `-p`, and says nothing when it leaves the file out. Found in a
  test on 2026-12-22: a scratch repository outside a trusted folder got only the user's file. Since decision 0084
  a builder gets the file anyway; a reviewer, an answerer and a coordinator do not. Every registered repository
  with an instruction file was trusted that day. A health finding could say so (`.claude.json` records it per
  folder, and a trusted folder above counts). Revisit when a repository's agents run in a folder nobody opened.
- What a SessionStart hook prints is stored by every agent: a hook of the user's own tools runs in each agent the
  daemon starts, and its output lands after the card, about 0.6k tokens in every builder's start (2026-12-22),
  some of it about tools the agent was started without (no MCP servers unless `agent_mcp`). A health finding
  could name it, or agents could start without those hooks. Revisit when it shows up in a repository's costs.

## Ideas

- Start more small tickets than there are lanes when the machine is quiet: tickets with a short `effort` and a
  `light` weight (decision 0058) could start beside the full lanes while the load is low, up to a limit, to raise
  throughput. Needs planners to fill the two keys first, and the activity log (decision 0057) to check the guesses
  against the time agents really took. Asked for 2026-12-01.
- Chat with an agent from the board: grow `swairm ask` into a conversation. An agent can ask to start one: the
  board shows the request, the owner clicks a button and a modal opens with a plain chat with that agent, going
  back and forth until either side ends it. The owner can also open a chat with any agent working on a ticket,
  unasked, for questions too big for one line. Asked for 2026-12-04; look again when a one-line answer is not
  enough for a real question.
- Keep a part's merge small: bring the base into a part's line every few landings while it is out, instead of one
  merge when it comes home (decision 0097 put this off: each time could need the merge agent). Revisit when a
  merge ticket has been too large for its agent.
- Add tickets to a part that is out, and more than one part of a project on a machine: today a second send to a
  machine waits until its first part is merged (decision 0097). Revisit when a machine has sat idle with a part's
  last tickets while other features waited.
- Run jobs on a paired machine (decision 0090 has the pairing and the link): agents, tickets and landing
  stay where they are, and a job whose result is only its exit code and log (a ticket's checks, a builder's test
  run) runs on another machine's daemon. A repository opts in with words in its `swairm.json`, as `heavy_checks`
  does; every other job stays local, since what a job writes does not come back. The other machine keeps a
  worktree for the ticket and is sent the commit, plus the uncommitted changes as a throwaway commit, by git, not
  an archive of the worktree: only the changes travel and its environment and caches stay warm
  (`worktree_reset` sets them up). The log streams back, `swairm wait job:` and the board work as now, and a
  machine that cannot be reached means the job runs locally. Adds no agents, so no plan usage. A ticket's checks
  are the first slice: they already run against a commit. Asked for 2026-12-06.
- Update a paired machine's swairm from this one: `swairm machines update <name>` would send this binary to a
  paired machine of the same kind and restart its daemon. Seen 2026-12-23: after two machines were paired, a
  deploy on one left the other on the older build, and two whose builds speak different versions of the link
  cannot move a project (decision 0090). Revisit when a second build has had to be copied over by hand: by
  2026-12-27 it had been, at least five times.
- A build made with `go install` says its version: today it says `swairm dev`, because the version is set only
  by the Makefile's build flags. `runtime/debug.ReadBuildInfo` holds the module's version for such a build
  (`v0.22.0`). Seen 2026-12-27 while checking a release: `swairm version`, the daemon's record and what a paired
  machine shows for it would all say `dev`. `swairm install` restarts the daemon whatever the version, so an
  upgrade still takes effect.
- Make the tests faster: they take seven to eight minutes on a quiet machine and over nine on a busy one, nearly
  all of it in `internal/app`, whose tests drive real git repositories one after another. Seen 2026-12-27, when a
  busy machine failed `make check` at Go's own deadline of ten minutes with no test failing; the Makefile gives
  them twenty since. For the performance pass: find the slowest tests (`go test -json`), and see which can run
  side by side (`t.Parallel`) or share a repository.

## Open questions

- Role card size: can the cards go back under 1.5 KB? Asked 2026-11-30. The limit was 1.5 KB and three cards were
  over it, so it is 2 KB now ([decision 0009](decisions/0009-four-short-role-cards.md)), kept by a test that fails
  a card over 2,100 bytes. After the rewrite of 2026-11-30: builder 2,047 bytes, planner 2,083, conductor 1,617,
  reviewer 1,305.
  - The rewrite went line by line. What a command's own output already says at that moment came off the cards
    (what to do on `BUSY`, `NOT DONE`, `CONFLICT`, `RUNNING`), and the room went to the reason behind each rule and
    to what no output can say. So the cards did not get smaller.
  - An agent gets its card at every start (the daemon puts it in a Claude agent's system prompt; a session reads
    it with `swairm role`), so each byte is paid once per start. Builders start most, so cut that card first.
  - Then decide the limit again, and add a test that warns when a card is over it.
- The builder card's line on Edit and Read: keep it? Measured again on 2026-12-06 from 1,049 builder runs before
  2026-12-01 and 817 after. The rewrite of 2026-11-30 worked where a rule carries its reason: text after the end
  line fell from 278 runs to 8, a timeout under an hour on `swairm wait`, `run` or `done` from 219 of 977 runs to
  21 of 759, reviewers waiting after their queue from 13 of 126 to 1 of 135. The line "Edit with Edit/Write, read
  with Read" (2026-12-01) changed nothing: builders made 93.0% of their tool calls through Bash before and 95.1%
  after, and 85% of their file changes are still a script.
  - It costs less than it looked: a script edit holds 3 replacements (the median) at about 564 characters each,
    an Edit call one at about 735, and a read through `sed -n` returns less than a whole-file Read.
  - What is worse through Bash is how often it fails: `sed -i` 9% of calls, a heredoc write 5%, a script edit
    2.7%, Edit 0.7%.
  - Drop the line (63 bytes of a card that is 2,008 of its 2,100), or replace it with one about `sed -i`.
- Several Claude accounts, switching when one is spent: may swairm start each agent under one of several accounts
  and move on when one hits its usage limit? Asked 2026-12-12; spike stopped at the terms on 2026-12-13, so nothing
  was built or tested and no follow-up tickets were filed. The terms say no, or at best leave it unclear:
  - The Usage Policy ("Do Not Abuse Our Platform") bars creating multiple accounts to "circumvent product
    guardrails", and bars intentionally bypassing "capabilities, restrictions, or guardrails established within our
    products". A plan's usage limit is such a restriction.
  - Claude Code's legal page: plan usage limits "assume ordinary, individual usage of Claude Code and the Agent
    SDK", and OAuth sign-in is for "ordinary use"; developers building on the Agent SDK should use an API key.
  - The Consumer Terms bar "bypassing any of our systems or protective measures" and sharing an account.
  - The allowed ways to keep working past a limit: wait for the reset (decision 0076 does that), raise the plan or
    buy extra usage, or run agents on an API key, which is billed per token and has no plan limit.
  - Look again only if Anthropic says in writing that one person may rotate their own accounts this way. Until
    then, decision 0076's per-account record serves an owner who switches accounts by hand, nothing more.
- A part that is out: should a change of `spread` reach it? Asked 2026-12-27. The number of builders a part is
  built with is set when it is sent
  ([decision 0097](decisions/0097-a-part-of-a-project-is-built-on-another-machine-and-merged-back.md)): the
  `spread` value for that machine, else the lanes the project runs with at home. Seen once: a part was sent by
  hand, `spread` was set afterwards, and the part kept the larger number it had left with.
  - Today it changes only on the machine that builds the part: `swairm conduct on --lanes N` in the project's
    folder there, or the lanes control of that machine's board.
  - To decide: whether home's supervisor passes a changed `spread` value on with its next look, and whether home
    can set a part's lanes at all. Either one changes how many agents run on the other machine without anyone
    there asking for it.
- Remote Control: is the hello still needed? Asked 2026-12-27. `swairm rc`, `swairm doctor`, the board and the
  README ask the owner to open the session once and say hello before the phone can be told of questions. Seen
  once with Claude Code 2.1.358: after a restart the server's first session connected by itself, watched within a
  minute and took what was queued, with nobody opening it. If that holds for a first start and for every restart,
  the step and its warnings can go; if it depends on the version of Claude Code, they stay for the older ones.
