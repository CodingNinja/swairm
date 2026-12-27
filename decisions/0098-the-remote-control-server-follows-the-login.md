---
date: 2026-12-27
---

# The Remote Control server follows the login Claude Code works under

Status: Accepted. Builds on [0094](0094-the-owner-controls-swairm-from-claude-ai.md).

## Context

A `claude remote-control` server belongs to the login it was started under: the Claude account, and the
organisation it is signed in to there. When the owner signs Claude Code in to another one, as someone with more than
one plan does, the server runs on, but Claude Code pauses its sessions ("this computer is signed in to a different
account or organization"), and the new login's claude.ai shows nothing of the machine. The phone falls silent.

The daemon restarted the server only for new settings or a new swairm, and only once no session was in use. A
session that ends in the middle of a turn never says it is idle. So the paused session's record said busy for
ever, and the server was not restarted for anything at all.

## Decision

- The server's record holds the login it was started under ([rcserver.go](../internal/app/rcserver.go)). The daemon
  looks the login up every ten seconds in Claude Code's own file (`claudeIdentity`), and acts once two looks in a
  row found the same one: a login that is being changed is not acted on half way.
- A running server is restarted at once when another login is signed in than the one it was started under,
  whoever is using it. With nobody signed in it is left alone.
- A server that waits or needs the owner is tried again at once when another login is signed in than at its last
  start. The same account signed in again, after nobody was, counts as another.
- A session that says it is busy counts as in use for 30 minutes after its last word, no longer.

## Consequences

- The session in the Claude app moves with the login: the old account keeps its sessions, offline, and the new
  one gets a session of its own under the same name. What was queued for the owner's phone is told through it.
- The restart begins ten to twenty seconds after the sign-in, so the new session is there within half a minute.
- A login that cannot use Remote Control is found out at that restart and told once, as any other reason is.
- The 30 minutes are a bound, not something swairm knows of a session: a turn that really lasts longer with no
  word from it is cut by a restart that was due.
- A server that an older swairm started has no login on record. It takes the one signed in, and is restarted as
  any server of an older swairm is.

## Considered options

- Restart at once on another login. Chosen: Claude Code has already paused that server's sessions, so nobody is
  interrupted.
- Wait until no session is in use, as for new settings. Rejected: the paused sessions are the ones that never say
  they are idle.
- Leave it to the owner (`swairm rc off`, then `swairm rc on`). Rejected: nothing tells them to, and the phone is
  silent meanwhile.
- Know from its process that a session ended. Not done: swairm does not record a session's process, and the bound
  covers every way a session can end without its last hook. Look again if a long turn is ever cut.
