# Swairm: standing instructions

Read `PLAN.md` first: it is the whole scope. Keep it basic. A feature goes in only when a real project needs it;
ideas go to `IDEAS.md`.

- Swairm is a generic build tool for any repository: embed nothing from one project or machine. No project names,
  machine paths, test runners or build tools in code, comments, tests, role cards or pages; what a repository needs
  comes from its own `swairm.json` (its `gate`, `heavy_checks`, `gate_rerun`). Real projects are evidence only in
  tickets (`.git/swarm`, never committed): never in commit messages or any committed file, IDEAS.md included.
- Each kind of knowledge has one place: scope in `PLAN.md`, the code's layout in `internal/app/ARCHITECTURE.md`, each
  decision in its own numbered file in `decisions/` (status, context, decision, consequences, options considered;
  a changed decision is a new file that supersedes the old one), each idea as one list item in `IDEAS.md` under a
  `Deferred`, `Ideas` or `Open questions` heading. A change that makes one of them wrong updates it in the same
  commit.
- Go standard library only. `make check` (gofmt, vet, tests) must pass before a commit.
- Every agent-facing line costs tokens: outputs are short, start with a keyword (`LANDED`, `RUNNING`, `BUSY`, ...)
  and say the next command. No help text in normal output.
- Tests drive real git repositories in temp dirs (`internal/app/*_test.go`). Timing checks only warn.
- This repository is the installed swairm: `~/bin/swairm` is built from it and the launchd daemon
  (`com.swairm.daemon`) runs that binary for every repository on the machine. To ship a change: `make check`,
  commit, then `make deploy` (builds `~/bin/swairm`; the next swairm command restarts the daemon on the new
  version). Develop with `make build` (`bin/swairm-dev`, its own daemon label) and test in scratch repos.
- `SKILL.md` at the root is written by `swairm install` from `internal/app/skill.md` and is not committed; edit
  that one.
- Nothing leaves this machine (no push) without the owner's say-so.
