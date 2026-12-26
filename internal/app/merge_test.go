package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// commitOn commits files (path, content, ...; content "-" removes it) in dir as msg and returns the commit.
func commitOn(t *testing.T, dir, msg string, files ...string) string {
	t.Helper()
	for i := 0; i < len(files); i += 2 {
		if p := filepath.Join(dir, files[i]); files[i+1] == "-" {
			os.Remove(p)
		} else {
			write(t, p, files[i+1])
		}
	}
	git(dir, "add", "-A")
	if _, err := git(dir, "commit", "-q", "-m", msg); err != nil {
		t.Fatal(err)
	}
	return rev(dir, "HEAD")
}

// landedAs is the message of a commit a ticket landed as.
func landedAs(id, title string) string { return id + ": " + title + "\n\nAgent-Task: " + id }

// abc is a file of ten lines with line n (from 1) replaced: two sides that change lines far apart merge cleanly.
func abc(n int, by string) string {
	ls := strings.Split("a b c d e f g h i j", " ")
	if n > 0 {
		ls[n-1] = by
	}
	return strings.Join(ls, "\n") + "\n"
}

// twoLines is a repository with a file both.txt, and a worktree of the line, a branch that left main there.
func twoLines(t *testing.T, cfg string) (d, line string, r *Repo) {
	t.Helper()
	d = newRepo(t, cfg)
	commitOn(t, d, "both", "both.txt", abc(0, ""))
	line = filepath.Join(t.TempDir(), "line")
	if _, err := git(d, "worktree", "add", "-q", "-b", "line", line); err != nil {
		t.Fatal(err)
	}
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	return d, line, r
}

