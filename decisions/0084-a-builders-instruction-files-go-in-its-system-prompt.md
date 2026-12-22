---
date: 2026-12-22
---

# A builder's instruction files go in its system prompt

Status: Accepted

## Context

[Decision 0066](0066-an-answerer-and-an-investigator-fetch-their-task.md) made an answerer's and an investigator's
start the same every time, so it is read from the prompt cache. It left builders out: each works in its ticket's
own worktree. Measured on 2026-12-22 from the agents' stream logs, fifteen days of every repository on one
machine: under 0066, 82% of 1,060 answerers stored nothing at their first call. Of 3,145 builders none did: the
median builder stored 17.9k tokens, at twice the price of input, and read 5.8k.

What a builder's first call holds, read from what real builders sent (Claude Code 2.1.354):

1. The tools, then the system prompt: Claude Code's own text and the role swairm appends. It is the same for
   every builder of a model and marked for the cache at its end. The 5.8k tokens read are this part.
2. The first message: the instruction files Claude Code loads (the user's `CLAUDE.md`, then the `CLAUDE.md` at the
   root of the worktree), each under a line with its path; a note about the account; the card.
3. A message from Claude Code that names the working directory, and holds what a SessionStart hook printed. The
   only other cache mark is here, at the very end.

Two builders of one repository differ before their cards in one line: the path of the worktree's instruction
file. After the cards they differ in the working directory. Nothing between the system prompt and the end is
marked, so one differing line there makes a builder store all of it.

In the repository with the most builders (433 since 2026-12-20) the median 17.8k tokens stored were: the
repository's instruction file 7.3k, the user's 3.5k, the card 2.5k, messages sent to everyone before the ticket
started 2.9k, the working-directory message 1.2k, the account note 0.3k. So 10.8k of them are two files whose
words are the same for every builder.

## Decision

- A builder started with Claude Code gets two instruction files at the end of its system prompt, after its role
  and the rules: the user's `CLAUDE.md` (in `CLAUDE_CONFIG_DIR`, else `~/.claude`) and the `CLAUDE.md` at the root
  of its worktree, as it is there when the builder starts. Each stands under the line Claude Code shows it with;
  the worktree's is named without its path. A line above them says they are to be followed exactly and that the
  role comes first where they differ ([instructions.go](../internal/app/instructions.go)).
- The builder's settings name both files in Claude Code's `claudeMdExcludes`, so Claude Code does not load them a
  second time: each under its own path and, when it is a link, the path it leads to.
- A file is left for Claude Code to load, as before, when it is missing or empty, over 64 KB (the system prompt is
  one argument of the agent command), pulls in another file that exists with `@path`, or has a character in its
  path that the setting reads as a pattern. Every other instruction file is left to Claude Code too:
  `.claude/CLAUDE.md`, `CLAUDE.local.md`, rules, a `CLAUDE.md` in a folder above the repository.
- The card stays the builder's first message. A builder does not fetch it with `swairm task`.
- Only builders, only when the agent command is Claude Code, and not on Windows, where how the setting matches a
  path has not been checked.

## Consequences

- Checked with real agents on 2026-12-22 (the same model, a repository with a 15 KB instruction file, a 9 KB user
  file, tickets of one line). Before: each of two builders stored 10,240 tokens at its first call and read 6,449.
  After: the first stored 13,265 and read 3,544, the system prompt with the files in it, once; the second stored
  2,487 and read 14,322, and its whole run cost a third of what it did.
- On real builders the same day, in two repositories: all 117 started in the four hours after the change had
  the files in their system prompt and none had them loaded a second time. Of the 112 that were not the first of
  their repository and model, 110 read their start from the cache and stored a median 4.8k tokens at the first
  call, where builders of those repositories stored 7.6k and 17.9k before. In one repository they landed or
  submitted as often as before. In the other more handed over at their context limit (39% of those on the
  largest model, 27% to 32% before): that rise began two hours earlier, with a new Claude Code and model that
  works in a third as many calls, and none of them read the instruction file again.
- Every builder of one model in a repository shares that start, whatever its worktree and also side by side, as
  long as one of them made a call in the last hour. Nothing about how a ticket is found, resumed or landed
  changes: its worktree keeps its name.
- A builder still stores what is its own: the card, the messages on it, the working-directory message and the
  account note.
- The system prompt now differs from one repository to the next, so builders of two repositories no longer share
  the role in it (about 2.6k tokens): each repository stores its own once an hour.
- A ticket whose branch changes `CLAUDE.md` gets its own worktree's file, so its builder stores its own start.
  Whatever else changes the two files costs one stored start, the next builder's.
- A builder now gets the repository's `CLAUDE.md` in a folder Claude Code has not been told to trust. Claude Code
  leaves a project's instruction file out there without a word: the first test repository's file was never
  loaded. A swarm already runs that repository's own commands unattended.
- The files are shown as they are on disk.
- A Claude Code too old to know `claudeMdExcludes` would load both files as well, and a builder would carry them
  twice.
- The long-instruction-file finding ([0067](0067-long-instruction-files-are-a-health-finding.md)) holds as
  before: a builder reads the files on every call, wherever they stand.

## Options considered

- **The two files in the system prompt, left out of Claude Code's own loading.** Chosen: the system prompt is the
  only part of a start that two builders in two folders can share.
- **Worktrees with a few reused names, and the card fetched as in 0066.** Rejected. A command finds its ticket
  from its folder's name: starting and resuming, spare worktrees, jobs, checks and landing all key off it. And it
  would share less: only between builders that use the same folder one after another within the hour, never
  between lanes.
- **A fixed first message with the card fetched, worktrees as they are.** Rejected: it shares nothing. The path
  of the instruction file comes before the card and the working directory after it.
- **The builder starts in the main checkout and changes to its worktree.** Rejected: whenever its shell went back
  to the start folder its commands would act on the main checkout, and the worktree is what keeps builders apart.
- **Claude Code's `--exclude-dynamic-system-prompt-sections`.** No longer does anything here: this Claude Code
  already keeps the working directory out of the system prompt.
- **Every instruction file Claude Code loads (rules, imports, folders above).** Left until a repository keeps
  its instructions there: swairm would have to load them exactly as Claude Code does.
- **A setting to turn it off.** Left out until a repository needs one.
