package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A conflict names the ticket that changed the files on the base, so the builder can read why before resolving.
func TestConflictNamesWhoChangedTheFiles(t *testing.T) {
	d := newRepo(t, `{"shared": ["shared.txt"]}`)
	write(t, filepath.Join(d, "shared.txt"), "base\n")
	git(d, "add", "-A")
	git(d, "commit", "-q", "-m", "shared")
	for _, id := range []string{"x", "y"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", "title "+id)
		sw(t, d, "", "start", id)
		write(t, filepath.Join(d, ".worktrees", id, "shared.txt"), id+"\n")
	}
	out, c := sw(t, filepath.Join(d, ".worktrees", "x"), "", "done")
	must(t, "LANDED x", out, c)
	wy := filepath.Join(d, ".worktrees", "y")
	out, c = sw(t, wy, "", "save", "edit")
	must(t, `changed there by: x "title x"; why: swairm ticket show x`, out, c)
	out, c = sw(t, wy, "", "done")
	must(t, "CONFLICT with main in: shared.txt", out, c)
	must(t, `changed there by: x "title x"; why: swairm ticket show x`, out, c)
	must(t, "git rebase main (never git merge)", out, c)

	// A commit made without a ticket is named by its hash and subject.
	git(d, "commit", "-q", "--allow-empty", "-m", "noop")
	write(t, filepath.Join(d, "shared.txt"), "owner\n")
	git(d, "commit", "-q", "-am", "owner edit")
	sw(t, wy, "", "save", "edit")
	out, c = sw(t, wy, "", "done")
	must(t, `"owner edit", x "title x"`, out, c)
}

// merge_strategy picks what lands: one squashed commit (default), the ticket's own commits, or a merge commit.
func TestMergeStrategy(t *testing.T) {
	for _, tc := range []struct{ strategy, want string }{
		{"", "a: title a|"},
		{"squash", "a: title a|"},
		{"rebase", "a: two|a: one|"},
		{"merge", "a: title a|a: two|a: one|"},
	} {
		t.Run(tc.strategy, func(t *testing.T) {
			cfg := ""
			if tc.strategy != "" {
				cfg = `{"merge_strategy": "` + tc.strategy + `"}`
			}
			d := newRepo(t, cfg)
			base := rev(d, "HEAD")
			sw(t, d, "", "ticket", "new", "--id", "a", "--title", "title a")
			sw(t, d, "", "start", "a")
			wt := filepath.Join(d, ".worktrees", "a")
			write(t, filepath.Join(wt, "one.txt"), "1\n")
			sw(t, wt, "", "save", "one")
			write(t, filepath.Join(wt, "two.txt"), "2\n")
			sw(t, wt, "", "save", "two")
			out, c := sw(t, wt, "", "done")
			must(t, "LANDED a", out, c)
			got := strings.ReplaceAll(mustGit(d, "log", "--format=%s", base+"..main"), "\n", "|") + "|"
			if got != tc.want {
				t.Errorf("landed %q, want %q", got, tc.want)
			}
			parents := strings.Fields(mustGit(d, "log", "-1", "--format=%p", "main"))
			if (tc.strategy == "merge") != (len(parents) == 2) {
				t.Errorf("tip of main has parents %v", parents)
			}
			if tc.strategy != "rebase" && mustGit(d, "log", "-1", "--format=%(trailers:key=Agent-Task,valueonly)", "main") != "a" {
				t.Errorf("tip of main has no Agent-Task trailer")
			}
		})
	}
	d := newRepo(t, "")
	out, c := sw(t, d, "", "config", "merge_strategy=octopus")
	must(t, "NOTE merge_strategy=\"octopus\" cannot be used: in effect squash", out, c)
}

// A commit made on the base while a ticket lands, after its rebase, is kept in every strategy: the landing is
// built again on it and changes only the ticket's files. A check commits c1 on the base, so landing's rebase has
// work to do; a post-rewrite hook then commits c2 in the moment between that rebase and the move.
func TestLandingKeepsABaseCommitMadeMeanwhile(t *testing.T) {
	for _, strategy := range []string{"squash", "rebase", "merge"} {
		t.Run(strategy, func(t *testing.T) {
			d := newRepo(t, `{"merge_strategy": "`+strategy+`"}`)
			tmp := t.TempDir()
			move, mark := filepath.Join(tmp, "move.sh"), filepath.Join(tmp, "mark")
			write(t, move, "unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE\ncd \"$1\" && echo \"$2\" > \"$2\" && git add \"$2\" && git commit -q -m \"$2 on the base\"\n")
			write(t, filepath.Join(d, ".git", "hooks", "post-rewrite"), fmt.Sprintf("#!/bin/sh\ncat >/dev/null\n[ -f %q ] || exit 0\nrm %q\nsh %q %q c2.txt\n", mark, mark, move, d))
			os.Chmod(filepath.Join(d, ".git", "hooks", "post-rewrite"), 0o755)
			sw(t, d, "", "ticket", "new", "--id", "a", "--title", "title a",
				"--accept", fmt.Sprintf("base moves :: sh %q %q c1.txt && touch %q", move, d, mark))
			sw(t, d, "", "start", "a")
			wt := filepath.Join(d, ".worktrees", "a")
			write(t, filepath.Join(wt, "a.txt"), "a\n")
			out, c := sw(t, wt, "", "done")
			must(t, "LANDED a", out, c)
			for _, f := range []string{"a.txt", "c1.txt", "c2.txt"} {
				if _, err := git(d, "cat-file", "-e", "main:"+f); err != nil {
					t.Fatalf("%s is not on the base after landing:\n%s\n%s", f, out, mustGit(d, "log", "--stat", "-4", "main"))
				}
			}
			if got := mustGit(d, "diff", "--name-only", "main^", "main"); got != "a.txt" {
				t.Fatalf("the landing changed %q, want only a.txt", got)
			}
		})
	}
}

// beyondOwn names what a landing commit changes that the ticket's own commits do not.
func TestBeyondOwn(t *testing.T) {
	d := newRepo(t, "")
	base := rev(d, "HEAD")
	write(t, filepath.Join(d, "mine.txt"), "1\n")
	write(t, filepath.Join(d, "theirs.txt"), "1\n")
	git(d, "add", "-A")
	git(d, "commit", "-q", "-m", "both")
	extra, err := beyondOwn(d, base, rev(d, "HEAD"), []string{"mine.txt"})
	if err != nil || strings.Join(extra, " ") != "theirs.txt" {
		t.Fatalf("beyondOwn = %v, %v; want theirs.txt", extra, err)
	}
}
