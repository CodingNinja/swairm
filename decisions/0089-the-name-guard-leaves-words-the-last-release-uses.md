---
date: 2026-12-22
---

# The name guard leaves words the last release uses

Status: Accepted. What it does with no tag to be found is superseded by
[ADR-0095](0095-the-changelog-stands-in-for-a-missing-release-tag.md).

## Context

A test fails on any tracked file that names a repository registered on this machine
([ADR-0018](0018-swairm-embeds-nothing-from-one-project-or-machine.md)). It takes each repository's name from its
folder. A repository was registered whose folder is called by a word swairm's own text uses, and the test failed
on every line with that word: 267 lines in 90 files, none of them about that repository. `make check` was red on
that machine for every change, so a real name among those lines would have gone unseen, and a check that is
always red gets passed by hand.

## Decision

A name that the last release already uses as a whole word is not looked for
([nonames_test.go](../cmd/swairm/nonames_test.go)). The last release is the newest tag the checkout's commit is
built on. The path of that repository's folder is still looked for, and so is every other name. The test says
which names it left, and it now reads every tracked file: `IDEAS.md` is no longer left out, as ADR-0018 asks.

## Consequences

- A folder called `build`, `test` or `site` no longer fails the check on a machine that has one.
- A change cannot hide a name by writing it first: a builder commits as it works, but a release is cut only by
  the owner, so a name written since the last release is found, committed or not.
- A project's name that got into a release would no longer be looked for. That takes a check that was red and
  passed anyway, and then a release; the name is public by then.
- With no tag to be found, as in a copy without tags, every name is looked for, as before.
  Superseded by ADR-0095: the changelog stands in for the tag.
- A word swairm starts to use after the last release, on a machine with a folder of that name, fails the check
  until the next release. Not seen yet.

## Considered options

- Leave a name the last release already uses. Chosen: it is a fact a change cannot move, and it covers every word swairm uses, common or rare.
- Leave a name found in more than some number of files. Rejected: the number is a guess, and a word swairm uses once would still fail the check.
- Leave a name that is in the system's word list. Rejected: a real project can be called by an ordinary word and would never be looked for, and the list lacks the short words of the trade.
- Leave a name the last commit already uses. Rejected: a builder commits as it works, so its own commit would clear the name it wrote.
- Have whoever registered the folder use a registry of its own. Rejected as the only answer: the check would still break on the next such folder.
