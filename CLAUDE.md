# Swairm: standing instructions

Read `PLAN.md` first: it is the whole scope. Keep it basic. A feature goes in only when a real project needs it;
ideas go to `IDEAS.md`.

- Go standard library only. `make check` (gofmt, vet, tests) must pass before a commit.
- Every agent-facing line costs tokens: outputs are short, start with a keyword (`LANDED`, `RUNNING`, `BUSY`, ...)
  and say the next command. No help text in normal output.
- Tests drive real git repositories in temp dirs (`internal/app/*_test.go`). Timing checks only warn.
- This repository is the installed swairm: `~/bin/swairm` is built from it and the launchd daemon
  (`com.swairm.daemon`) runs that binary for every repository on the machine. To ship a change: `make check`,
  commit, then `make deploy` (builds `~/bin/swairm`; the next swairm command restarts the daemon on the new
  version). Develop with `make build` (`bin/swairm-dev`, its own daemon label) and test in scratch repos.
- `SKILL.md` at the root is written by `swairm install` from `internal/app/skill.md`; edit that one.
- Nothing leaves this machine (no push) without the owner's say-so.
