package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func treeRepo(t *testing.T, cfg string) (string, *Repo) {
	t.Helper()
	d, r := healthRepo(t, cfg)
	return d, r
}

// treeTicket makes a ticket and its worktree.
func treeTicket(t *testing.T, d string, r *Repo, id string) string {
	t.Helper()
	out, c := sw(t, d, "", "ticket", "new", "--id", id, "--title", id, "--scope", id+".txt", "--accept", "x :: true")
	must(t, "NEW "+id, out, c)
	if err := r.addWorktree(id); err != nil {
		t.Fatal(err)
	}
	return r.WorktreePath(id)
}

// treeSpare makes a spare worktree out of a throwaway ticket's.
func treeSpare(t *testing.T, r *Repo, name string) string {
	t.Helper()
	dst := r.WorktreePath(sparePrefix + name)
	if _, err := git(r.Main, "worktree", "add", "--quiet", "--detach", dst, "HEAD"); err != nil {
		t.Fatal(err)
	}
	return dst
}

func findingIDs(fs []Finding) string {
	var ids []string
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	return strings.Join(ids, ",")
}

func TestHealthTreeIgnoredTracked(t *testing.T) {
	d, r := treeRepo(t, `{"conduct": false}`)
	if fs := checkIgnoredTracked(r); len(fs) != 0 {
		t.Fatalf("clean: %+v", fs)
	}
	write(t, filepath.Join(d, "out", "report.txt"), "x")
	write(t, filepath.Join(d, "keep.txt"), "x")
	git(d, "add", "-f", "out/report.txt", "keep.txt")
	git(d, "commit", "-q", "-m", "files")
	if fs := checkIgnoredTracked(r); len(fs) != 0 {
		t.Fatalf("tracked but not ignored: %+v", fs)
	}
	write(t, filepath.Join(d, ".gitignore"), "out/\n")
	fs := checkIgnoredTracked(r)
	if len(fs) != 1 || fs[0].ID != "out/report.txt" || !strings.Contains(fs[0].Fix, "git rm --cached -- 'out/report.txt'") {
		t.Fatalf("findings: %+v", fs)
	}
	got := runChecks(r, []healthCheck{{"ignored-tracked", checkIgnoredTracked}})
	if len(got) != 1 || got[0].ID != "ignored-tracked:out/report.txt" || got[0].Severity != "warn" {
		t.Fatalf("through the runner: %+v", got)
	}
	found := false
	for _, c := range healthChecks {
		found = found || c.name == "ignored-tracked"
	}
	if !found {
		t.Fatal("not registered")
	}
}

func TestHealthTreeCheckLeftovers(t *testing.T) {
	_, r := treeRepo(t, `{"conduct": false}`)
	if fs := checkLeftovers(r); len(fs) != 0 {
		t.Fatalf("no spares: %+v", fs)
	}
	s := treeSpare(t, r, "a")
	if fs := checkLeftovers(r); len(fs) != 0 {
		t.Fatalf("clean spare: %+v", fs)
	}
	write(t, filepath.Join(s, "build", "a.o"), "x")
	write(t, filepath.Join(s, "build", "sub", "b.o"), "x")
	write(t, filepath.Join(s, "one.log"), "x")
	write(t, filepath.Join(s, "two.log"), "x")
	write(t, filepath.Join(s, "lonely.out"), "x")
	write(t, filepath.Join(s, "stray"), "x")
	write(t, filepath.Join(s, "cache", "ignored"), "x")
	os.WriteFile(filepath.Join(r.Common, "info", "exclude"), []byte("/.worktrees/\n/cache/\n"), 0o644)
	fs := checkLeftovers(r)
	if len(fs) != 1 {
		t.Fatalf("findings: %+v", fs)
	}
	f := fs[0]
	if !strings.Contains(f.Message, "6 untracked") {
		t.Fatalf("message: %s", f.Message)
	}
	want := "add to .gitignore: *.log  /build/  /lonely.out  /stray"
	if f.Fix != want {
		t.Fatalf("fix:\n got %s\nwant %s", f.Fix, want)
	}
	if strings.Contains(f.Message, "cache") {
		t.Fatalf("an ignored file is a leftover: %s", f.Message)
	}
	if got := runChecks(r, []healthCheck{{"check-leftovers", checkLeftovers}}); len(got) != 1 || got[0].ID != "check-leftovers" {
		t.Fatalf("id: %+v", got)
	}
}

