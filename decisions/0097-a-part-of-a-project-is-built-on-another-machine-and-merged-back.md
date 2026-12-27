---
date: 2026-12-26
---

# A part of a project is built on another machine and merged back

Status: Accepted. Supersedes the rule of
[0090](0090-a-project-is-built-on-another-machine.md) that a project is built on one machine at a time, never part
of one.

## Context

Since 0090 a second machine takes whole projects. A large project does not gain from that: it stays on one machine,
and there most of its lanes sit empty, because its ready tickets wait for files that tickets being built own. More
lanes do not help. A second machine that shared the first one's tickets and file locks, the idea 0090 put off,
would wait for the same files, and every builder command would cross the network.

The owner's words: "rather than just working on multiple tickets, which are generally constrained by file
dependencies, it should actually allow building entire blocks of code across different machines and then a fable
(configurable through settings) agent will do the merge, which may have conflicts, but that's why we use fable with
context of all the changes on both machines".

## Decision

Some of a project's tickets, a **part**, are built on a paired machine on a line of their own: that machine's copy
of the base branch, which leaves the base when the part is sent. No file lock, ticket or command is shared between
the machines meanwhile. When the part is built, its line is merged into the base by a **merge ticket**, whose agent
runs on the model the repository sets. Below, "home" is the machine that keeps the project.

### Sending a part

- `swairm send <machine> <terms>` sends a part; the terms pick tickets as `focus` does (`epic:`, `label:`, `type:`,
  `area:`, `milestone:`, `id:`). Without terms it moves the whole project, as before. Only the owner sends one, or
  the supervisor for a repository that sets `spread`.
- The part is the tickets the terms match that are ready, waiting, on hold or being built, and the unfinished
  tickets they wait for. A ticket in review stays home. The send is refused when a ticket of the part waits for
  one that is in review at home: nothing that lands on the base after the part left reaches its line.
- A ticket of the part that is being built is stopped as a move stops it: its work is committed on its branch and
  the next builder takes it up there.
- What goes: the part's tickets and their branches, the landed tickets they wait for (to read), the features they
  name, the messages their tickets have not read, their open questions, and the base's commits. A repository needs
  `init` (decision 0092), and the machine a swairm that builds parts (its `hello` says so).
- At home each ticket of the part is in a new state, `away`, with the machine's name (`on`) and its state there as
  last seen (`there`). An away ticket owns no file, is never started or taken over, and a ticket that waits for it
  keeps waiting. Its worktree is retired and its locks are dropped.
- A part has a name, which the send's line, the events, `status` and its merge ticket's title use: `feature <id>` for
  one the supervisor spread, its terms for one sent by hand.
- A machine builds one part of a project at a time. A second send to it is refused until the first is merged, and
  so is moving the whole project while a part is out.
- **Numbers.** Tickets, questions and messages made on the machine that builds the part are numbered from a block
  of 10,000 numbers above every counter of the project, a new block for each part sent, and home's own counters
  step over the blocks given out. So an id or a question number means one thing on both machines.

### While it is out

- The machine that builds the part is a complete swairm for it, as for a whole project: its own supervisor,
  worktrees, file locks, jobs, heavy slots, gate and Claude login. The project is a guest there (0090): what its
  agents need of the owner is kept for home and told there, and an answer goes back. It runs `init` first. Its
  lanes are set when the part is sent: the `spread` value for that machine, else what that machine last ran the
  project with, else the lanes its agents ran with at home. Its agents are on or off there as they were at home
  when the part was sent.
- Home goes on building every other ticket on the base.
- Every 15 seconds home asks that machine for its line's tip, its notifications and its tickets as they are. Home
  keeps the line's commits (`refs/swairm/part/<machine>`), so a merge can start while that machine is off, and
  copies each ticket's record: `there` is its state there, and a ticket filed there (a follow-up, a red line's fix)
  appears at home as `away`.
- A command run at home that names an away ticket (`ticket show`, `ticket set`, `msg`, `answer`) runs on the
  machine that builds it. `swairm status` and the board show the part: its tickets with the machine's name and
  their state there, the builders there, how far the two lines are apart, and when that machine last answered.
- Neither machine waits for the other. While one is off, the other builds what it holds and shows what it last saw.

### Coming home

- A part comes home when nothing of it can go on there (no ticket is ready, being built or in review, and no agent
  of the project runs), or when the owner says `swairm send here` in the project's folder at home.
- It comes home as a project moves (pack, stage, release, start), so it is never live on both machines and never
  lost. That machine stops the project's agents, commits what they had not saved, and hands back every ticket, the
  unfinished tickets' branches, their messages and questions, and the line's commits. After that it builds nothing
  of the project; its checkout keeps the line and takes the base when something is next sent to it.
