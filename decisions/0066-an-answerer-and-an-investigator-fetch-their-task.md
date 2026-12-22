---
date: 2026-12-06
---

# An answerer and an investigator fetch their task

Status: Accepted. Its rule that builders start as before is superseded by ADR-0084.

## Context

An agent's start is its tools, the system prompt with its role, the repository's instruction files and then its
task. Claude Code stores it in the prompt cache with a one-hour life, and storing costs twice the price of input;
reading it back costs a tenth. A start is read from the cache only when it is, byte for byte, a start another
agent sent within the hour: the cache is marked at the end of the first message, not before the task in it.

Measured on 2026-12-06 from the agents' stream logs, five days in one repository. A reviewer's task is one fixed
sentence: 89 of 117 reviewers stored nothing at their start and read all 19k tokens of it from the cache. An
answerer's task is its question and an investigator's is what the watcher found, so no two are alike: none of 305
answerers and 3 of 98 investigators shared more than the tools and the fixed part of the system prompt (4k to 5k
tokens). Each stored 14k to 16k tokens again, though 253 of the answerers started within 20 minutes of the one
before, in the same folder and with the same role. Storing was 62% of what an answerer cost and about 80% of what
an investigator cost.

## Decision

- An answerer and an investigator get one first message, the same for every agent: `taskPrompt` in
  [task.go](../internal/app/task.go), which tells it to run `swairm task`.
- The daemon writes the task (the question and who asked; the ticket and what the watcher found) to
  `agents/<name>.task` as it starts the agent. `swairm task` prints the task of the agent that runs it, which it
  knows from `SWAIRM_AGENT`; anyone else is told it has none.
- Only an agent command that is Claude Code gets the fixed message, since the cache is its own. Another agent
  command gets its role and task as its prompt, as before.
- Builders, reviewers and coordinator shifts start as before.

## Consequences

- An answerer or investigator that starts within an hour of another of its role in the same repository reads its
  whole start from the cache and stores only its task. Checked with real agents on 2026-12-06: a second answerer
  stored 0 new tokens and read 8,737; a second investigator stored 0 and read 7,750. The first of an hour stores
  its start as before.
- One more short call for each: the start read once more, before the task is known.
- The task is the result of the agent's first command, not its prompt: the board's transcript shows the fixed
  message at the top and the task under the first tool call.
- Whatever changes the start costs one stored start, the next agent's: an edit to the fixed message, a role prompt
  or an instruction file, and a change in what Claude Code itself sends (one sentence of its own system prompt
  changed between two of the test runs).
- An agent started from inside another Claude Code session has that session's scratch folder named in its
  environment, different each time: about 640 tokens of its start are never shared. The daemon's agents have none.
- The `.task` files stay beside the agents' records and logs, which are never removed either.

## Options considered

- **The same for builders.** Rejected: a builder runs in its ticket's own worktree, the instruction file it loads
  is named by its path there, and so nothing after the fixed part of the system prompt is the same for two
  builders. A fetch would cost each a call and share nothing more.
- **The task in the system prompt, the fixed text in the message.** Rejected: the system prompt comes before the
  instruction files, so a task there would end the shared part earlier still.
- **A shorter cache life for short agents.** Not swairm's to choose: Claude Code sets the life of what it stores.