func TestHealthTreeEnvMissing(t *testing.T) {
	d, r := treeRepo(t, `{"conduct": false}`)
	write(t, filepath.Join(d, ".gitignore"), "env/\nsmall/\nnested/\n")
	git(d, "add", ".gitignore")
	git(d, "commit", "-q", "-m", "ignore")
	os.MkdirAll(filepath.Join(d, "env"), 0o755)
	big, err := os.Create(filepath.Join(d, "env", "lib.bin"))
	if err != nil {
		t.Fatal(err)
	}
	big.Truncate(11 << 20)
	big.Close()
	write(t, filepath.Join(d, "small", "x"), "x")
	if fs := checkEnvMissing(r); len(fs) != 0 {
		t.Fatalf("no ticket worktree: %+v", fs)
	}
	wt := treeTicket(t, d, r, "a")
	fs := checkEnvMissing(r)
	if len(fs) != 1 || fs[0].ID != "env" || fs[0].Severity != "info" ||
		!strings.Contains(fs[0].Fix, `"worktree_reset"`) || !strings.Contains(fs[0].Fix, "command that makes env/") {
		t.Fatalf("findings: %+v", fs)
	}
	// Present in the newest worktree: nothing to say.
	os.MkdirAll(filepath.Join(wt, "env"), 0o755)
	if fs := checkEnvMissing(r); len(fs) != 0 {
		t.Fatalf("present in the worktree: %+v", fs)
	}
	os.RemoveAll(filepath.Join(wt, "env"))
	// With a worktree_reset the repository makes it itself.
	r.Cfg.WorktreeReset = "make env"
	if fs := checkEnvMissing(r); len(fs) != 0 {
		t.Fatalf("worktree_reset set: %+v", fs)
	}
}

func TestHealthTreeWorktrees(t *testing.T) {
	d, r := treeRepo(t, `{"conduct": false}`)
	if fs := checkWorktrees(r); len(fs) != 0 {
		t.Fatalf("clean: %+v", fs)
	}
	// A worktree git lists whose directory is gone.
	gone := treeTicket(t, d, r, "gone")
	os.RemoveAll(gone)
	fs := checkWorktrees(r)
	if findingIDs(fs) != "gone:gone" || fs[0].Fix != "swairm doctor --fix (it runs git worktree prune)" {
		t.Fatalf("gone: %+v", fs)
	}
	sw(t, d, "", "doctor", "--fix")
	if fs := checkWorktrees(r); len(fs) != 0 {
		t.Fatalf("after doctor --fix: %+v", fs)
	}
	// A ticket worktree whose ticket does not exist; the gate's own worktree is not one.
	os.MkdirAll(filepath.Join(d, ".worktrees", "nobody"), 0o755)
	os.MkdirAll(filepath.Join(d, ".worktrees", gateWorktree), 0o755)
	fs = checkWorktrees(r)
	if findingIDs(fs) != "orphan:nobody" || !strings.Contains(fs[0].Fix, "worktree remove --force") {
		t.Fatalf("orphan: %+v", fs)
	}
	os.RemoveAll(filepath.Join(d, ".worktrees", "nobody"))
	// Spares and landed worktrees over the limit together.
	old := worktreesMaxBytes
	worktreesMaxBytes = 3 << 20
	t.Cleanup(func() { worktreesMaxBytes = old })
	l := treeTicket(t, d, r, "done") // before the spare, or the ticket would take the spare's place
	f, _ := os.Create(filepath.Join(l, "big.bin"))
	f.Truncate(2 << 20)
	f.Close()
	if fs := checkWorktrees(r); len(fs) != 0 {
		t.Fatalf("under the limit: %+v", fs)
	}
	s := treeSpare(t, r, "s")
	f, _ = os.Create(filepath.Join(s, "big.bin"))
	f.Truncate(2 << 20)
	f.Close()
	if fs := checkWorktrees(r); len(fs) != 0 {
		t.Fatalf("a building ticket's worktree counts: %+v", fs)
	}
	if _, err := r.update("done", func(t *Ticket) error { t.State = Landed; return nil }); err != nil {
		t.Fatal(err)
	}
	fs = checkWorktrees(r)
	if findingIDs(fs) != "disk" || !strings.Contains(fs[0].Fix, "swairm doctor --fix") {
		t.Fatalf("disk: %+v", fs)
	}
	// Spares alone: doctor --fix would change nothing, so the fix does not name it.
	s2 := treeSpare(t, r, "s2")
	f, _ = os.Create(filepath.Join(s2, "big.bin"))
	f.Truncate(2 << 20)
	f.Close()
	os.RemoveAll(l)
	git(d, "worktree", "prune")
	if fs = checkWorktrees(r); findingIDs(fs) != "disk" || strings.Contains(fs[0].Fix, "doctor --fix") {
		t.Fatalf("disk with spares only: %+v", fs)
	}
	if size, over := treeSize(s, 1<<20); !over || size < 1<<20 {
		t.Fatalf("treeSize: %d %v", size, over)
	}
}

