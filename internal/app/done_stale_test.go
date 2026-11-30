package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Checks that passed still count after a rebase when the base changed only other files; a change to one of the
// ticket's files, by the base or by the builder, runs them again.
func TestPassedChecksSurviveUnrelatedLandings(t *testing.T) {
	d := newRepo(t, "")
	count := filepath.Join(t.TempDir(), "runs")
	runs := func() int {
		b, _ := os.ReadFile(count)
		return strings.Count(string(b), "x")
	}
	write(t, filepath.Join(d, "shared.txt"), "one\n\n\n\n\n\n\n\n\n\nten\n")
	git(d, "add", "-A")
	git(d, "commit", "-q", "-m", "shared")
	sw(t, d, "", "ticket", "new", "--id", "k", "--title", "k", "--accept", "counted :: echo x >> "+count)
	sw(t, d, "", "start", "k")
	wt := filepath.Join(d, ".worktrees", "k")
	check := func() {
		t.Helper()
		write(t, filepath.Join(wt, "k.txt"), "k\n")
		sw(t, wt, "", "save", "k")
		out, c := sw(t, wt, "k", "_checks", "k", rev(wt, "HEAD"))
		must(t, "a1 exit 0", out, c)
	}
	land := func(file, s string) {
		t.Helper()
		write(t, filepath.Join(d, file), s)
		git(d, "add", "-A")
		if _, err := git(d, "commit", "-q", "-m", "other "+file); err != nil {
			t.Fatal(err)
		}
	}

	// The builder changes a file after the checks ran: they run again.
	check()
	write(t, filepath.Join(wt, "k.txt"), "k2\n")
	sw(t, wt, "", "save", "k2")
	land("other.txt", "o\n")
	before := runs()
	out, c := sw(t, wt, "", "done")
	if strings.Contains(out, "CHECKS PASSED at") || runs() != before+1 {
		t.Fatalf("a builder's change must re-run the checks (runs %d -> %d):\n%s", before, runs(), out)
	}
	must(t, "LANDED k", out, c)

	// A second ticket: checks pass, then the base changes only other files. They count; no re-run.
	sw(t, d, "", "ticket", "new", "--id", "m", "--title", "m", "--accept", "counted :: echo x >> "+count)
	sw(t, d, "", "start", "m")
	wm := filepath.Join(d, ".worktrees", "m")
	write(t, filepath.Join(wm, "shared.txt"), "one\n\n\n\n\n\n\n\n\n\nten!\n")
	sw(t, wm, "", "save", "m")
	out, c = sw(t, wm, "m", "_checks", "m", rev(wm, "HEAD"))
	must(t, "a1 exit 0", out, c)
	land("unrelated.txt", "u\n")
	before = runs()
	out, c = sw(t, wm, "", "done")
	must(t, "CHECKS PASSED at", out, c)
	must(t, "LANDED m", out, c)
	if runs() != before {
		t.Fatalf("checks re-ran after an unrelated landing:\n%s", out)
	}

	// A third: the base changes the ticket's own file (another line, a clean rebase). The checks run again.
	sw(t, d, "", "ticket", "new", "--id", "n", "--title", "n", "--accept", "counted :: echo x >> "+count)
	sw(t, d, "", "start", "n")
	wn := filepath.Join(d, ".worktrees", "n")
	write(t, filepath.Join(wn, "shared.txt"), "ONE\n\n\n\n\n\n\n\n\n\nten!\n")
	sw(t, wn, "", "save", "n")
	sw(t, wn, "n", "_checks", "n", rev(wn, "HEAD"))
	land("shared.txt", "one\n\n\n\n\nfive\n\n\n\n\nten!\n")
	before = runs()
	out, c = sw(t, wn, "", "done")
	if strings.Contains(out, "CHECKS PASSED at") || runs() != before+1 {
		t.Fatalf("a base change to the ticket's file must re-run the checks:\n%s", out)
	}
	must(t, "LANDED n", out, c)
}

// A fix for a red base starts before other work of the same or higher priority whose ids sort first.
func TestRedBaseFixGoesFirst(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "aa-1", "--title", "other work", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "fix-1", "--title", "base is red", "--priority", "2", "--milestone", "fix")
	sw(t, d, "", "ticket", "new", "--id", "zz-1", "--title", "someone waits for me", "--priority", "2")
	// A live builder waits for zz-1 to land.
	r, _ := openRepo(d)
	os.MkdirAll(r.p("waits"), 0o755)
	writeJSON(r.p("waits", "someone.json"), waitRec{Who: "someone", Conds: []string{"landed:zz-1"}, Since: time.Now(), Pid: os.Getpid()})
	out, c := sw(t, d, "", "start", "--next")
	must(t, "STARTED fix-1", out, c)
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED zz-1", out, c)
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED aa-1", out, c)
}
