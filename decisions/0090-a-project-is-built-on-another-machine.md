---
date: 2026-12-23
---

# A project is built on another machine

Status: Accepted. Its rule that a project is built on one machine at a time, never part of one, is superseded by
[0097](0097-a-part-of-a-project-is-built-on-another-machine-and-merged-back.md).

## Context

The owner has a second machine on the same network, and several projects that share the first one's cores, memory
and heavy slots. They asked to run one command on each machine, have the two find each other, and have the second
"receive a project and do the work on it", with the first staying the place they look. They added that it takes a
whole project, not some of one's tickets, and that each machine must go on building what it holds while the other
is off, with only a mark on the board to say so.

Everything swairm does for a project reads and writes files in that project's state directory, under file locks,
beside the worktrees it builds in. None of that works across a network.

## Decision

A project is built on one machine at a time, and the machine that builds it is a complete swairm: its own daemon,
supervisor, worktrees, jobs, heavy slots, gate and Claude login.

- **Pairing.** `swairm pair` on one machine shows an eight-character code for ten minutes. `swairm pair CODE` on
  the other finds that machine with a UDP broadcast, or is given its address, and pairs. Each machine has a
  self-signed certificate, made on first use. Pairing exchanges a proof: an HMAC over both certificates'
  fingerprints, under a key stretched from the code with PBKDF2. From then on every call between the two is TLS
  both ways, each side accepting only the other's certificate ([peer.go](../internal/app/peer.go)). The daemon
  listens for other machines only once its machine is pairing or paired, four ports above the board's. A paired
  machine has the owner's say on this one.
- **Moving.** `swairm send <machine>` moves the project there and `swairm send here` brings it back
  ([send.go](../internal/app/send.go)). The sender stops the project's agents and the jobs they started (a job the
  owner's own session runs in the checkout runs on), commits what its builders had not saved onto their tickets'
  branches, and sends the state that belongs to the project (tickets, features,
  messages, questions, locks, read cursors, counters, agent records, the focus, schedules, the gate's state, the
  logs of events, activity and tokens) with the commits the receiver lacks, as a git bundle. A move is four
  steps: pack, stage, release, start. The project is live on the receiver only after the sender has marked it
  away, and a move that stops half way is given up or finished, never both.
- **Following.** The sender keeps its checkout, marked away ([away.go](../internal/app/away.go)). The swarm's
  commands run in it run on the machine that builds the project, as whoever ran them. The board shows that
  machine's state of the project and passes every action on it there. The daemon brings the two bases in step
  every 15 seconds, the way `git pull --rebase` and `git push` do. What the project's agents need of the owner is
  kept on the machine that builds it and told on the one that sent it, where a question is answered from its
  notification.
- **Apart.** Neither machine waits for the other. The one that builds goes on while the sender is off, and hands
  over what it kept when the sender is back. The sender builds its own projects meanwhile; of a project built on
  a machine that does not answer, the board and the commands say just that.

## Consequences

- A second machine takes whole projects off the first: its cores, memory, heavy slots and Claude login are its own.
- One project cannot use both machines at once.
- The receiver needs git, the agent command logged in, and the project's own tools. `swairm send` warns when the
  agent command is missing there. Of what git does not track, only `swairm.json` travels: a project's
  environment is set up by its own `worktree_reset`.
- Check logs, job logs and agents' transcripts stay on the machine that made them.
- Both machines must run releases that speak the same version of this (`peerProto`).
- How often a base is followed (15 seconds) and how long a move may take (15 minutes) are not settings: neither
  is a limit a repository tunes.

## Considered options

- Move a whole project, each machine a complete swairm. Chosen: every part already works on files in one machine's state directory, so nothing has to work across the network, and either machine goes on alone.
- Lend builder lanes, one project's tickets built on both machines while the first keeps tickets, locks and landing. Rejected for now: every builder command would act on another machine's state, and a first machine that sleeps would stop every builder; the owner asked for whole projects.
- Share the state directory over a network file system. Rejected: file locks are not reliable there, and worktrees on it are slow.
- SSH between the machines, with git over it. Rejected: the owner would turn on remote login and exchange keys on each machine first; pairing needs one code typed once.
- A token in the address over plain HTTP, as the MCP server has. Rejected: anyone on the network could read the token, and it runs commands.
- A six-digit code. Rejected: without a password-authenticated key exchange, someone between the machines can guess a short code from the proof; eight characters stretched by PBKDF2 hold for the code's ten minutes.
- mDNS to find the machine. Rejected: the standard library has none; a broadcast is a dozen lines, and an address can be typed.
