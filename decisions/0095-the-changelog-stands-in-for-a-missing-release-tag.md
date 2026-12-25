---
date: 2026-12-25
---

# The changelog stands in for a missing release tag

Status: Accepted. Supersedes the rule of
[ADR-0089](0089-the-name-guard-leaves-words-the-last-release-uses.md) for a copy without tags.

## Context

The name guard does not look for a registered folder's name that the last release already uses as a word, and it
found the last release by its tag (0089). A copy of the repository sent to another machine
([ADR-0090](0090-a-project-is-built-on-another-machine.md)) has the commits but no tags. There every name was
looked for, so folders called `build` and `clone` failed the check on some 324 lines, and `make check` was red
for every ticket built on that machine.

## Decision

- With no tag to be found, the release is the commit that added the newest numbered section (`## X.Y.Z (date)`)
  of `CHANGELOG.md` as committed at HEAD; the oldest such commit, if several touched the heading. This changes
  0089's line "With no tag to be found, as in a copy without tags, every name is looked for".
- A tag, when there is one, still wins.
- With no such file, section or commit, every name is looked for, as before. So it is in a shallow copy: its
  oldest commit seems to have added every line, so the release cannot be told there.

## Consequences

- The check gives the same answer in a copy without tags as where the release was cut, but for words that came
  in between the section's commit and the tag.
- A name written after that commit is still found, committed or not, and so is every machine path.
- A change could move the release only by writing a numbered release section, which the owner does at a release.
  An ordinary change writes under `## Unreleased`, which does not count.

## Considered options

- The commit that added the newest numbered changelog section. Chosen: it is in the history every full copy has, and only a release writes it.
- Send the tags with the copy. Rejected as the only answer: copies already made, and those made another way, would still have none.
- A list of allowed words, or files to skip. Rejected: a real name could hide behind either, as 0089 says of word lists.
- The oldest commit of the copy, or the base branch. Rejected: the first lacks the words swairm has come to use since, and the second moves with every landing.
