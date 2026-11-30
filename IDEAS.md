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

## Deferred: seen once since the migration

From the investigation of 2026-11-30; tickets tok-01/02, gate-01..05 and stall-01/02 took the rest. One line of
evidence each. Build one only when it shows up again.

- Oldest waiter first for a freed file: `wait free:<file>` goes to whoever polls first, not who waited longest.
  One builder waited 18 min for a file, another landed, and a third took the lock first (2026-11-29 23:58). The
  records in waits/*.json have Since.
- Hand over earlier than 150k context: 7 builder runs reached WRAP UP (pf-08, pf-10, pf-10b, pf-11, fp-40c, bg-04,
  e10-25) and read about 43M tokens, 9% of all builder tokens. Unmeasured: what a lower max_context costs in
  handovers.
- Cut the 9k an agent still starts with: the system prompt, CLAUDE.md files, skills list and SessionStart hooks,
  left after tok-01. Measure before cutting. `--exclude-dynamic-system-prompt-sections` shared only 1.7k more cache
  between worktrees; `--disable-slash-commands` made the start bigger (43k), `--bare` drops the login.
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

## Open questions

- Role card size: why are the role cards as big as they are, and how can they be cut? Asked 2026-11-30. The limit
  was 1.5 KB and three cards were over it, so it is 2 KB now: builder 2,098 bytes, planner 2,097, conductor 1,618,
  reviewer 1,146
  ([decision 0009](decisions/0009-four-short-role-cards.md)).
  - Builder and conductor were that size from the first commit (2,083 and 1,618), so the 1.5 KB limit was never
    met; planner grew from 1,862 in three later commits. The only check is a test that fails a card over 2,100
    bytes.
  - An agent gets its card at every start (the daemon puts it in a Claude agent's system prompt; a session reads
    it with `swairm role`), so each byte is paid once per start: count starts per role, and cut the most-started
    card first.
  - To look at, line by line: does an agent act on it; does the ticket card, a command's own output or
    `swairm help` already say it; does it matter only in a rare case, where the command could print it at that
    moment instead.
  - Then decide the limit again (back to 1.5 KB if the cards fit) and add a test that warns when a card is over it.
  - First measurements (2026-11-30, from agents' stream logs, counting commands they ran): none of 311 recent
    builder runs ran `swairm start` again, so the builder card's step 1 is used only by a builder started by hand;
    13 of 77 reviewer runs ran `swairm wait` although their task says to review the queue and end, because the
    reviewer card's step 1 says to wait.
- The ticket `model` field: the planner card's example shows `"model": "sonnet"` and no line says what the field
  is for. Of 1,577 tickets, 1,532 name a model (1,196 sonnet, 258 opus, 63 haiku) and 15 carry a word that is not a
  model (standard, easy, extreme). Should the card say when to set it, and should a ticket's model be checked before
  an agent starts? The value goes to the agent command as it is, and an agent that dies at once pauses launching.
  All 15 were cancelled before they started, so no failure has been seen.
