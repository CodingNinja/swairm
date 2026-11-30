---
date: 2026-12-01
---

# Notifications go through Herald, and a question is answered from one

Status: Accepted. Its threads for questions, messages and alerts are superseded by ADR-0038; which notifications are
sent, by ADR-0041 (by default, no routine events); what a click opens, by ADR-0042.

Supersedes the notifier named in ADR-0013 and ADR-0023 (terminal-notifier).

## Context

Swairm told the owner of a question, a message for them or an alert with terminal-notifier. Its notifications
could only open the board: every answer meant switching to the board or a terminal. It uses a macOS API that Apple
deprecated, and it has no buttons, no text input and no way to withdraw a notification once it is no longer true.
The owner also wanted to see the swarm work from Notification Center: tickets starting, stopping, being taken over
and landing, jobs starting and ending, and builders beginning to wait. Each ticket's events should be grouped,
with the ones that need a look above the routine ones.

[Herald](https://github.com/mdsakalu/herald) is a notification command built on Apple's current API. It offers:

- action buttons and a text reply, whose result it prints as JSON;
- threads and a relevance score that orders a thread's stack;
- interruption levels from passive to time-sensitive;
- replacing or removing a notification by id;
- opening a URL when a notification is clicked.

## Decision

The notifier is the repository's `notify` command when it sets one, else Herald where it is installed, else none:
nothing is sent, and `swairm doctor` says how to install Herald ([notify.go](../internal/app/notify.go)).

- **A question to `human`** is an input notification: a reply box, Yes and No buttons when the question can be
  answered yes or no, and a button for the asker's default. What the owner types or clicks is recorded as their
  answer. A small swairm process (`notify-reply`) waits for it, because Herald blocks until the owner responds.
  When the question is answered anywhere else (the board, a terminal, a coordinator shift), the notification is
  withdrawn and that process stops. Unanswered, it goes after 12 hours.
- **Every event in a ticket's dates** is a notification in the ticket's own thread. So is each job it starts and
  ends, and each wait its builder begins. Each kind of event has a relevance and a level:
  - Routine events arrive silently: created, started, sent for review, waiting, a job starting or finishing.
  - Events that need a look have a sound: taken over, agent stopped, landed, bounced, on hold, looks stuck, a job
    failing.
- **Questions, messages and alerts** for the owner go in the repository's thread, above everything else.
- **Every notification** opens the repository's board when clicked.

The repository's own `notify` command still hears questions, messages and alerts, as before; ticket events go
only to Herald.

## Consequences

- Most questions are answered without leaving what the owner is doing.
- A busy swarm sends many notifications. The routine ones are passive, so they do not light the screen or make a
  sound, and each ticket's thread keeps them together.
- Buttons and the reply box show only when Herald's notification style is Alerts (System Settings, Notifications,
  Herald).
- Herald is not installed with swairm. Without it, nothing notifies the owner.

## Options considered

- **Keep terminal-notifier.** Rejected: it has no buttons or text input, and its API is deprecated.
- **alerter.** Rejected: its buttons and text input use private API hacks, and it cannot offer both at once.
- **Notify only questions and alerts, as before.** Rejected: the owner asked to follow every ticket and job
  event. Passive notifications and per-ticket threads keep the volume tolerable.
