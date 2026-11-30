# Moving your repository to the new swairm

For the conductor session of each repository that used the old swairm kit (bash and Python scripts in
`~/.claude/skills/swairm/kit`). The kit is being removed completely; nothing of it stays. Do these steps once, in
your repository's main checkout, in order. They take about 15 minutes. Tell swairm-28 when you are done.

## What is different

- **One program, `swairm`**, and one background daemon per machine (launchd, `com.swairm.daemon`). Nothing is
  installed into your repository.
- **Nobody runs rounds or on-call agents any more.** The daemon starts a fresh builder for every ticket whose deps
  have landed, a reviewer when tickets wait for review, and a short coordinator shift when messages or questions
  arrive. Each agent is wrapped up at 150k context. Do not start workflow rounds, `oncall` loops or builder agents.
- **Tickets live in `.git/swarm/`**, not in committed files. Any session adds work with `swairm ticket new` or
  `swairm ticket import <file>`; it gets picked up by itself.
- **Four roles** instead of ten: builder, reviewer, conductor, planner (`swairm role <name>`). The PM, architect,
  senior, git, QA and steward roles are gone: the conductor shift and the reviewer cover them, and builders fix
  their own conflicts.
- **The board** for every repository is at http://127.0.0.1:8770 (the old one on 8767 is gone). The owner answers
  questions there.

## Before you start

1. Your swarm is paused and no builder of yours is still running. Check that nothing of the kit runs in your
   repository: `ps aux | grep 'swairm/kit' | grep -v grep` prints nothing for your repo. The kit's job
   supervisors hide from that (they show as `Python -`); `swairm migrate` lists any still alive and refuses to
   run until they are stopped.
2. Stop your loops and timers (any `/loop`, cron or workflow that starts rounds or on-call agents). They would
   call commands that no longer exist.

## Steps

0. **Keep agents off until step 7:** `swairm conduct off`. Creating a ticket turns agents on by itself, so do
   this first.
1. **Look first:** `swairm migrate --dry-run`. It reads the kit's state with the kit's own code and prints how
   many tickets are landed, open, on hold and cancelled, and the open questions. Check the numbers look right.
2. **Migrate:** `swairm migrate`. It copies every ticket with its exact state into `.git/swarm/`, carries open
   questions over (questions to `po` go to `human`, to pm, architect, senior or git go to `conductor`), keeps the
   worktrees of unfinished tickets (the next builder resumes them), removes the kit's commit hook, its gate
   checkouts and its marker files (`.agent-task`, `.agent-scope`, `.agent-ask`, `.land.log`), and moves the kit's
   state to `.git/swairm-kit-old` as a backup. Ticket tiers become models: easy haiku, standard sonnet, hard and
   extreme opus. Hold reasons and the last failed attempt become notes in the ticket log. It also deletes the
   kit's job dirs and other leftovers in `.git` (`agent-jobs`, also per worktree, `agent-inbox`, `agent-pause`, `agent-red`, `land-*.first.log`),
   and lists open tickets whose briefs still name old commands or roles: rewrite those.
3. **Check:** `swairm status`, `swairm ticket list`, `swairm inbox --as conductor`, and the board. Fix anything
   wrong with `swairm ticket set <id> key=value` (for example `state=hold`, `priority=1`, `deps=a,b`).
