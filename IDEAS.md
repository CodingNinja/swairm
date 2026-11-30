
## From the first two migrations, 2026-11-29

Kit features with no home yet. Add one only when a repository's agents need it:
- `protected` paths (contracts/** only by tickets of type contract) and `regenerate` (re-run a lockfile tool
  after landing). For now: rules in `brief_common`, lockfiles in `shared`.
- `clean_on_land`; a per-ticket `gate` (kept as an unknown field, nothing runs it).
- A ticket `type` flag on `ticket new` / key on `ticket set` (kept as an unknown field).
- A transparent heavy-slot wrapper for Makefile recipes (`swairm run --heavy` is a job, not a wrapper), and
  `wait job:N --until '<regex>'` and `job status`.
- A Mac UI-test screen guard (idle check, keep the app in front, rerun): repo scripts for now.

## Watcher agents (asked 2026-11-29)

A roaming senior, architect or token reviewer: a role card plus a trigger (every N landings, or a schedule) in
`swairm.json`, started by the daemon as a short shift like the coordinator, whose only output is tickets and
messages. Cut from the kit because process roles spent 55-81 % of their calls on coordination; add one only when a
real project shows a problem the checks and the gate miss.

Warn on a direct commit to the base while a ticket is in its final checks (2026-11-29: docs-only commits
on master kept making a fix's passing result stale). 06d62bf removed the cause (a pass survives a rebase that
touched only other files), so add the warning only if a commit that does overlap keeps restarting someone's checks.

Share build outputs between worktrees (2026-11-30): every worktree builds its own
`.venv`, `node_modules` and a ~1.5 GB clean Swift `.build`. Load went to 142 on 10 cores and fseventsd to 136% CPU.
Reuse one `.venv`/`node_modules` while the lockfiles are unchanged, and point Swift builds at a shared cache.
Maybe put worktrees on their own APFS volume with `.fseventsd/no_log` (measure the CPU saved first).

## From the since-migration investigation (2026-11-30; tickets tok-01/02, gate-01..05, stall-01/02 took the rest)

One line of evidence each; build one only when it shows up again:
- `wait free:<file>` goes to whoever polls first, not who waited longest: one builder waited 18 min for a file,
  another landed, and a third took the lock first (2026-11-29 23:58). Oldest waiter first (waits/*.json has Since).
- Hand over earlier than 150k context: 7 builder runs reached WRAP UP (pf-08, pf-10, pf-10b, pf-11, fp-40c, bg-04,
  e10-25) and read about 43M tokens, 9% of all builder tokens. Unmeasured: what a lower max_context costs in handovers.
- The 9k an agent still starts with after tok-01 (system prompt, CLAUDE.md files, skills list, SessionStart hooks):
  measure before cutting. `--exclude-dynamic-system-prompt-sections` shared only 1.7k more cache between worktrees;
  `--disable-slash-commands` made the start bigger (43k), `--bare` drops the login.
- Warn before the disk fills (free space under some GB: tell the owner, pause launching): 21 agent runs hit ENOSPC
  on 2026-11-30 05:17-05:33. stall-02 removes landed worktrees; nothing warns.
- The board's lanes control logs every click: 71 LANES events in one repository, 13 in one minute (2026-11-30 09:15).
- Killed builders leave no cost: about 15 builder runs ended with no result line (exit -1, $0.00) in 20 h; why each
  was stopped is not recorded anywhere.
- Park a builder on a long job: `swairm save --after job:N` ends the agent and the daemon restarts the ticket
  when the job ends, instead of a builder holding its context through a 30-minute suite (2026-11-30).
  Wait first for how the 55-minute waits (fixed 2026-11-30) do under load.

## Role card size (asked 2026-11-30)

Investigate why the role cards are as big as they are, and how to cut them. The limit was 1.5 KB and three cards
were over it, so it is 2 KB now: builder 2,098 bytes, planner 2,097, conductor 1,618, reviewer 1,146.
- Builder and conductor were that size from the first commit (2,083 and 1,618), so the 1.5 KB limit was never met;
  planner grew from 1,862 in three later commits. Nothing checks a card's size.
- An agent gets its card at every start (the daemon puts it in a Claude agent's system prompt; a session reads it
  with `swairm role`), so each byte is paid once per start: count starts per role, and cut the most-started card first.
- To look at, line by line: does an agent act on it; does the ticket card, a command's own output or `swairm help`
  already say it; does it matter only in a rare case, where the command could print it at that moment instead.
- Then decide the limit again (back to 1.5 KB if the cards fit) and add a test that warns when a card is over it.
