---
date: 2026-12-06
---

# The next builder is handed what was sent since the last save

Status: Accepted. Amends [ADR-0010](0010-agents-hand-over-at-150k-context.md) and
[ADR-0008](0008-outputs-are-short-and-start-with-a-keyword.md).

## Context

A fresh builder resumes a ticket from its save notes and its worktree (ADR-0010). A message to a ticket waited
until whoever was on it ran a swairm command, and was printed at the top of that command's output (ADR-0008).

One builder asked the conductor a question as it wrapped up at its context limit, saved "next: read the answer"
and ended. The answer came a minute later, with nobody on the ticket. The fresh builder's first tool call ran
`swairm ticket show <id> | tail -30` and then `swairm wait answer`. The first command printed the answer above the
cut and marked it read. The second, with no question number, waited on a question that did not exist. The builder
sat 30 minutes, until the stuck watcher told the owner.

## Decision

- A starting builder's card carries what was sent to its ticket that no save note covers: every unread message,
  and the last five its builder read after its last save (`handover` in [talk.go](../internal/app/talk.go)). An
  answer is a message, so an answer to the builder before is among them. They are marked read. The card also names
  the ticket's questions still without an answer, each with the wait for it. A `WRAP UP` is left out: it was for
  the agent that was running.
- An agent with the message hook gets its messages through the hook only, never at the top of a command: what
  the hook adds is context the agent cannot cut short. `wait`, `inbox` and `done` still print the messages that
  end them.
- `swairm wait answer:<n>` is refused when question n does not exist, and the refusal names the caller's own
  questions. `swairm wait answer` alone waits on the caller's latest question
  ([wait.go](../internal/app/wait.go)).

## Consequences

- A save is the handover point. What was sent before it is the note's to carry; what came after it is repeated
  to the next builder, read or not, until a save follows.
- A message the builder before did act on, without saving afterwards, reaches the next builder once more. It costs
  a few lines on one card.
- A session without the hook (another agent command, a session using `--as`) still gets its messages at the top
  of its commands, where a pipe can cut them.
- The answerer of a question may have ended while nobody built the ticket. A follow-up from the next builder
  starts a new one.

## Considered options

- Put what was sent since the last save on the next builder's card. Chosen: the card is the builder's prompt, nothing it runs can drop it, and it costs tokens only when something was sent.
- Tell builders never to pipe swairm's output. Rejected: it depends on the agent remembering, and the builder that stalled piped both commands of its first call.
- Copy an answer into the ticket's log when it arrives. Rejected: the log is the builders' own notes, and every other message to the ticket (the owner's word from the board, a hurry) has the same gap.
- Print a hooked agent's messages in the command and through the hook. Rejected: every message would cost its tokens twice.
- Make a bare `swairm wait answer` an error. Rejected: the ticket's latest question is what the caller means, and an error costs a turn to say so.
