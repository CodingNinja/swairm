---
date: 2026-12-01
---

# CPU and memory are measured as Activity Monitor measures them

Status: Accepted

## Context

The board's machine pill, its CPU and memory menu, the Jobs menu, the agent cards and the stuck-work watcher all
read what processes use from one `ps` call: `%cpu` and resident memory. On a busy machine the figures were far
off, and the owner saw them disagree with each other and with Activity Monitor:

- `%cpu` is a decaying average over up to a minute. A process that had just gone quiet still showed most of its
  burst (4 to 18 times what it used), and a rising load read low.
- Resident memory counts every shared page once per process and leaves out compressed pages. A tree of processes
  added up to 1.2 to 1.8 times what Activity Monitor shows, and one process read 7.9 GB against 65 MB.
- The machine's CPU was the sum over processes. That misses every process that starts and ends between two
  snapshots, such as a build's compilers, and the kernel itself: it read 55 to 64% busy while `top` read 75 to
  80%.
- Each repository's supervisor took its own snapshot, so panels showing the same moment disagreed.

## Decision

- **A process's CPU** is its CPU time used since an earlier snapshot, over the seconds between. The earlier
  snapshot is at least 10 seconds back where there is one. A process that started since counts its whole life.
  `ps -o time` gives CPU time to the hundredth of a second.
- **On macOS, one `top` runs for the daemon's life** (`top -l 0 -s 15 -stats pid,mem`). Every 15 seconds it reports:
  - each process's footprint, the figure in Activity Monitor's Memory column;
  - how busy the cores were, from the kernel's own counters.

  The machine's CPU is that figure, and never less than what the processes add up to.
- **Every view shares one snapshot**, taken at most every 5 seconds: the header, the menus, the Jobs menu, agent
  cards, the stuck-work watcher and the transcript's running commands.
- **An agent's row** in the CPU and memory menu counts the jobs it started for its ticket. Those jobs run detached,
  so they are in no agent's process tree.

All of it is in [hoststat.go](../internal/app/hoststat.go).

## Consequences

- The figures match Activity Monitor's, and the panels agree.
- One `top` process per machine, using about 0.7 s of CPU every 15 s.
- Where `top` has not reported (the first 15 s, a command run outside the daemon, Linux), resident memory stands
  in, and the machine's CPU is the processes' sum. A process's first snapshot in a fresh program (such as
  `swairm jobs` in a terminal) shows `ps`'s figure.

## Options considered

- **`top -l 1` at each sample.** Rejected: its machine figure covers less than a second, so it is noisy, and it
  costs the same as a `top` that keeps running.
- **`footprint` or `vmmap` for each process.** Rejected: from 13 ms to 1.8 s per process.
- **The kernel's counters through libproc or Mach calls.** Rejected: they need cgo, and swairm is standard
  library only (decision 0001).
- **`iostat` for the machine's CPU.** It is cheap, but `top` gives the footprints too, in one process.