- At home a ticket that landed there stays `away`, shown as landed on that machine, until the merge has landed. An
  unfinished one is home's again in the state it had, waiting for the merge ticket: its branch is built on the
  line.
- `swairm send here <machine> --lost` takes a part back from a machine that is gone for good: what home fetched of
  its line is merged, and every other ticket is home's again as it was last seen.

### The merge ticket

- With the part home, swairm files `merge-N`: type `merge`, priority 1, `merges` holding the line's tip, `model`
  from `agent_models.merger` (default `fable`), `effort_level` `high`. Its context limit is the repository's
  `type_context.merge`, as for any type. It starts before any other ready ticket but a red base's fix.
- Its brief is the context of both sides: the tickets that landed on the line and the ones that landed on the base
  since the part left, each with its title and its builder's last note, the files both sides changed, and how to
  read more (`swairm ticket show <id>`, `git log -p <fork>..<side> -- <file>`).
- `swairm start` gives it a worktree on a branch at the base with the merge begun (`git merge --no-ff --no-commit`).
  A merge without conflicts is committed there; one with conflicts is left for the builder, whose card names the
  files.
- A merge ticket owns no file, takes no lock and waits for none. `save` and `done` bring a base that moved in by
  merging it, never by rebasing. `done` runs its checks: no conflict marker is left, and the repository's
  `merge_check` command when it sets one. Checks that passed still count when the base moved only in files the
  line does not change.
- It lands as one merge commit with two parents, the base as it is and the line's tip, whatever `merge_strategy`
  says, and only when the line's tip is in what the builder built. The base moves from the commit the landing was
  built on (0078). The rules for a ticket's own paths (0078) and for a conflict's resolution (0079) do not apply to
  it: it changes what the part changed.
- **No agent for a clean merge.** When the merge has no conflict, swairm starts it, runs its checks and lands it
  itself. An agent is started only for a conflict or a check that fails.
- When it lands, each ticket that landed on the line is landed at home with the commit it has there, the gate
  counts them as landings, what waited for them can start, and the owner is told.

### Spreading by itself

- `spread` in `swairm.json` names the machines the project's features may be built on, each with its builder
  lanes there: `{"<machine>": 6}`. `spread_min` (default 5) is the fewest tickets worth sending.
- On every pass, before it fills the lanes at home, the supervisor looks at each machine named that is paired,
  answers and builds no part of the project, none waiting for its merge either. So a feature that has just become
  startable goes whole; while it is being sent, no lane at home starts one of its tickets.
- It takes each feature's tickets that are ready or waiting, leaves out those that someone waits for and those the
  owner's focus puts first (the owner wants them landed first, and a part lands only with its merge), drops
  every one that waits for an unfinished ticket outside that set, and sends the largest set left when it has at least `spread_min` tickets. It says so in the events and tells the owner.
- That choice is a plain rule, not a judgement of which feature gains most. The owner sends another part with
  `swairm send`.

## Consequences

- One project uses both machines, and a part's tickets never wait for a file a ticket on the other machine owns.
- The price is paid at the end: the merge can conflict in many files, and the merge ticket's agent costs tokens on
  the repository's most capable model. A longer part makes a larger merge.
- A ticket on the base that waits for a ticket of the part waits until the merge has landed, and nothing that lands
  on the base after the part left reaches the part before the merge.
- A clean merge is tested by `merge_check` and afterwards by the gate, not read by anyone.
- Both machines need a release that builds parts. What machines say to each other for a whole project is unchanged
  (`peerProto` stays), so a project already built elsewhere is followed across the update.
- Check logs, job logs and transcripts stay on the machine that made them, as in 0090.

## Considered options

- A part on a line of its own, merged by a ticket. Chosen: each machine stays a complete swairm working on files in its own state directory, as in 0090, and file locks stop mattering between the machines, which is what held the project back.
- Lend builder lanes: both machines build tickets against one set of tickets and locks, kept at home. Rejected: the second machine's builders wait for the same files, every builder command crosses the network, and a home machine that sleeps stops them all.
- Bring the base into the part's line every few landings, to keep the final merge small. Put off: each time could need the merge agent, and the owner chose one larger merge at the end.
- A merger agent that is not a ticket, as an answerer is. Rejected: a ticket already has a worktree, a card, checks, tries, a hold, a cost and a place on the board.
- Rebase the line's commits onto the base. Rejected: the same conflict comes back for each commit, and the commits that were tested are rewritten.
- Squash the line into one commit. Rejected: the base would lose each ticket's commit, which a later conflict names, and the other machine's line could not move forward to the base.
- An agent for every merge. Rejected: a merge without conflicts needs no judgement, and its checks and the gate test it.
- A machine's letter in the ids made there. Rejected: questions and messages are plain numbers in every command; a block of numbers covers tickets too.
- Pick the feature to spread with a model. Rejected: the supervisor spends no tokens (0005), and the owner can send any part by hand.
