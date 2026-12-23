---
date: 2026-12-23
---

# A limit reset used by hand ends the usage wait

Status: Accepted

## Context

After an agent is refused for the Claude plan's usage limit, every repository on the machine waits until the
reset time the refusal gave ([ADR-0076](0076-work-waits-for-the-usage-reset-and-a-schedule-releases-held-tickets.md)):
for the weekly limit, that can be days. Anthropic now and then gives eligible plans a limit reset. Used in Claude's
settings (Settings, then Usage, in a browser or Claude Desktop; not in Claude Code), it puts the plan's usage back
to full. The owner asked whether swairm could use one by itself when building stops at night. It cannot: no
published API lists or uses resets, the usage reply swairm reads
([ADR-0034](0034-the-week-meter-reads-claude-codes-login.md)) has no field for them, and calling
claude.ai's own web pages with the owner's login is not a published interface; Claude Code's sign-in is for
ordinary use (`IDEAS.md`, several accounts). Two gaps were left. A reset the owner used by hand did not end
swairm's wait, which ran on to the old reset time. And nothing told the owner that building had stopped.

## Decision

- The daemon keeps each account's latest reading of the plan's usage in `usage-limit.json` (`seen`). Within a
  window the usage only grows. So when a window's usage, weekly or five-hour, falls by a point or more between two
  readings, before the earlier reading's reset time for that window, the limit was reset early: a limit reset was
  used, or the limit raised. That reading's time is the account's `early_reset`. A wait the account has ends then:
  its supervisors say `RESUMED usage limit reset early (a limit reset was used)`, and its schedules on `reset` made
  before it are due.
- While the account logged in waits, the daemon reads the usage every minute instead of every ten, so a reset used
  shows within a minute. The token log still gets its rows at most every ten minutes.
- A refusal in the log of an agent started before the early reset is ignored. A new supervisor reads old logs
  again, and that refusal is about the limit before the reset.
- When a wait starts, the owner is told once for the machine. The first repository's supervisor whose
  `notify_tags` has the new `usage-limit` box (on by default) claims it (`told`) and sends "Swarm: usage limit
  reached", "Building waits until Sun 12:00. Have a limit reset? Click to use it and building carries on." A click
  opens `https://claude.ai/settings/usage`. Through Herald it is time-sensitive, since the work has stopped, and it
  is taken away when launching starts again. A repository's own `notify` command gets the page as `$URL`.

## Consequences

- With a reset at hand, the owner clicks the notification, uses the reset, and building carries on within a
  minute or two, with no command.
- Swairm never uses a reset itself and cannot tell whether the plan has one, so the notification asks.
- A reading that falls because Anthropic raised the limit ends the wait too: there is room again either way. A
  wrong end costs one round of refused agents, which counts no try and sets the wait again.
- Not seen: a reset used before the daemon has any reading of that account to compare with, and a fall of less
  than a point. A reset used while nothing was refused only releases schedules on `reset`.
- Building past the limit with nobody at the machine stays what Anthropic offers for it: extra usage, or an API
  key.

## Considered options

- Use the reset from swairm through claude.ai's web pages with the owner's login. Rejected: not a published
  interface, outside the ordinary use the sign-in is for, and it would break with any change to the site.
- End the wait when the refused window reads below its limit. Rejected: the refusal's kind (five-hour, weekly, a
  model's weekly) does not always match a window in the reply, and a reading can lag the refusal. A fall is a fact
  whichever limit refused.
- Watch for the window's reset time to change. Rejected: the reply's reset times shift by fractions of a second
  between readings.
- A notification in each repository's thread. Rejected: one login's limit stops every repository at once, so one
  notification for the machine.
- Keep reading every ten minutes. Rejected: the owner who has just used a reset would wait up to ten minutes.
