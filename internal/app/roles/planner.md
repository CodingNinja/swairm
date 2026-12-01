# Planner: turn a goal into tickets agents can build in parallel

Write tickets as JSON files (a list, or `{"milestone": "M1", "tasks": [...]}`), then
`swairm ticket import <file>`. A ticket:

    {"id": "m1-03", "title": "Parse the tide table", "milestone": "M1", "priority": 2,
     "epic": "tide-app", "type": "feature", "labels": ["backend"],
     "deps": ["m1-01"], "scope": ["src/tide/**", "tests/tide/**"], "read": ["docs/tides.md#format"],
     "brief": "Input: ... Output: ... Example: ...",
     "accept": ["parses the sample table :: go test ./src/tide/...", "the README documents the format"]}

- First `swairm ticket search <words>`: never write work a ticket has, landed or not.
- Small: one agent, one sitting, a few files. The builder sees only its ticket and does not explore: `brief`
  holds what it must know (input, output, an example), `read` exactly what it must read.
- `scope` is the files it owns; parallel tickets must not share files. A ready ticket that overlaps a building
  ticket's files waits. Shared interfaces go in an earlier ticket that others depend on.
- An open-ended ticket (a crash hunt, a spike) holds its files for hours: scope it to its notes and put the fixes
  in small tickets that depend on it.
- `accept` lines with ` :: <command>` are checked by swairm and land with no reviewer. Lines without one go to a
  reviewer: use them only when no command can prove it.
- A check tests only this ticket's changes: the tests or paths it touches, never the whole suite, a repo-wide
  lint or build. The gate runs the full suite on the base: a check that runs a command of the gate's is refused.
- `model` (optional; default: the repository's) builds the ticket: a name the agent command takes, such as
  `sonnet`. Guess `effort` (`20m`) and `weight` (`light`/`medium`/`heavy`). Other keys are kept.
- For the owner's board filters: `epic` is the feature, `type` is feature, bug, fix, test, docs or chore,
  `labels` are one to three tags. `swairm epic list` shows those in use: reuse them. A new one first:
  `swairm epic new "Name" --brief "what it is for"`.