// asksMerge files the ticket that merges the line's tip.
func asksMerge(t *testing.T, r *Repo, line string, theirs ...*Ticket) *Ticket {
	t.Helper()
	tk, err := r.fileMerge(mergeAsk{Line: rev(line, "HEAD"), From: "elsewhere", What: "the search", Theirs: theirs})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// wantMerged checks that a merge ticket landed as one commit on old, the base's tip before it, with the line's tip
// as the second parent, and that its event was written once.
func wantMerged(t *testing.T, r *Repo, id, old string) {
	t.Helper()
	tk, _ := r.load(id)
	if tk.State != Landed || tk.Commit != rev(r.Main, "main") {
		t.Fatalf("%s is %s at %s, main is at %s", id, tk.State, tk.Commit, rev(r.Main, "main"))
	}
	if got, want := mustGit(r.Main, "log", "-1", "--format=%P|%s|%(trailers:key=Agent-Task,valueonly,separator=%x20)", "main"), fmt.Sprintf("%s %s|%s: %s|%s", old, tk.Merges, id, tk.Title, id); got != want {
		t.Fatalf("the landed commit is\n%s\nwant\n%s", got, want)
	}
	if n := strings.Count(readFile(r.p("events.log")), fmt.Sprintf("MERGED %s %s: %s", id, short(tk.Commit), tk.Title)); n != 1 {
		t.Fatalf("MERGED is in the events log %d times, want once", n)
	}
}

// fakeAgent is an agent that keeps what it was told in the file it returns, then runs script in its worktree.
func fakeAgent(t *testing.T, script string) (bin, told string) {
	t.Helper()
	dir := t.TempDir()
	bin, told = filepath.Join(dir, "agent"), filepath.Join(dir, "told")
	write(t, bin, "#!/bin/bash\n{ printf '%s\\n' \"$@\"; [ -t 0 ] || cat; } >> '"+told+"'\n"+script+"\necho '{\"type\":\"result\",\"total_cost_usd\":0.1}'\n")
	os.Chmod(bin, 0o755)
	return bin, told
}

func TestCleanMergeLandsWithNoAgent(t *testing.T) {
	agent, told := fakeAgent(t, "")
	d, line, r := twoLines(t, `{"agent": "`+agent+`", "lanes": 1, "gate": "test -f line.txt && test -f base.txt", "merge_check": "test -f line.txt && test -f base.txt"}`)
	commitOn(t, line, landedAs("s1", "search"), "both.txt", abc(1, "line"), "line.txt", "l\n")
	old := commitOn(t, d, landedAs("m1", "menu"), "both.txt", abc(10, "base"), "base.txt", "b\n")
	tk := asksMerge(t, r, line)
	out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
	must(t, "LANDING "+tk.ID, out, c)
	wantMerged(t, r, tk.ID, old)
	if got := readFile(filepath.Join(d, "both.txt")); !strings.HasPrefix(got, "line\n") || !strings.HasSuffix(got, "base\n") {
		t.Fatalf("both sides' changes should be in both.txt:\n%s", got)
	}
	if fileExists(told) || len(listJSON(r.p("agents"))) > 0 {
		t.Fatalf("an agent was started for a clean merge:\n%s", readFile(told))
	}
}

func TestMergeConflictIsResolvedByItsBuilder(t *testing.T) {
	d, line, r := twoLines(t, "")
	sw(t, d, "", "ticket", "new", "--id", "m1", "--title", "menu in red")
	commitOn(t, line, landedAs("s1", "search in blue"), "both.txt", abc(5, "line"), "same.txt", "line\n")
	old := commitOn(t, d, landedAs("m1", "menu in red"), "both.txt", abc(5, "base"), "same.txt", "base\n")
	sw(t, d, "", "ticket", "set", "m1", "state=cancelled")
	tk := asksMerge(t, r, line)
	wt := r.WorktreePath(tk.ID)

	card, c := sw(t, d, "", "start", tk.ID)
	must(t, "CONFLICTS in 2 file(s)", card, c)
	for _, f := range []string{"both.txt", "same.txt"} {
		must(t, "  "+f+` · on main by m1 "menu in red" · on the line by `, card, c)
	}
	must(t, `"s1: search in blue"`, card, c)
	if !merging(wt) || rev(wt, "MERGE_HEAD") != tk.Merges || len(unmerged(wt)) != 2 {
		t.Fatal("the merge should be left begun, both files in conflict")
	}
	// A builder that takes over finds the merge as it was left.
	write(t, filepath.Join(wt, "same.txt"), "half\n")
	card, c = sw(t, d, "", "start", tk.ID, "--force")
	must(t, "CONFLICTS in 2 file(s)", card, c)
	if readFile(filepath.Join(wt, "same.txt")) != "half\n" {
		t.Fatal("a resumed merge must be left as its builder left it")
	}
	// Saved with a marker left it is committed, said, and does not land.
	out, c := sw(t, wt, "", "save", "same.txt resolved; next both.txt")
	must(t, "WARN conflict markers are still in: both.txt", out, c)
	if merging(wt) {
		t.Fatal("save commits the merge")
	}
	out, c = sw(t, wt, "", "done", "all")
	must(t, "NOT DONE "+tk.ID, out, c)
	card, c = sw(t, d, "", "start", tk.ID, "--force")
	must(t, "FAILED a1", card, c)
	must(t, "conflict markers are still in: both.txt", card, c)

	write(t, filepath.Join(wt, "both.txt"), abc(5, "base and line"))
	out, c = sw(t, wt, "", "done", "both kept")
	must(t, "LANDED "+tk.ID, out, c)
	wantMerged(t, r, tk.ID, old)
	if got := readFile(filepath.Join(d, "both.txt")); got != abc(5, "base and line") {
		t.Fatalf("the resolution did not land:\n%s", got)
	}

	// Resolved to what the base has, no file changes, and the line is still merged.
	commitOn(t, line, "again", "both.txt", abc(5, "line again"))
	old = rev(d, "main")
	tk = asksMerge(t, r, line)
	out, c = sw(t, d, "", "start", tk.ID)
	must(t, "CONFLICTS in 1 file(s)", out, c)
	wt = r.WorktreePath(tk.ID)
	git(wt, "checkout", "--ours", "both.txt")
	out, c = sw(t, wt, "", "done", "the base's side is right")
	must(t, "LANDED "+tk.ID, out, c)
	wantMerged(t, r, tk.ID, old)

	// A line that is not here any more: on hold, not tried again for ever.
	commitOn(t, line, "third", "third.txt", "3\n")
	tk = asksMerge(t, r, line)
	r.update(tk.ID, func(t *Ticket) error { t.Merges = strings.Repeat("1", 40); return nil })
	out, c = sw(t, d, "", "start", tk.ID)
	must(t, tk.ID+" is on hold", out, c)
	if tk, _ = r.load(tk.ID); tk.State != Hold || tk.HoldReason == "" {
		t.Fatalf("want it on hold with a reason: %s %q", tk.State, tk.HoldReason)
	}
}

func TestMergeTicketOwnsNoFile(t *testing.T) {
	d, line, r := twoLines(t, "")
	commitOn(t, line, "search", "both.txt", abc(1, "line"), "line.txt", "l\n")
	sw(t, d, "", "ticket", "new", "--id", "o1", "--title", "holds both files", "--scope", "both.txt line.txt")
	sw(t, d, "", "start", "o1")
	o1 := r.WorktreePath("o1")
	write(t, filepath.Join(o1, "both.txt"), abc(10, "o1"))
	out, c := sw(t, o1, "", "save", "mine")
	must(t, "SAVED o1", out, c)

	tk := asksMerge(t, r, line)
	out, c = sw(t, d, "", "start", tk.ID)
	must(t, "the merge was clean", out, c)
	wt := r.WorktreePath(tk.ID)
	write(t, filepath.Join(wt, "line.txt"), "l and more\n")
	write(t, filepath.Join(wt, "free.txt"), "f\n")
	out, c = sw(t, wt, "", "save", "adapted")
	must(t, "SAVED "+tk.ID, out, c)
	if strings.Contains(out, "BUSY") {
		t.Fatalf("a merge ticket waits for no file:\n%s", out)
	}
	for _, f := range []string{"both.txt", "line.txt", "free.txt"} {
		if o := r.owner(f, "someone"); o == tk.ID {
			t.Fatalf("the merge ticket owns %s", f)
		}
	}
	// Another ticket takes a file the merge changes, and starts beside it.
	sw(t, d, "", "ticket", "new", "--id", "o2", "--title", "wants free.txt", "--scope", "free.txt")
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED o2", out, c)
	write(t, filepath.Join(r.WorktreePath("o2"), "free.txt"), "o2\n")
	out, c = sw(t, r.WorktreePath("o2"), "", "save", "taken")
	must(t, "SAVED o2", out, c)

	old := rev(d, "main")
	out, c = sw(t, wt, "", "done", "merged")
	must(t, "LANDED "+tk.ID, out, c)
	wantMerged(t, r, tk.ID, old)
	if r.owner("both.txt", "") != "o1" || r.owner("free.txt", "") != "o2" {
		t.Fatal("the other tickets keep their files")
	}
	// It starts after a red base's fix and before the rest, whatever their priority.
	fix, rest := &Ticket{ID: "z", Milestone: "fix", Priority: 3}, &Ticket{ID: "a", Priority: 0}
	m := &Ticket{ID: "merge-9", Merges: "x", Priority: 1}
	o := r.startOrder([]*Ticket{fix, rest, m})
	if !(o.rank(fix) < o.rank(m) && o.rank(m) < o.rank(rest)) {
		t.Fatalf("ranks: fix %d, merge %d, rest %d", o.rank(fix), o.rank(m), o.rank(rest))
	}
}

func TestMergeTakesABaseThatMoved(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	d, line, r := twoLines(t, `{"merge_check": "echo x >> '`+ran+`'"}`)
	runs := func() int { return strings.Count(readFile(ran), "x") }
	commitOn(t, line, "search", "both.txt", abc(1, "line"), "line.txt", "l\n")
	tk := asksMerge(t, r, line)
	sw(t, d, "", "start", tk.ID)
	wt := r.WorktreePath(tk.ID)
	built := rev(wt, "HEAD")
	if out, c := sw(t, wt, "", "_checks", tk.ID, built); c != 0 || runs() != 1 {
		t.Fatalf("the checks should pass (exit %d, %d runs):\n%s", c, runs(), out)
	}
	// Moved in a file the line does not change: merged in, and the checks count.
	old := commitOn(t, d, "other", "other.txt", "o\n")
	out, c := sw(t, wt, "", "done", "merged")
	must(t, "CHECKS PASSED at", out, c)
	must(t, "LANDED "+tk.ID, out, c)
	wantMerged(t, r, tk.ID, old)
	if runs() != 1 {
		t.Fatalf("the checks ran %d times, want once", runs())
	}
	if !inHistory(d, built, r.Branch(tk.ID)) && !inHistory(wt, built, "HEAD") {
		t.Fatal("what was built should never be rebased")
	}
	if readFile(filepath.Join(d, "other.txt")) != "o\n" || readFile(filepath.Join(d, "both.txt")) != abc(1, "line") {
		t.Fatal("both sides should be on the base")
	}

	// Moved in a file the line changes: merged in cleanly and checked again. Then once more, in conflict.
	commitOn(t, line, "more", "both.txt", abc(1, "line 2"))
	tk = asksMerge(t, r, line)
	sw(t, d, "", "start", tk.ID)
	wt = r.WorktreePath(tk.ID)
	sw(t, wt, "", "_checks", tk.ID, rev(wt, "HEAD"))
	was := runs()
	base := strings.Replace(abc(1, "line"), "j\n", "base\n", 1)
	commitOn(t, d, "same file", "both.txt", base)
	out, c = sw(t, wt, "", "save", "taken in")
	must(t, "SAVED "+tk.ID, out, c)
	if !inHistory(wt, "main", "HEAD") {
		t.Fatal("save should merge the base in")
	}
	if n, ok := r.stillPasses(wt, mustLoad(t, r, tk.ID), rev(wt, "HEAD")); ok || n != 0 {
		t.Fatal("checks do not count when the base changed a file of the line's")
	}
	old = commitOn(t, d, "same line", "both.txt", strings.Replace(base, "line\n", "base 1\n", 1))
	head := rev(wt, "HEAD")
	out, c = sw(t, wt, "", "done", "merged")
	must(t, "CONFLICT with main in: both.txt", out, c)
	must(t, "fix: git merge main, resolve, git add, git commit, then swairm done", out, c)
	must(t, "CONFLICTED "+tk.ID+" both.txt", readFile(r.p("events.log")), 0)
	if rev(wt, "HEAD") != head || merging(wt) || runs() != was {
		t.Fatal("a conflict leaves the branch as it was and runs no check")
	}
	git(wt, "merge", "main")
	write(t, filepath.Join(wt, "both.txt"), strings.Replace(base, "line\n", "both\n", 1))
	git(wt, "add", "-A")
	git(wt, "commit", "-q", "-m", "main merged in")
	out, c = sw(t, wt, "", "done", "resolved")
	must(t, "LANDED "+tk.ID, out, c)
	wantMerged(t, r, tk.ID, old)
	if runs() != was+1 {
		t.Fatalf("the resolution is checked: %d runs, want %d", runs(), was+1)
	}

	// Moved between done and the landing itself: land takes it in, or says the conflict.
	commitOn(t, line, "last", "line.txt", "l 3\n")
	tk = asksMerge(t, r, line)
	sw(t, d, "", "start", tk.ID)
	old = commitOn(t, d, "late", "late.txt", "x\n")
	if _, err := r.land(tk.ID); err != nil {
		t.Fatal(err)
	}
	wantMerged(t, r, tk.ID, old)
	commitOn(t, line, "last", "line.txt", "l 4\n")
	tk = asksMerge(t, r, line)
	sw(t, d, "", "start", tk.ID)
	commitOn(t, d, "late", "line.txt", "b 4\n")
	var b strings.Builder
	c, _ = r.landAndSay(&Env{Out: &b}, tk.ID)
	must(t, "CONFLICT with main in: line.txt", b.String(), c)
	must(t, "fix: git merge main", b.String(), c)
}

func TestMergeThatFailsItsCheckGetsABuilder(t *testing.T) {
	agent, told := fakeAgent(t, `echo x > fixed; swairm done "both work together now" >&2`)
	d, line, r := twoLines(t, `{"agent": "`+agent+`", "lanes": 1, "merge_check": "echo they do not fit; test -f fixed"}`)
	commitOn(t, line, "search", "line.txt", "l\n")
	old := commitOn(t, d, "menu", "base.txt", "b\n")
	tk := asksMerge(t, r, line)
	out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
	must(t, "LANDING "+tk.ID, out, c)
	must(t, "did not land by itself", out, c)
	wantMerged(t, r, tk.ID, old)
	card := readFile(told)
	must(t, "FAILED a2", card, 0)
	must(t, "they do not fit", card, 0)
	if n := len(listJSON(r.p("agents"))); n != 1 {
		t.Fatalf("%d agents ran, want one builder", n)
	}

	// The line thrown away: refused by done, and by the landing itself.
	commitOn(t, line, "more", "line.txt", "l 2\n")
	tk = asksMerge(t, r, line)
	sw(t, d, "", "start", tk.ID)
	wt := r.WorktreePath(tk.ID)
	git(wt, "reset", "-q", "--hard", "main")
	was := rev(d, "main")
	want := "REFUSED the line " + short(tk.Merges) + " is not in what you built"
	out, c = sw(t, wt, "", "done", "nothing")
	must(t, want, out, c)
	if _, err := r.land(tk.ID); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("land should refuse too: %v", err)
	}
	if c == 0 || rev(d, "main") != was {
		t.Fatal("nothing should have landed")
	}
}

