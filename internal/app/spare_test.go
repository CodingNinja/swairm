package app

import (
	"path/filepath"
	"strings"
	"testing"
)

// A landed ticket's clean worktree is kept as a spare; the next ticket takes it on its own branch, with the ignored
// files the first one made still there. One with changes is neither kept nor removed.
func TestSpareWorktreeIsReused(t *testing.T) {
	d := newRepo(t, "")
	write(t, filepath.Join(d, ".gitignore"), "env/\n")
	git(d, "add", ".gitignore")
	git(d, "commit", "-q", "-m", "ignore env")
	r, err := openRepoQuiet(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		out, c := sw(t, d, "", "ticket", "new", "--id", id, "--title", "file "+id, "--scope", id+".txt", "--accept", id+" :: test -f "+id+".txt")
		must(t, "NEW "+id, out, c)
	}

	sw(t, d, "", "start", "a")
	wa := r.WorktreePath("a")
	write(t, filepath.Join(wa, "a.txt"), "a\n")
	write(t, filepath.Join(wa, "env", "bin", "tool"), "#!"+wa+"/env/bin/python\n")
	sw(t, wa, "", "save", "wrote a")
	out, c := sw(t, wa, "", "done", "made a")
	must(t, "LANDED", out, c)

	if spared, err := r.retireWorktree("a"); !spared || err != nil {
		t.Fatalf("clean landed worktree not kept as a spare: %v %v", spared, err)
	}
	if fileExists(wa) || len(r.spares()) != 1 {
		t.Fatalf("spare not in place: %v", r.spares())
	}

	out, c = sw(t, d, "", "start", "b")
	must(t, "STARTED b", out, c)
	wb := r.WorktreePath("b")
	if len(r.spares()) != 0 {
		t.Fatalf("spare not taken: %v", r.spares())
	}
	if br := mustGit(wb, "symbolic-ref", "--short", "HEAD"); br != r.Branch("b") {
		t.Fatalf("spare is on %q, want %q", br, r.Branch("b"))
	}
	if !fileExists(filepath.Join(wb, "a.txt")) {
		t.Fatal("spare is not at the base: a.txt missing")
	}
	if !fileExists(filepath.Join(wb, "env", "bin", "tool")) {
		t.Fatal("ignored file not kept in the spare")
	}

	write(t, filepath.Join(wb, "b.txt"), "b\n")
	sw(t, wb, "", "save", "wrote b")
	sw(t, wb, "", "done", "made b")
	write(t, filepath.Join(wb, "stray.txt"), "not saved\n")
	if _, err := r.retireWorktree("b"); err != errChanged || !fileExists(wb) {
		t.Fatalf("worktree with changes not kept in place: %v", err)
	}
	if strings.Contains(strings.Join(r.spares(), ","), "_spare-b") {
		t.Fatal("worktree with changes became a spare")
	}

	out, c = sw(t, d, "", "start", "c")
	must(t, "STARTED c", out, c)
	if br := mustGit(r.WorktreePath("c"), "symbolic-ref", "--short", "HEAD"); br != r.Branch("c") {
		t.Fatalf("new worktree without a spare is on %q", br)
	}
}

// worktree_reset runs in the ticket's worktree before the daemon starts its builder, and the builder is told the
// result and the end of the log; a failure says so; none set: nothing.
func TestWorktreeResetIsToldToTheBuilder(t *testing.T) {
	d := newRepo(t, `{"worktree_reset": "echo setting up $SWAIRM_TICKET; pwd"}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a")
	sw(t, d, "", "start", "a")
	r, _ := openRepoQuiet(d)
	got := r.resetWorktree("a")
	for _, want := range []string{"RESET ok", "setting up a", r.WorktreePath("a")} {
		if !strings.Contains(got, want) {
			t.Fatalf("want %q in:\n%s", want, got)
		}
	}
	r.Cfg.WorktreeReset = "echo broken; exit 3"
	if got := r.resetWorktree("a"); !strings.Contains(got, "RESET FAILED exit 3") || !strings.Contains(got, "broken") {
		t.Fatalf("failure not told:\n%s", got)
	}
	r.Cfg.WorktreeReset = ""
	if got := r.resetWorktree("a"); got != "" {
		t.Fatalf("no worktree_reset, yet: %q", got)
	}
}

// A plain folder at a landed ticket's path (a job wrote there after its worktree was retired) is no repository to
// git: retiring it refuses, and no git command run in it reaches the main checkout, whose HEAD stays on its branch.
func TestPlainFolderAtWorktreePathLeavesMainAlone(t *testing.T) {
	d := newRepo(t, "")
	r, err := openRepoQuiet(d)
	if err != nil {
		t.Fatal(err)
	}
	branch := mustGit(d, "symbolic-ref", "--short", "HEAD")
	plain := r.WorktreePath("gone")
	write(t, filepath.Join(plain, "data", "out.db"), "written after retiring\n")

	if _, err := r.retireWorktree("gone"); err != errNotWorktree {
		t.Fatalf("retiring a plain folder: %v, want errNotWorktree", err)
	}
	if _, err := git(plain, "checkout", "--quiet", "--detach"); err == nil {
		t.Fatal("git ran in a plain folder under .worktrees")
	}
	if _, err := git(filepath.Join(plain, "data"), "rev-parse", "--show-toplevel"); err == nil {
		t.Fatal("git found a repository above a plain folder under .worktrees")
	}
	if got := mustGit(d, "symbolic-ref", "--short", "HEAD"); got != branch {
		t.Fatalf("main checkout left %s: HEAD is %q", branch, got)
	}
	if !fileExists(filepath.Join(plain, "data", "out.db")) {
		t.Fatal("the plain folder's files were touched")
	}
}
