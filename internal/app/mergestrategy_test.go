package app

import (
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