// A landed ticket's old worktree path that holds only files a process wrote after the worktree was retired is no
// worktree: doctor names it and --fix leaves it, and it is not reported as retired again and again.
func TestDoctorStrayFolderAtLandedPath(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "x", "--title", "x", "--scope", "x.txt")
	sw(t, d, "", "start", "x")
	wt := filepath.Join(d, ".worktrees", "x")
	write(t, filepath.Join(wt, "x.txt"), "x\n")
	sw(t, wt, "", "save", "x")
	out, c := sw(t, wt, "", "done")
	must(t, "LANDED x", out, c)
	sw(t, d, "", "doctor", "--fix") // retires the worktree
	if fileExists(filepath.Join(wt, ".git")) {
		t.Fatal("the landed worktree was not retired")
	}
	write(t, filepath.Join(wt, "data", "cache.db"), "late\n") // a process still writing to the old path
	out, _ = sw(t, d, "", "doctor", "--fix")
	must(t, "is no worktree", out, 0)
	if strings.Contains(out, "FIXED x landed") {
		t.Fatalf("a stray folder was said retired: %s", out)
	}
	if _, err := os.Stat(filepath.Join(wt, "data", "cache.db")); err != nil {
		t.Fatal("doctor --fix removed files it did not make")
	}
}

// A landed ticket's worktree is not retired while its job still runs there: moved from under the job, the job would
// write its files back at the old path. doctor --fix says which job and retires it once the job has ended.
func TestRetireWaitsForRunningJob(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "x", "--title", "x", "--scope", "x.txt")
	sw(t, d, "", "start", "x")
	wt := filepath.Join(d, ".worktrees", "x")
	write(t, filepath.Join(wt, "x.txt"), "x\n")
	sw(t, wt, "", "save", "x")
	out, c := sw(t, wt, "", "done")
	must(t, "LANDED x", out, c)
	r, _ := openRepo(d)
	os.MkdirAll(r.p("jobs"), 0o755)
	writeJSON(r.jobFile("long"), Job{Name: "long", Argv: []string{"bash", "-c", "sleep 1000"}, Dir: filepath.Join(wt, "tools"),
		Owner: "x", Pid: os.Getpid(), Started: time.Now(), Ran: time.Now()})
	if _, err := r.retireWorktree("x"); !errors.As(err, new(worktreeInUse)) {
		t.Fatalf("retired under a running job: %v", err)
	}
	out, _ = sw(t, d, "", "doctor", "--fix")
	must(t, "x landed: worktree kept while job long still runs in it", out, 0)
	if !fileExists(filepath.Join(wt, ".git")) {
		t.Fatal("doctor --fix moved the worktree from under the job")
	}
	j, _ := r.job("long")
	j.Ended = time.Now()
	writeJSON(r.jobFile("long"), j)
	out, _ = sw(t, d, "", "doctor", "--fix")
	must(t, "FIXED x landed: worktree retired", out, 0)
	if fileExists(filepath.Join(wt, ".git")) {
		t.Fatal("not retired once the job ended")
	}
	if b, _ := os.ReadFile(r.p("events.log")); !strings.Contains(string(b), "WORKTREE x") {
		t.Fatal("doctor's retirement is not in the events log")
	}
}
