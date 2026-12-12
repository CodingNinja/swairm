---
date: 2026-12-12
---

# Work waits for the usage reset, and a schedule releases held tickets

Status: Accepted.

## Context

When the Claude plan's usage limit is reached, every agent swairm starts is refused at once. Swairm only saw a
quick failure: it counted a try against the ticket and paused launching with a back-off that doubles to an hour,
so the work came back at a guessed time, not when the usage reset, and tickets could end on hold for tries they
never had. The owner also wants to park work until the reset (or a set time, or another ticket landing) and have
it start by itself, at 3 a.m. with nobody at the machine.

Claude Code's stream already says what happened: a `rate_limit_event` with `status` `rejected` and `resetsAt` (Unix
seconds) when a request is refused, and `allowed_warning` with the same reset time near the limit. Older versions
end with the result `Claude AI usage limit reached|<unix>`.

## Decision

- An agent whose stream has a rejected `rate_limit_event` (or the older result) and that exits non-zero ended for
  the usage limit: its ticket goes back open with no try counted, as an agent that lost the network does.
- The reset time, plus a minute, goes in `~/.swarm/usage-limit.json` under the account the agent was started with
  (`oauthAccount.accountUuid` in Claude Code's `.claude.json`, in `CLAUDE_CONFIG_DIR` or the home folder). While
  the account new agents would run under is spent, no repository on the machine launches; at its reset, or once
  another account is logged in, launching starts again by itself (`LIMITED`, `RESUMED`). A warning's reset time is
  kept there too, as that account's next known reset.
- `swairm schedule <when> <terms>` puts the open tickets the terms match (the focus's terms) on hold with a
  reason starting `scheduled:`, and records them in `schedule.json`. `<when>` is `reset` (the next usage reset of
  the account logged in when it was made, known now or learned later), a time (`03:00`, `2h`,
  `2026-12-13T03:00`) or `landed:<ticket>`. The daemon's 30-second pass releases the ones still held for the
  schedule when it is due. A ticket already building or on hold is taken only when a term names it (`id:`): its
  builder is told to stop and its hold reason becomes the schedule's.
- `swairm schedule reset-at <time>` lets the owner say when the usage resets. `swairm schedule off` drops every
  schedule and leaves its tickets on hold. Only the owner or the conductor sets a schedule; the MCP tool allows it.

## Consequences

- A usage limit no longer uses up tickets' tries or puts them on hold, and work starts again at the reset.
- Parked work starts unattended, as long as the machine is awake (launchd keeps the daemon running); asleep, it
  starts on wake.
- A schedule releases only tickets its own hold reason marks, so a ticket held for another reason, or released and
  held again by hand, is left alone.
- A refusal without the event or the older result is still a quick failure with the back-off.

## Considered options

- Keep the back-off and only skip the try. Rejected: the reset time is known, so guessing it wastes hours.
- A schedule that keeps matching tickets out of the queue without holding them. Rejected: a hold shows on the board
  with its reason, and the owner asked for holds that come off.
- Per-repository limit records. Rejected: one login's limit stops every repository at once.
- One record for the machine. Rejected: after a switch to another login, work waited for the spent account, and
  swairm is to run agents under several accounts.
