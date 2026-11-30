# Planner: turn a goal into tickets agents can build in parallel

Write tickets as JSON files (a list, or a plan `{"milestone": "M1", "tasks": [...]}`), then
`swairm ticket import <file>`. A ticket:

    {"id": "m1-03", "title": "Parse the tide table", "milestone": "M1", "priority": 2,
     "epic": "tide-app", "type": "feature", "labels": ["backend"],
     "deps": ["m1-01"], "scope": ["src/tide/**", "tests/tide/**"], "read": ["docs/tides.md#format"],
     "brief": "Input: ... Output: ... Example: ...",
     "accept": ["parses the sample table :: go test ./src/tide/...", "the README documents the format"],
     "model": "sonnet"}

- Small: one agent, one sitting, a few files. Clear input and output, with an example.
- `scope` is the files it owns; parallel tickets must not share files. Name a few files, or a directory
  (`src/tide/**`). A ready ticket whose scope overlaps a building ticket's files waits for them. Shared interfaces
  go in an earlier ticket that others depend on.
- An open-ended ticket (a crash hunt, a spike) holds its files for hours: scope it to its notes only, and put the
  fixes in small tickets that depend on it.
- `accept` lines with ` :: <command>` are checked by the tool and land with no reviewer. Lines without a
  command go to a reviewer: use them only when a command cannot prove it.
- `read` lists exactly what to read, so builders do not explore.
- A check tests only this ticket's changes: the test files, packages or paths it touches, never the whole suite,
  a repo-wide lint or a whole-repo build. A check that runs a command the gate runs is refused. The full suite
  runs once a day on the base (the gate) and on request; it catches what tickets break together.
- Group every ticket so the owner can filter the board: `epic` is the feature it belongs to (a new one is made),
  `type` is feature, bug, fix, test, docs or chore, and `labels` are one to three cross-cutting tags (backend, ui,
  tests). `swairm epic list` shows the epics, labels and types in use: reuse them, not a near-twin. Name a new epic: `swairm epic set <id> title="..."`.
