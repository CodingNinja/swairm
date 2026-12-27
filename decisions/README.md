# Decisions

Why swairm is the way it is: one file per decision, numbered in the order they were made. Each has its status and
date, the context, the decision, what follows from it and the options that were considered. [PLAN.md](../PLAN.md)
says what swairm does; these say why.

To record a new decision, add the next numbered file in the same shape: the date in the front matter, a `Status:`
line under the title, then Context, Decision, Consequences and Considered options. To change one, write a new
file with a line "Supersedes ADR-NNNN" under its status, and change the old one's status line to "Superseded by
ADR-NNNN": a decision is never edited into a different decision.

## The shape of the tool

- [0001 One Go binary, standard library only](0001-one-go-binary-standard-library-only.md)
- [0002 A feature goes in only when a real project needs it](0002-a-feature-goes-in-only-when-a-real-project-needs-it.md)
- [0003 State is JSON files in the git common dir](0003-state-is-json-files-in-the-git-common-dir.md)
- [0004 One daemon per machine, nothing installed into a repository](0004-one-daemon-per-machine.md)
- [0018 Swairm embeds nothing from one project or machine](0018-swairm-embeds-nothing-from-one-project-or-machine.md)
- [0089 The name guard leaves words the last release uses](0089-the-name-guard-leaves-words-the-last-release-uses.md), no-tag rule superseded by 0095
- [0095 The changelog stands in for a missing release tag](0095-the-changelog-stands-in-for-a-missing-release-tag.md)
- [0023 macOS first](0023-macos-first.md)
- [0024 Every limit is a setting](0024-every-limit-is-a-setting.md)
- [0072 A remote agent commands swairm over MCP](0072-a-remote-agent-commands-swairm-over-mcp.md)
- [0073 A remote agent sees a project's images over MCP](0073-a-remote-agent-sees-a-projects-images-over-mcp.md)
- [0074 A remote agent finds older images by words, folder and page](0074-a-remote-agent-finds-older-images-by-words-folder-and-page.md)
- [0075 A remote agent starts a queued job now or stops one](0075-a-remote-agent-starts-a-queued-job-now-or-stops-one.md)
- [0093 A Claude session on this machine speaks MCP over stdio](0093-a-claude-session-on-this-machine-speaks-mcp-over-stdio.md)
- [0094 The owner controls swairm from claude.ai through one Remote Control server per machine](0094-the-owner-controls-swairm-from-claude-ai.md), turning it on superseded by 0096
- [0096 Remote Control is on unless the owner turns it off](0096-remote-control-is-on-unless-the-owner-turns-it-off.md)
- [0098 The Remote Control server follows the login Claude Code works under](0098-the-remote-control-server-follows-the-login.md)
- [0076 Work waits for the usage reset, and a schedule releases held tickets](0076-work-waits-for-the-usage-reset-and-a-schedule-releases-held-tickets.md)
- [0091 A limit reset used by hand ends the usage wait](0091-a-limit-reset-used-by-hand-ends-the-usage-wait.md)
- [0077 A ticket whose builder ended waiting waits for the same thing](0077-a-ticket-whose-builder-ended-waiting-waits-for-the-same-thing.md)
- [0090 A project is built on another machine](0090-a-project-is-built-on-another-machine.md), one machine at a time superseded by 0097
- [0092 A project says how a machine is set up for it](0092-a-project-says-how-a-machine-is-set-up-for-it.md)
- [0097 A part of a project is built on another machine and merged back](0097-a-part-of-a-project-is-built-on-another-machine-and-merged-back.md)

## Spending few tokens

- [0005 The supervisor is a plain loop, not a manager agent](0005-the-supervisor-is-a-plain-loop.md)
- [0007 Waiting blocks inside the binary](0007-waiting-blocks-inside-the-binary.md)
- [0008 Outputs are short and start with a keyword](0008-outputs-are-short-and-start-with-a-keyword.md)
- [0009 Four short role cards](0009-four-short-role-cards.md)
- [0010 Agents hand over at 150k context](0010-agents-hand-over-at-150k-context.md), superseded by 0080
- [0080 A hand-over grows the ticket's limits, and agents are reminded every 150k](0080-a-hand-over-grows-the-tickets-limits.md)
- [0068 A ticket or a type of ticket can have its own context limit](0068-a-ticket-can-have-its-own-context-limit.md)
- [0070 A hand-over keeps the ticket's files and its turn](0070-a-hand-over-keeps-the-tickets-files-and-its-turn.md)
- [0019 Agents load only the tools they use](0019-agents-load-only-the-tools-they-use.md)
- [0034 The Week meter reads Claude Code's own login](0034-the-week-meter-reads-claude-codes-login.md)
- [0066 An answerer and an investigator fetch their task](0066-an-answerer-and-an-investigator-fetch-their-task.md), builders' start superseded by 0084
- [0084 A builder's instruction files go in its system prompt](0084-a-builders-instruction-files-go-in-its-system-prompt.md)
- [0036 CPU and memory are measured as Activity Monitor measures them](0036-cpu-and-memory-are-measured-as-activity-monitor-measures-them.md)

## Building and landing a ticket

- [0006 Checks land a ticket; a reviewer only where no command can prove it](0006-checks-land-a-ticket.md)
- [0011 One building ticket per file](0011-one-building-ticket-per-file.md)
- [0026 A start cut off by a restart is resumed at once](0026-a-start-cut-off-by-a-restart-is-resumed-at-once.md)
- [0027 A focus goes first, and other work fills free lanes](0027-a-focus-goes-first-and-other-work-fills-free-lanes.md)
- [0028 A feature is made with a description](0028-a-feature-is-made-with-a-description.md)
- [0029 A feature without a description gets one from the on-device model](0029-a-feature-without-a-description-gets-one-from-the-on-device-model.md)
- [0030 Focus adds a group](0030-focus-adds-a-group.md)
- [0031 A ticket someone waits on goes first](0031-a-ticket-someone-waits-on-goes-first.md)
- [0032 Each repository picks its merge strategy; builders always rebase](0032-each-repository-picks-its-merge-strategy.md)
- [0078 A landing changes only what the ticket changed](0078-a-landing-changes-only-what-the-ticket-changed.md)
- [0079 A conflict resolution is checked against the builder's own patch](0079-a-conflict-resolution-is-checked-against-the-builders-own-patch.md)
- [0033 The order tickets start in](0033-the-order-tickets-start-in.md)
- [0035 The board changes what a ticket asks only before it starts](0035-the-board-changes-what-a-ticket-asks-only-before-it-starts.md)
- [0043 A ticket that holds up a builder is told to land what it has](0043-a-ticket-that-holds-up-a-builder-is-told-to-land-what-it-has.md)
- [0081 A builder may move an acceptance line to its follow-up](0081-a-builder-may-move-an-acceptance-line-to-its-follow-up.md)
- [0046 A ticket's files give way to the ticket it waits on](0046-a-tickets-files-give-way-to-the-ticket-it-waits-on.md)
- [0048 A waiting builder lends its lane to the ticket it waits on](0048-a-waiting-builder-lends-its-lane-to-the-ticket-it-waits-on.md)
- [0050 A ticket held back hurries what holds it, in the tone of its priority](0050-a-ticket-held-back-hurries-what-holds-it.md)
- [0051 Tokens are priced as input, and the token budget says whose they are](0051-tokens-are-priced-as-input.md)
- [0012 Landing is one squashed commit under one lock](0012-landing-is-one-squashed-commit-under-one-lock.md), superseded by 0032
- [0013 A question goes to whoever can answer it, and the owner is notified](0013-a-question-goes-to-whoever-can-answer-it.md)
- [0037 Notifications go through Herald, and a question is answered from one](0037-notifications-go-through-herald-and-a-question-is-answered-from-one.md), threads superseded by 0038
- [0038 A ticket is one notification thread, and each event is told once](0038-a-ticket-is-one-notification-thread-each-event-told-once.md)
- [0039 The owner picks notifications by tag](0039-the-owner-picks-notifications-by-tag.md), superseded by 0041
- [0040 One question notification at a time](0040-one-question-notification-at-a-time.md)
- [0041 Notifications are picked with boxes to tick](0041-notifications-are-picked-with-boxes-to-tick.md)
- [0042 A notification opens what it is about](0042-a-notification-opens-what-it-is-about.md)
- [0047 Every notification about an open question is answered from](0047-every-notification-about-an-open-question-is-answered-from.md)
- [0049 A question to the conductor gets its own answerer](0049-a-question-to-the-conductor-gets-its-own-answerer.md)
- [0065 The next builder is handed what was sent since the last save](0065-the-next-builder-is-handed-what-was-sent-since-the-last-save.md)
- [0086 A message to everyone reaches tickets that start within a day](0086-a-message-to-everyone-reaches-tickets-that-start-within-a-day.md)
- [0087 A start that was cut off gives its messages back](0087-a-start-that-was-cut-off-gives-its-messages-back.md)
- [0015 A check tests only the ticket's own changes](0015-a-check-tests-only-the-tickets-own-changes.md)
- [0021 Checks run in the repository's environment only](0021-checks-run-in-the-repositorys-environment-only.md)
- [0022 Timing checks only warn](0022-timing-checks-only-warn.md)

## Keeping the base and the machine healthy

- [0025 The gate has a mode per repository](0025-the-gate-has-a-mode-per-repository.md)
- [0014 The gate runs daily and on request](0014-the-gate-runs-daily-and-on-request.md), superseded by 0025
- [0085 A card carries only the gate's newest notice](0085-a-card-carries-only-the-gates-newest-notice.md)
- [0016 Tickets keep landing while the base is red](0016-tickets-keep-landing-while-the-base-is-red.md)
- [0017 Three heavy jobs per machine, whatever the load](0017-three-heavy-jobs-per-machine.md), no setting per repository superseded by 0088
- [0088 A repository can have heavy slots of its own](0088-a-repository-can-have-heavy-slots-of-its-own.md)
- [0071 A light word keeps a command light](0071-a-light-word-keeps-a-command-light.md)
- [0044 The owner can run a waiting job now, past the heavy slots](0044-the-owner-can-run-a-waiting-job-now.md)
- [0045 A run that must queue for a heavy slot returns at once](0045-a-run-that-must-queue-returns-at-once.md)
- [0020 Stuck work: plain rules first, then a short investigator](0020-stuck-work-plain-rules-then-a-short-investigator.md)
- [0052 A landed ticket's worktree is kept as a spare for the next ticket](0052-a-landed-tickets-worktree-is-kept-as-a-spare.md)
- [0053 Network use is measured per process with nettop, on macOS](0053-network-use-is-measured-with-nettop.md)
- [0054 A watched ticket tells the owner everything](0054-a-watched-ticket-tells-the-owner-everything.md)
- [0055 A card's network is a running total](0055-a-cards-network-is-a-running-total.md)
- [0056 A failed check run is kept, and linked from its date](0056-a-failed-check-run-is-kept-and-linked-from-its-date.md)
- [0057 An activity log records where the time went](0057-an-activity-log-records-where-the-time-went.md)
- [0064 A token log records what each agent run used](0064-a-token-log-records-what-each-agent-run-used.md)
- [0058 A ticket carries a guess at its effort and weight](0058-a-ticket-carries-a-guess-at-its-effort-and-weight.md)
- [0082 A ticket sets its agent's effort level](0082-a-ticket-sets-its-agents-effort-level.md)
- [0083 Each repository's supervisor runs apart, and a worktree reset runs beside its pass](0083-each-repositorys-supervisor-runs-apart.md)
- [0059 A daily health check reports how a repository is set up](0059-a-daily-health-check-reports-how-a-repository-is-set-up.md), doctor-run rule superseded by 0060
- [0060 A doctor run by an agent notifies new health findings](0060-a-doctor-run-by-an-agent-notifies-new-health-findings.md)
- [0067 Long instruction files are a health finding](0067-long-instruction-files-are-a-health-finding.md)
- [0061 A builder is not told to hurry in its first ten minutes](0061-a-builder-is-not-hurried-in-its-first-ten-minutes.md)
- [0069 A builder told to wrap up is not told to hurry](0069-a-builder-told-to-wrap-up-is-not-hurried.md)
- [0062 Ignored and generated files are never locked](0062-ignored-and-generated-files-are-never-locked.md)

- [0063 Every acceptance check appears live in the transcript](0063-checks-appear-live-in-the-transcript.md)
