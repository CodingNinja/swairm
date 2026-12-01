---
date: 2026-12-01
---

# A question to the conductor gets its own answerer

Status: Accepted

Changes who answers the questions a coordinator shift answered before (see the supervisor in
[PLAN.md](../PLAN.md)). Messages and the owner's questions still go to the shift.

## Context

A builder that cannot decide something asks the conductor and waits. While the daemon runs the swarm, a
coordinator shift answered it. That shift is the swarm's one judgement agent: it reads every message and open
question, fixes tickets and checks status, so it runs the conductor's model and answers from whatever context its
shift has. The owner wants a question answered by a stronger model that looks at that question alone. They also
want the answerer to stay until the asker says the answer settles it, not answer once and leave.

## Decision

The supervisor starts one answerer agent for each open question to the conductor, up to `answerers` at once
(default 3) ([answerer.go](../internal/app/answerer.go)). It runs `agent_models.answerer`, Opus unless set, with
Bash and Read only: it looks and answers, and edits nothing but tickets.

- It answers with `swairm answer <n>`, then blocks in `swairm wait settled:<n>`, which costs no tokens.
- The asker's answer says what to do next: `swairm confirm <n>` when it settles the question, or
  `swairm followup <n> "what is still open"`. A follow-up opens the question again with the follow-up added to
  it. The answerer's wait returns `FOLLOW-UP` and it answers again.
- The wait returns `SETTLED`, and the answerer ends, when the asker confirms, when its ticket is no longer
  building, or after 15 minutes with no follow-up. A follow-up after that starts a new answerer. An answerer is
  stopped after 60 minutes whatever it is doing.
- A coordinator shift no longer starts for such a question, and its inbox marks the question as the answerer's.
  When two answerers end without answering it, a shift takes it. `answerers: -1` turns answerers off, and shifts
  answer every question, as before.

## Consequences

- Each question costs one Opus agent instead of a share of a Sonnet shift. Questions are few (99 in the largest
  build measured), and a builder held up by a weak answer costs more.
- The answerer only looks: a question that needs the code changed gets a ticket change or a new ticket.
- A builder that forgets to confirm keeps its answerer waiting for 15 minutes at most, at no token cost.
- While a conductor session of the owner's is active, answerers still take the questions to the conductor.

## Options considered

- **The coordinator shift starts the answerer as a subagent.** Rejected: the supervisor can start it at once,
  with no model, and records its cost and log like every other agent.
- **Answer and end at once.** Rejected: the owner asked for the answerer to stay until the asker confirms. A
  follow-up then reaches the agent that already read the code.
- **Change the coordinator's model to Opus.** Rejected: every shift, which mostly reads messages, would pay for it.
