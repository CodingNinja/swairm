---
date: 2026-12-01
---

# One question notification at a time

Status: Accepted

Adds to how ADR-0037 answers a question from a notification.

## Context

Herald hands a click on any of its notifications (a button, a reply, a dismissal, a click on the body) to
whichever herald process is waiting. Its JSON reply does not say which notification the click was for. A live
test showed it: the owner cleared two other swairm notifications, and the waiting question closed as "dismissed".
With two questions waiting at once, the owner's answer to one could be recorded as the answer to the other, and
an agent would act on a decision the owner never made.

## Decision

- **One question notification is shown on the machine at a time**, across every repository. Each `notify-reply`
  holds a kernel lock under the machine home while its question waits ([notify.go](../internal/app/notify.go)).
  The others queue and are shown in turn, each as soon as the one before is answered, withdrawn or closed.
- **Leftovers are removed.** Before a question is shown, any other swairm question notification still in
  Notification Center is removed: it has no process waiting on it, so it could only catch a click meant for this one.
- **A stray click shows the question again.** When the wait ends with a dismissal or a click on the body, but
  this question's notification is still in Notification Center, the click was for another notification. The
  question is shown again in place, quietly, and the events log says so.
- **However it closes without an answer**, the events log says how (`NOTIFY Qn closed with no answer: ...`) and
  the notification is removed. The question still waits on the board and in `swairm inbox`.

## Consequences

- An answer from a notification is always the answer to the question shown.
- With several questions open, the owner sees them one at a time in Notification Center; the board shows them all.
- Clearing other notifications while a question waits no longer loses the question.

## Options considered

- **Fix Herald so its reply names the notification.** Not ours to change; it is worth raising with Herald's author.
- **Match the answer to the question by its text.** Rejected: Yes, No and a typed reply carry nothing to match.