4. **Settings:** `migrate` wrote a suggested `swairm.json` to `.git/swarm/swairm.json.new` with the kit-only keys
   dropped. Review it and replace your `swairm.json` with it. The new keys are: `gate` (the full test command,
   run on the base every few landings), `shared` (globs never locked, such as lockfiles), `brief_common` and
   `know_cmd` (shown on every builder's card), `lanes`, `agent_models`, `max_context`, `stale_minutes`, `base`.
5. **Remove the kit from your repository** and commit, in one commit:
   - `tickets/` and the kit's plan files (`design/plans/*.json` or your `plans_dir`): tickets now live in
     `.git/swarm`. Run `swairm ticket export <dir>` first only if you want a copy.
   - Anything the kit installed: `.workflows/marathon.js` and other kit workflow scripts, `tools/agents/`
     forwarders, kit notes in `docs/`.
   - `handoffs/`: keep the handoff of a ticket that has not landed (its log says "read handoffs/<id>.md first");
     delete the rest. New work keeps its notes in the ticket (`swairm save "..."`).
   - `CLAUDE.md`, `AGENTS.md` and other agent notes: replace old commands using the table below, remove the old
     role names, and say "Use swairm (the skill explains it)". Keep your project's own rules.
6. **Tidy:** `swairm doctor --fix` removes worktrees of landed tickets and stale claims. Old kit branches of
   landed tickets can go too: `git branch --merged <base> | grep / | xargs git branch -d`.
7. **Turn agents on:** `swairm conduct on --lanes N`. Start small (3 to 5 lanes): every lane is one builder
   agent at a time. The daemon starts building at once; watch it on the board or with `swairm status`.
8. **Report** to swairm-28: the migrate line, anything that looked wrong, and that agents are on.
9. **A day later**, once things run normally: `swairm migrate --finish` deletes the backup in
   `.git/swairm-kit-old`. After every repository has finished, swairm-28 deletes the kit itself.

## Old command, new command

| Old kit | New |
| --- | --- |
| `task-start <id>` | `start <id>` (or `start --next`); the daemon does this for its builders |
| `checkpoint "did" "next"` | `save "did; next: ..."` |
| `sync`, `sync --continue` | `save` rebases when it can; on a conflict use plain git (`git rebase <base>`, resolve, `git rebase --continue`) |
| `task-submit` | `done "summary"`: runs the checks, then lands or goes to review |
| `task-verify`, `task-verdict`, `review` | `review <id>`, `review <id> accept`, `review <id> bounce "why"` |
| `task-land`, `gate-full` | landing happens in `done`/`review accept`; `gate` runs the full test on the base (also by itself every few landings) |
| `ask --to <role> "q"` | `ask <role> "q"` (`ask human "q" --default "x"` for the owner) |
| `answer`, `msg`, `inbox` | the same (`msg <ticket\|role\|all\|human\|owner:<path>> "text"`) |
| `oncall <role>` | not needed: the daemon starts agents when there is work; a session waits with `wait --as <role>` |
| `ticket wait <ids>` | `wait landed:<id> ...` |
| `job start/wait`, `slot run` | `run [--heavy] [--bg] --name N -- <cmd>`, then `wait job:N` |
| `lock wait <path>` | `wait free:<path>` |
| `tell --pause` / `--resume` | `conduct off` / `conduct on` |
| `checkin`, `status`, `ticket stats` | `status` |
| `ticket new/import/show/list/set` | the same; `import` also reads the kit's ticket and plan files |
| `decide` | write decisions in your repository's own decisions folder |
| `grant`, `scope`, `screen`, `quiet`, `env`, `deps-link`, `peek`, `steward-digest`, `backup`, `prune`, `reap`, `clean-caches`, `workflow`, `stubs`, `warnings`, `config`, `selftest` | gone. Ports are on the ticket card; `doctor --fix` tidies; costs are on the board |

## The conductor from now on

Your session is the owner's front desk, not the engine: answer the owner from `swairm status` and the board, add
or change tickets, and handle what `swairm inbox --as conductor` shows. You hold no state; the owner can close you
at any time. `swairm role conductor` has the rest.

## If something is wrong

- `swairm daemon --status`; its log is `~/.swarm/daemon.log`. Each agent's log is in `.git/swarm/agents/`.
- A ticket stuck in building: `swairm status` shows it as STALE; `swairm doctor --fix` returns it to ready.
- A ticket put on hold after four agents stopped without finishing it: split or rewrite it, then
  `swairm ticket set <id> state=open`.
- Migrated the wrong thing: the kit's state is untouched in `.git/swairm-kit-old` until `migrate --finish`.
  Tell swairm-28 before doing anything by hand.