func TestMergeBriefHasBothSides(t *testing.T) {
	d, line, r := twoLines(t, "")
	fork := rev(d, "main")
	var theirs []*Ticket
	var on, onBase []string
	for i := 0; i < 43; i++ {
		f := fmt.Sprintf("f%02d.txt", i)
		on, onBase = append(on, f, "line\n"), append(onBase, f, "base\n")
		theirs = append(theirs, &Ticket{ID: fmt.Sprintf("s%02d", i), Title: "search", Log: []Note{{At: time.Now(), Text: "first"}, {At: time.Now(), Text: fmt.Sprintf("searched %02d", i)}}})
	}
	tip := commitOn(t, line, "search", append(on, "theirs.txt", "x\n")...)
	sw(t, d, "", "ticket", "new", "--id", "m1", "--title", "menu in red")
	r.update("m1", func(t *Ticket) error { t.Log = append(t.Log, Note{time.Now(), "the menu is red now"}); return nil })
	commitOn(t, d, landedAs("m1", "menu in red"), append(onBase, "ours.txt", "x\n")...)
	for i := 0; i < 41; i++ {
		git(d, "commit", "-q", "--allow-empty", "-m", landedAs(fmt.Sprintf("n%02d", i), "nothing"))
	}
	git(d, "commit", "-q", "--allow-empty", "-m", "by hand, no ticket")

	tk := asksMerge(t, r, line, theirs...)
	if tk.ID != "merge-1" || tk.Title != "Merge the search built on elsewhere: 43 tickets" || tk.Type != "merge" || tk.Priority != 1 ||
		tk.Merges != tip || tk.EffortLevel != "high" || len(tk.Scope) != 0 || len(tk.Accept) != 1 {
		t.Fatalf("the ticket is wrong: %+v", tk)
	}
	if tk.Model != "fable" {
		t.Fatalf("model %q, want fable when agent_models.merger is unset", tk.Model)
	}
	b := tk.Brief
	for _, want := range []string{
		"Landed on the line since " + short(fork) + " (43):", `s00 "search": searched 00`, `s39 "search": searched 39`, "+3 more: git log --oneline " + short(fork) + ".." + short(tip),
		"Landed on main since " + short(fork) + " (42):", "n40: ", "+2 more: git log --oneline " + short(fork) + "..main",
		"Files both sides changed (43): f00.txt, ", "f39.txt +3 more: ", "swairm ticket show <id>", "git log -p " + short(fork) + "..main -- <file>", "git log -p " + short(fork) + ".." + short(tip) + " -- <file>",
	} {
		must(t, want, b, 0)
	}
	for _, not := range []string{"s40", "first", "f40.txt", "ours.txt", "theirs.txt", "by hand"} {
		if strings.Contains(b, not) {
			t.Fatalf("%q should not be in the brief:\n%s", not, b)
		}
	}
	// The command for the rest lists every file both sides changed.
	_, cmd, _ := strings.Cut(b, "+3 more: {")
	cmd, _, _ = strings.Cut(cmd, "\n")
	sh := exec.Command("sh", "-c", "{"+cmd)
	sh.Dir = d
	if out, err := sh.Output(); err != nil || len(lines(string(out))) != 43 {
		t.Fatalf("`{%s` should list 43 files:\n%s", cmd, out)
	}

	// Few of each: a base's ticket with its last note; the repository's model and check.
	r.Cfg.Models, r.Cfg.MergeCheck = map[string]string{"merger": "opus"}, "true"
	r.Cfg.Base = "main~42" // the base before the empty commits: m1 is the only landing
	if b := r.mergeBrief(mergeAsk{Line: tip, Fork: fork, From: "elsewhere", What: "x"}); !strings.Contains(b, `m1 "menu in red": the menu is red now`) {
		t.Fatalf("a landed ticket's last note is missing:\n%s", b)
	}
	r.Cfg.Base = "main"
	tk = asksMerge(t, r, line, theirs[0])
	if tk.Model != "opus" || len(tk.Accept) != 2 || tk.Accept[1].Run != "true" || !strings.HasSuffix(tk.Title, ": 1 ticket") {
		t.Fatalf("agent_models.merger and merge_check should count: %+v", tk)
	}
	if _, err := r.fileMerge(mergeAsk{Line: "nowhere"}); err == nil {
		t.Fatal("a line that is not here is refused")
	}
}
