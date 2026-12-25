package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The tests build the real binary once, because jobs re-execute it detached.
func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "swairm-bin")
	bin := filepath.Join(dir, "swairm")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/swairm").CombinedOutput(); err != nil {
		panic(string(out))
	}
	os.Setenv("SWAIRM_SELF", bin)
	os.Setenv("SWAIRM_HOME", filepath.Join(dir, "home"))
	os.Setenv("HOME", filepath.Join(dir, "userhome")) // never touch the real ~/.claude (doctor --fix edits settings)
	os.Setenv("SWAIRM_NO_NOTIFY", "1")
	// A test that clears SWAIRM_NO_NOTIFY to check its notify command must still never reach the owner's real
	// Herald, in this process or in the detached swairm processes it starts: a silent herald comes first on PATH.
	fake := filepath.Join(dir, "fakebin")
	os.MkdirAll(fake, 0o755)
	os.WriteFile(filepath.Join(fake, "herald"), []byte("#!/bin/sh\ncase \"$1\" in list) echo '[]';; esac\n"), 0o755)
	// A daemon a test starts registers its board with berth: never the owner's real name, pointed at a test port.
	os.WriteFile(filepath.Join(fake, "berth"), []byte("#!/bin/sh\necho https://board.test\n"), 0o755)
	os.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	os.Setenv("SWAIRM_NO_DAEMON", "1")
	os.Setenv("SWAIRM_LISTEN", "127.0.0.1") // a daemon a test starts answers other machines on this one only
	os.Setenv("SWAIRM_NO_SUMMARY", "1")     // never compile or run the on-device model helper
	os.Setenv("SWAIRM_AGENT_CMD", "false")  // tests never start a real agent
	// A builder's own shell has the first three set, and a run or a check it starts the last two: the tests'
	// commands are the owner's, from a plain shell, unless a test says otherwise.
	os.Setenv("SWAIRM_AS", "")
	os.Setenv("SWAIRM_AGENT", "")
	os.Setenv("SWAIRM_HOOK", "")
	os.Setenv("SWAIRM_JOB", "")
	os.Setenv("SWAIRM_CHECK", "")
	os.Setenv("SWAIRM_LOAD", "0 0") // a quiet machine unless a test says otherwise: never the real load
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t", "GIT_CONFIG_GLOBAL": "/dev/null"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func newRepo(t *testing.T, cfg string) string {
	t.Helper()
	d := t.TempDir()
	d, _ = filepath.EvalSymlinks(d)
	// An author of the repository's own: a check runs without the test's git variables, and a machine whose git
	// can work out no author from its host's name failed every test whose check commits.
	for _, c := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "t"}, {"config", "user.email", "t@t"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		if _, err := git(d, c...); err != nil {
			t.Fatal(err)
		}
	}
	if cfg != "" {
		os.WriteFile(filepath.Join(d, "swairm.json"), []byte(cfg), 0o644)
		git(d, "add", "swairm.json")
		git(d, "commit", "-q", "-m", "cfg")
	}
	t.Cleanup(func() { jobsEnded(t, d) }) // runs before the TempDir is removed: cleanups run last first
	return d
}

// jobsEnded waits for every job started in the repository to end. A job (a gate run, a swairm run --bg) runs
// detached and was still writing into the repository while the test's TempDir was removed, so a slow machine
// failed the test with "directory not empty" though every check had passed. A runner saves Ended and then still
// writes its notification and its activity row, so a job that has just ended is waited for until its runner's
// process is gone too (for ten seconds at most: its process id may be another program's by then).
func jobsEnded(t *testing.T, dir string) {
	r, err := openRepoQuiet(dir)
	if err != nil {
		return
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var left, closing []string
		for _, f := range listJSON(r.p("jobs")) {
			var j Job
			if readJSON(f, &j) != nil || j.Pid == os.Getpid() { // a test fakes a live job with its own pid
				continue
			}
			if j.running() {
				left = append(left, j.Name)
			} else if !j.Ended.IsZero() && time.Since(j.Ended) < 10*time.Second && alive(j.Pid) {
				closing = append(closing, j.Name)
			}
		}
		if len(left)+len(closing) == 0 {
			return
		}
		if time.Now().After(deadline) {
			if len(left) > 0 {
				t.Errorf("jobs still running 30 s after the test: %v", left)
			}
			return
		}
	}
}

// reached waits until what holds, for ten seconds at most, and says whether it did. A test that starts another
// process uses it in place of a fixed sleep: how long that process takes to get there is the machine's business,
// and a slow one failed tests that had nothing wrong ("the wait asked again should count from ...: []").
func reached(what func() bool) bool {
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if what() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// sw runs one swairm command in dir as who ("" = by location) and returns its output and exit code.
func sw(t *testing.T, dir, who string, args ...string) (string, int) {
	t.Helper()
	var b bytes.Buffer
	code := Run(&Env{Out: &b, Cwd: dir, As: who}, args)
	return b.String(), code
}

func must(t *testing.T, want, out string, code int) {
	t.Helper()
	if !strings.Contains(out, want) {
		t.Fatalf("want %q in output (exit %d):\n%s", want, code, out)
	}
}

func write(t *testing.T, path, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTwoBuildersLandInParallel(t *testing.T) {
	d := newRepo(t, "")
	out, c := sw(t, d, "", "ticket", "new", "--id", "a", "--title", "file a", "--scope", "a.txt", "--accept", "a exists :: test -f a.txt")
	must(t, "NEW a", out, c)
	out, c = sw(t, d, "", "ticket", "new", "--id", "b", "--title", "file b", "--scope", "b.txt", "--accept", "b exists :: test -f b.txt", "--deps", "")
	must(t, "NEW b", out, c)

	var wg sync.WaitGroup
	results := map[string]string{}
	var mu sync.Mutex
	for _, id := range []string{"a", "b"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			out, _ := sw(t, d, "", "start", id)
			wt := filepath.Join(d, ".worktrees", id)
			write(t, filepath.Join(wt, id+".txt"), id+"\n")
			o2, _ := sw(t, wt, "", "save", "wrote "+id)
			o3, _ := sw(t, wt, "", "done", "made "+id)
			mu.Lock()
			results[id] = out + o2 + o3
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	for id, out := range results {
		must(t, "STARTED "+id, out, 0)
		must(t, "LANDED "+id, out, 0)
	}
	for _, f := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(d, f)); err != nil {
			t.Fatalf("%s not on main in the main checkout: %v", f, err)
		}
	}
	log := mustGit(d, "log", "--format=%s", "main")
	if !strings.Contains(log, "a: file a") || !strings.Contains(log, "b: file b") {
		t.Fatalf("want one squashed commit per ticket:\n%s", log)
	}
	out, _ = sw(t, d, "", "status")
	must(t, "2 landed", out, 0)
}

func TestOwnedFileIsRefused(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--scope", "lib/**")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "b")
	sw(t, d, "", "start", "a")
	sw(t, d, "", "start", "b")
	wb := filepath.Join(d, ".worktrees", "b")
	write(t, filepath.Join(wb, "lib", "x.go"), "package lib\n")
	out, c := sw(t, wb, "", "save", "touch lib")
	must(t, "BUSY lib/x.go is owned by a", out, c)
	if c == 0 {
		t.Fatal("save should fail")
	}
	// An unowned file is locked by the first ticket to save it.
	os.Remove(filepath.Join(wb, "lib", "x.go"))
	write(t, filepath.Join(wb, "notes.md"), "b\n")
	out, c = sw(t, wb, "", "save", "notes")
	must(t, "SAVED b", out, c)
	wa := filepath.Join(d, ".worktrees", "a")
	write(t, filepath.Join(wa, "notes.md"), "a\n")
	out, _ = sw(t, wa, "", "save", "notes too")
	must(t, "BUSY notes.md is owned by b", out, 1)
	// wait free: returns once b lands.
	out, c = sw(t, wb, "", "done")
	must(t, "LANDED b", out, c)
	out, _ = sw(t, wa, "", "wait", "--for", "0.05", "free:notes.md")
	must(t, "FREE notes.md", out, 0)
}

func TestFailingCheckThenFix(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "f", "--title", "f", "--accept", "has ok :: grep -q ok f.txt")
	sw(t, d, "", "start", "f")
	wt := filepath.Join(d, ".worktrees", "f")
	write(t, filepath.Join(wt, "f.txt"), "nope\n")
	out, c := sw(t, wt, "", "done")
	must(t, "a1 FAIL exit 1", out, c)
	must(t, "NOT DONE f", out, c)
	write(t, filepath.Join(wt, "f.txt"), "ok\n")
	out, c = sw(t, wt, "", "done", "fixed")
	must(t, "a1 PASS", out, c)
	must(t, "LANDED f", out, c)
}

func TestReviewBounceAccept(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "r", "--title", "needs eyes", "--accept", "the docs read well")
	sw(t, d, "", "start", "r")
	wt := filepath.Join(d, ".worktrees", "r")
	write(t, filepath.Join(wt, "README.md"), "hi\n")
	out, c := sw(t, wt, "", "done", "wrote docs")
	must(t, "SUBMITTED r", out, c)
	out, _ = sw(t, d, "reviewer", "wait", "--for", "0.05")
	must(t, "REVIEW r", out, 0)
	out, _ = sw(t, d, "reviewer", "review", "r")
	must(t, "a1 MANUAL", out, 0)
	must(t, "README.md", out, 0)
	out, _ = sw(t, d, "reviewer", "review", "r", "bounce", "say more than hi")
	must(t, "BOUNCED r (1)", out, 0)
	out, _ = sw(t, d, "", "start", "r")
	must(t, "BOUNCED r", out, 0)
	must(t, "say more than hi", out, 0)
	write(t, filepath.Join(wt, "README.md"), "hello, and more\n")
	out, _ = sw(t, wt, "", "done")
	must(t, "SUBMITTED r", out, 0)
	out, c = sw(t, d, "reviewer", "review", "r", "accept")
	must(t, "LANDED r", out, c)
}

func TestQuestionsAndMessages(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "q", "--title", "q")
	sw(t, d, "", "start", "q")
	wt := filepath.Join(d, ".worktrees", "q")
	out, _ := sw(t, wt, "", "ask", "conductor", "which port?")
	must(t, "ASKED Q1 to conductor", out, 0)
	done := make(chan string)
	go func() { o, _ := sw(t, wt, "", "wait", "--for", "0.2", "answer:1"); done <- o }()
	out, _ = sw(t, d, "conductor", "inbox")
	must(t, "Q1 q>conductor: which port?", out, 0)
	out, _ = sw(t, d, "conductor", "answer", "1", "use 8080")
	must(t, "ANSWERED Q1", out, 0)
	must(t, "ANSWER Q1 by conductor: use 8080", <-done, 0)
	// Messages show at the top of the receiver's next command, once.
	sw(t, d, "conductor", "msg", "q", "rebase soon")
	out, _ = sw(t, wt, "", "status")
	must(t, "MSG conductor>q", out, 0)
	out, _ = sw(t, wt, "", "status")
	if strings.Contains(out, "rebase soon") {
		t.Fatal("message shown twice")
	}
	// Human questions with a default do not block; the conductor sees them.
	out, _ = sw(t, wt, "", "ask", "human", "ship blue?", "--default", "blue")
	must(t, "Go on with the default", out, 0)
	out, _ = sw(t, d, "conductor", "wait", "--for", "0.05")
	must(t, "ship blue? (default: blue)", out, 0)
	out, _ = sw(t, d, "", "msg", "owner:nothing", "x")
	must(t, "nobody owns nothing", out, 1)
}

func TestStaleClaimIsResumed(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "s", "--title", "s")
	sw(t, d, "", "start", "s")
	wt := filepath.Join(d, ".worktrees", "s")
	write(t, filepath.Join(wt, "s.txt"), "half\n")
	sw(t, wt, "", "save", "half done; next: finish s.txt")
	out, c := sw(t, d, "", "start", "s")
	must(t, "BUSY s", out, c)
	if c != 3 {
		t.Fatalf("BUSY exits 3, got %d", c)
	}
	r, _ := openRepo(d)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(r.p("alive", "s"), old, old)
	out, _ = sw(t, d, "", "status")
	must(t, "STALE", out, 0)
	out, _ = sw(t, d, "", "doctor", "--fix")
	must(t, "FIXED s building but not heard", out, 0)
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "RESUMING s", out, 0)
	must(t, "half done; next: finish s.txt", out, 0)
}

// A start cut off between marking the ticket building and starting its builder (the daemon restarted by a deploy
// mid checkout) leaves a fresh heartbeat and nobody on the ticket. It is taken again at once, not after
// stale_minutes; a start still in progress is not.
func TestCutStartIsResumedAtOnce(t *testing.T) {
	d := newRepo(t, "")
	for _, id := range []string{"ok", "dead", "old", "live", "next", "late", "fresh"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id, "--scope", id+".txt")
	}
	r, _ := openRepo(d)
	gone := exec.Command("true")
	gone.Run()
	deadPid := gone.Process.Pid
	cut := func(id string, pid int) { // building, just heard from, no worktree; pid 0: no mark (an older binary)
		r.update(id, func(t *Ticket) error { t.State = Building; return nil })
		r.touch(id)
		if pid != 0 {
			write(t, r.p("starting", id), fmt.Sprint(pid))
		}
	}

	out, c := sw(t, d, "", "start", "ok")
	must(t, "STARTED ok", out, c)
	if fileExists(r.p("starting", "ok")) || r.heard("ok") > time.Minute {
		t.Fatal("a finished start drops its mark and the ticket counts as heard from")
	}

	cut("dead", deadPid)
	out, c = sw(t, d, "", "start", "dead")
	must(t, "STARTED dead", out, c)
	cut("old", 0)
	out, c = sw(t, d, "", "start", "old")
	must(t, "STARTED old", out, c)

	cut("live", os.Getpid()) // the process starting it is still at work
	out, c = sw(t, d, "", "start", "live")
	must(t, "BUSY live", out, c)

	// Killed after the worktree was made, before the builder ran: resumed ahead of new work.
	sw(t, d, "", "start", "late")
	write(t, r.p("starting", "late"), fmt.Sprint(deadPid))
	out, c = sw(t, d, "", "start", "--next")
	must(t, "RESUMING late", out, c)

	// The daemon holds the mark until its builder runs.
	var b bytes.Buffer
	Run(&Env{Out: &b, Cwd: d, As: "main", holdStart: true}, []string{"start", "next"})
	must(t, "STARTED next", b.String(), 0)
	if !fileExists(r.p("starting", "next")) || r.heard("next") > time.Minute {
		t.Fatal("a held mark of a live process: started, not cut off")
	}

	cut("fresh", deadPid)
	var fresh boardTicket
	for _, bt := range r.boardState().Tickets {
		if bt.ID == "fresh" {
			fresh = bt
		}
	}
	if !fresh.Cut || !fresh.Stale {
		t.Fatalf("the board shows a cut-off start: %+v", fresh)
	}
}

func TestNextPicksReadyByPriority(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "low", "--title", "low", "--priority", "3")
	sw(t, d, "", "ticket", "new", "--id", "high", "--title", "high", "--priority", "1", "--deps", "low")
	sw(t, d, "", "ticket", "new", "--id", "mid", "--title", "mid", "--priority", "2")
	out, _ := sw(t, d, "", "start", "--next")
	must(t, "STARTED mid", out, 0)
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED low", out, 0)
	out, c := sw(t, d, "", "start", "--next")
	must(t, "NONE ready (1 waiting on deps, 0 on files a building ticket owns, 2 building)", out, c)
}

func TestRunAndWaitJob(t *testing.T) {
	d := newRepo(t, "")
	out, c := sw(t, d, "", "run", "--", "echo", "hello")
	must(t, "DONE job:main-1 exit 0", out, c)
	must(t, "hello", out, c)
	// The 0.6 s deadline starts only once the job has started, which takes a while on a busy CI runner.
	out, _ = sw(t, d, "", "run", "--name", "slow", "--for", "0.01", "--heavy", "--", "sleep 3; echo finished")
	must(t, "RUNNING job:slow", out, 0)
	out, c = sw(t, d, "", "wait", "--for", "0.2", "job:slow")
	must(t, "DONE job:slow exit 0", out, c)
	must(t, "finished", out, c)
	out, c = sw(t, d, "", "run", "--", "exit 3")
	must(t, "FAIL job:main-2 exit 3", out, c)
}

// A job's description: set when it starts or while it runs, kept when it ends and on a restart, shown on the board.
func TestJobDescription(t *testing.T) {
	d := newRepo(t, "")
	r, _ := openRepo(d)
	out, c := sw(t, d, "", "run", "--bg", "--name", "web", "--desc", "Serves the app on localhost:3000", "--", "sleep 1")
	must(t, "STARTED job:web", out, c)
	if j, _ := r.job("web"); j.Desc != "Serves the app on localhost:3000" {
		t.Fatalf("desc at start: %q", j.Desc)
	}
	out, c = sw(t, d, "", "run", "--name", "web", "--desc", "Serves the app on **localhost:3001**")
	must(t, "DESCRIBED job:web", out, c)
	if b := r.boardJobs(); len(b) != 1 || b[0].Desc != "Serves the app on **localhost:3001**" {
		t.Fatalf("the board's jobs: %+v", b)
	}
	sw(t, d, "", "wait", "--for", "0.2", "job:web")
	j, _ := r.job("web")
	if j.Ended.IsZero() || j.Desc != "Serves the app on **localhost:3001**" {
		t.Fatalf("the description set while it ran is lost when it ends: %+v", j)
	}
	if _, err := r.restartJobByOwner(j); err != nil {
		t.Fatal(err)
	}
	if j, _ := r.job("web"); j.Desc != "Serves the app on **localhost:3001**" {
		t.Fatalf("a restart dropped the description: %q", j.Desc)
	}
	sw(t, d, "", "wait", "--for", "0.2", "job:web") // ended before the test's folder is removed
	if out, c := sw(t, d, "", "run", "--name", "nojob", "--desc", "x"); c == 0 {
		t.Fatalf("described a job that does not exist: %s", out)
	}
}

func TestGateFilesFixTicket(t *testing.T) {
	d := newRepo(t, `{"gate": "test ! -f bad.txt", "gate_at": "03:00"}`)
	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	wt := filepath.Join(d, ".worktrees", "bad")
	write(t, filepath.Join(wt, "bad.txt"), "x\n")
	out, _ := sw(t, wt, "", "done")
	must(t, "LANDED bad", out, 0)
	// An argument never starts the gate: `gate --status` once ran a ten-minute gate in a live project.
	if out, c := sw(t, d, "", "gate", "--status"); c == 0 || !strings.Contains(out, "USAGE") {
		t.Fatalf("gate with an argument must refuse, got %d %q", c, out)
	}
	if out, _ := sw(t, d, "", "status"); strings.Contains(out, "RED") {
		t.Fatalf("a refused gate must not run: %q", out)
	}
	out, c := sw(t, d, "", "gate")
	must(t, "RED", out, c)
	must(t, "fix-1", out, c)
	out, _ = sw(t, d, "", "ticket", "list")
	must(t, "fix-1", out, 0)
	must(t, "p1", out, 0)
	out, _ = sw(t, d, "", "status")
	must(t, "RED since bad", out, 0)
	// Landing the fix does not run the gate; status says it is not re-tested, and `swairm gate` clears that.
	sw(t, d, "", "start", "fix-1")
	wf := filepath.Join(d, ".worktrees", "fix-1")
	os.Remove(filepath.Join(wf, "bad.txt"))
	out, c = sw(t, wf, "", "done", "removed bad.txt")
	must(t, "LANDED fix-1", out, c)
	out, _ = sw(t, d, "", "status")
	must(t, "red, fix-1 landed, not re-tested yet: the gate runs daily at 03:00, or swairm gate", out, 0)
	out, c = sw(t, d, "", "gate")
	must(t, "GREEN", out, c)
	out, _ = sw(t, d, "", "status")
	if strings.Contains(out, "red") || strings.Contains(out, "RED") || !strings.Contains(out, "green") {
		t.Fatalf("the gate by hand should have gone green after the fix landed:\n%s", out)
	}
}

func TestImportTicketForms(t *testing.T) {
	d := newRepo(t, "")
	f := filepath.Join(t.TempDir(), "plan.json")
	write(t, f, `{"milestone":"M1","tasks":[
	 {"id":"k-1","title":"first","model":"haiku","accept":"works :: true","review":"lead","covers":["M1.1"]},
	 {"id":"k-2","title":"second","accept":[{"text":"x","run":"true","trusted":true},"looks right"],"deps":["k-1"]}]}`)
	out, c := sw(t, d, "", "ticket", "import", f)
	must(t, "IMPORTED 2", out, c)
	out, _ = sw(t, d, "", "ticket", "show", "k-1")
	for _, w := range []string{`"model": "haiku"`, `"covers"`, `"review": true`, `"milestone": "M1"`, `"run": "true"`} {
		must(t, w, out, 0)
	}
	out, _ = sw(t, d, "", "ticket", "list")
	must(t, "k-2        waiting", out, 0)
	exp := t.TempDir()
	out, _ = sw(t, d, "", "ticket", "export", exp)
	must(t, "EXPORTED 2", out, 0)
	b, _ := os.ReadFile(filepath.Join(exp, "k-1.json"))
	if !strings.Contains(string(b), "covers") {
		t.Fatal("unknown fields must survive export")
	}
}

func TestConflictAtDone(t *testing.T) {
	d := newRepo(t, `{"shared": ["shared.txt"]}`)
	write(t, filepath.Join(d, "shared.txt"), "base\n")
	git(d, "add", "-A")
	git(d, "commit", "-q", "-m", "shared")
	for _, id := range []string{"x", "y"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
		sw(t, d, "", "start", id)
		write(t, filepath.Join(d, ".worktrees", id, "shared.txt"), id+"\n")
	}
	out, _ := sw(t, filepath.Join(d, ".worktrees", "x"), "", "done")
	must(t, "LANDED x", out, 0)
	out, c := sw(t, filepath.Join(d, ".worktrees", "y"), "", "done")
	must(t, "CONFLICT with main in: shared.txt", out, c)
}

func TestRoleCardsAreShort(t *testing.T) {
	for _, r := range []string{"builder", "reviewer", "conductor", "planner"} {
		var b bytes.Buffer
		if Run(&Env{Out: &b}, []string{"role", r}) != 0 {
			t.Fatalf("role %s", r)
		}
		if b.Len() > 2100 {
			t.Errorf("role %s is %d bytes; keep cards short (they are read by every agent)", r, b.Len())
		}
	}
}

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		p, path string
		want    bool
	}{
		{"src/**", "src/a/b.go", true}, {"src/*.go", "src/a/b.go", false}, {"src/*.go", "src/b.go", true},
		{"src", "src/x", true}, {"src", "srcx", false}, {"**/*.md", "a/b/c.md", true}, {"**/*.md", "c.md", true},
	}
	for _, c := range cases {
		if got := match(c.p, c.path); got != c.want {
			t.Errorf("match(%q,%q)=%v", c.p, c.path, got)
		}
	}
}

// The owner's flow: any session adds tickets at any time; idle builder lanes pick them up as their deps land.
func TestTicketsFromAnotherSessionArePickedUp(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "p", "--title", "first")
	sw(t, d, "", "ticket", "new", "--id", "q", "--title", "after p", "--deps", "p")
	out, _ := sw(t, d, "", "start", "--next")
	must(t, "STARTED p", out, 0)
	out, c := sw(t, d, "", "start", "--next")
	must(t, "NONE ready", out, c)
	lane := make(chan string)
	go func() { o, _ := sw(t, d, "", "wait", "--for", "0.2", "ready"); lane <- o }()
	time.Sleep(300 * time.Millisecond)
	out, _ = sw(t, filepath.Join(d, ".worktrees", "p"), "", "done")
	must(t, "LANDED p", out, 0)
	must(t, "READY q", <-lane, 0)
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED q", out, 0)
	// A planning session elsewhere adds more work; nobody has to be told.
	sw(t, d, "planner", "ticket", "new", "--id", "z", "--title", "late idea", "--deps", "ghost")
	out, _ = sw(t, d, "", "status")
	must(t, "UNKNOWN DEPS", out, 0)
	sw(t, d, "planner", "ticket", "new", "--id", "ghost", "--title", "the missing dep")
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED ghost", out, 0)
}

// conduct with a fake agent: builders land their tickets, the coordinator answers, a big context gets WRAP UP.
func TestConductRunsAgents(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, `#!/bin/bash
ctx=1000; [ -f "$PWD/big" ] && ctx=200000
echo '{"type":"assistant","message":{"usage":{"input_tokens":5,"cache_read_input_tokens":'$ctx',"cache_creation_input_tokens":0}}}'
case "$SWAIRM_AS" in
conductor) for n in $(swairm inbox | grep -o '^Q[0-9]*' | tr -d Q); do swairm answer $n "yes, go"; done ;;
reviewer) for id in $(swairm review | awk '{print $1}'); do swairm review $id accept >/dev/null; done ;;
*) [ "$ctx" = 200000 ] && sleep 2; t=$(basename "$PWD"); echo "$t" > "$t.out"; swairm done "fake built $t" >&2 ;;
esac
echo '{"type":"result","total_cost_usd":0.25,"result":"done"}'
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 2}`)
	sw(t, d, "", "ticket", "new", "--id", "c1", "--title", "one", "--accept", "out :: test -f c1.out")
	sw(t, d, "", "ticket", "new", "--id", "c2", "--title", "two", "--deps", "c1")
	sw(t, d, "", "ticket", "new", "--id", "c3", "--title", "three", "--accept", "a person checks it")
	sw(t, d, "someone", "ask", "conductor", "ok to proceed?")
	out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
	must(t, "STOPPED", out, c)
	out, _ = sw(t, d, "", "ticket", "list", "--all")
	for _, id := range []string{"c1", "c2", "c3"} {
		must(t, id+"         landed", out, 0)
	}
	r, _ := openRepo(d)
	if q := r.questions(); len(q) != 1 || q[0].Answer != "yes, go" {
		t.Fatalf("coordinator did not answer: %+v", q)
	}
	tk, _ := r.load("c1")
	if tk.Cost != 0.25 {
		t.Fatalf("cost not recorded: %v", tk.Cost)
	}
	// An agent past max_context is told to wrap up.
	sw(t, d, "", "ticket", "new", "--id", "big", "--title", "big")
	sw(t, d, "", "start", "big")
	write(t, filepath.Join(d, ".worktrees", "big", "big"), "")
	sw(t, d, "", "ticket", "set", "big", "state=open")
	out, _ = sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
	must(t, "WRAP UP builder-big", out, 0)
}

// The machine daemon: creating tickets turns agents on, the daemon builds them, the board shows and answers.
func TestDaemonBuildsAndBoardAnswers(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir()) // a machine of its own: only this test's repository is registered
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nt=$(basename \"$PWD\"); echo x > \"$t.out\"; swairm done \"fake\" >&2\necho '{\"type\":\"result\",\"total_cost_usd\":0.1}'\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	out, _ := sw(t, d, "", "ticket", "new", "--id", "d1", "--title", "daemon built")
	must(t, "AGENTS ON", out, 0)
	sw(t, d, "d1", "ask", "human", "colour?", "--default", "blue")

	stop := make(chan struct{})
	var log bytes.Buffer
	var mu sync.Mutex
	done := make(chan int)
	go func() { done <- runDaemon(&Env{Out: &lockedWriter{w: &log, mu: &mu}}, 0, stop) }()
	r, _ := openRepo(d)
	deadline := time.Now().Add(30 * time.Second)
	for !r.isLanded("d1") {
		if time.Now().After(deadline) {
			mu.Lock()
			t.Fatalf("daemon did not build d1:\n%s", log.String())
		}
		time.Sleep(200 * time.Millisecond)
	}
	if fileExists(r.p("starting", "d1")) {
		t.Fatal("the daemon drops a ticket's start mark once its builder runs")
	}
	var info daemonInfo
	readJSON(daemonFile(), &info)
	base := fmt.Sprintf("http://127.0.0.1:%d", info.Port)
	resp, err := http.Get(base + "/api/state?repo=" + r.Name())
	if err != nil {
		t.Fatal(err)
	}
	var st boardState
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if len(st.Tickets) != 1 || st.Tickets[0].State != Landed || len(st.Questions) != 1 || !st.Conduct {
		t.Fatalf("board state wrong: %+v", st)
	}
	body := strings.NewReader(fmt.Sprintf(`{"repo":%q,"n":1,"text":"green"}`, r.Name()))
	if resp, _ := http.Post(base+"/api/answer", "application/json", body); resp.StatusCode != 403 {
		t.Fatalf("an answer without the X-Swairm header must be refused, got %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("POST", base+"/api/answer", strings.NewReader(fmt.Sprintf(`{"repo":%q,"n":1,"text":"green"}`, r.Name())))
	req.Header.Set("X-Swairm", "1")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("answer from the board failed: %v %v", resp, err)
	}
	if q := r.questions(); q[0].Answer != "green" || q[0].By != "human" {
		t.Fatalf("answer not stored: %+v", q[0])
	}
	if resp, _ := http.Get(base + "/"); resp.StatusCode != 200 {
		t.Fatal("board page")
	}
	close(stop)
	<-done
}

// The board's state is built once for every tab that asks within a second; a change made on the board shows at
// once. A ready ticket still names the building ticket whose files it waits for.
func TestBoardStateIsSharedAndFresh(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, "")
	sw(t, d, "", "conduct", "off")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--scope", "src/")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "second", "--scope", "src/x.go")
	out, code := sw(t, d, "", "start", "a")
	must(t, "STARTED", out, code)
	sw(t, d, "a", "ask", "human", "colour?", "--default", "blue")
	r, _ := openRepo(d)
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	get := func() (string, boardState) {
		resp, err := http.Get(srv.URL + "/api/state?repo=" + r.Name())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var st boardState
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		return string(b), st
	}
	one, st := get()
	if two, _ := get(); two != one {
		t.Fatal("two requests within a second must share one build")
	}
	// A change made outside the board shows within a poll or two; a request never waits for the rebuild.
	sw(t, d, "", "ticket", "set", "b", "title=renamed")
	time.Sleep(stateTTL + 50*time.Millisecond)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := get(); strings.Contains(b, `"title":"renamed"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a change never reached the board's state")
		}
	}
	for _, bt := range st.Tickets {
		if bt.ID == "b" && (bt.State != "ready" || bt.FilesOf != "a") {
			t.Fatalf("b must be ready and waiting for a's files: %+v", bt)
		}
	}
	if len(st.Tickets) != 2 || len(st.Questions) != 1 {
		t.Fatalf("board state wrong: %+v", st)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/answer", strings.NewReader(fmt.Sprintf(`{"repo":%q,"n":1,"text":"green"}`, r.Name())))
	req.Header.Set("X-Swairm", "1")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("answer from the board failed: %v %v", resp, err)
	}
	if _, st := get(); len(st.Questions) != 0 {
		t.Fatalf("an answer given on the board must show at once, still open: %+v", st.Questions)
	}

	// State nobody looked at for a while is served at once (switching project must not wait for a build), and
	// a rebuild follows behind it.
	v, _ := stateCache.Load(r.Main)
	c := v.(*stateEntry)
	c.mu.Lock()
	c.at = time.Now().Add(-time.Hour)
	old := c.body
	c.mu.Unlock()
	if b, _ := get(); b != string(old) {
		t.Fatal("old state must be served at once")
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, st := get(); time.Since(st.Now) < time.Minute {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old state was never rebuilt")
		}
	}

	// A ticket's brief is not in every poll; its card fetches it when opened.
	sw(t, d, "", "ticket", "set", "b", "brief=Long brief text")
	stateCache.Delete(r.Main)
	if b, _ := get(); strings.Contains(b, "Long brief text") {
		t.Fatal("the board state must not carry briefs")
	}
	resp, err := http.Get(srv.URL + "/api/ticket?repo=" + r.Name() + "&id=b")
	if err != nil {
		t.Fatal(err)
	}
	var det ticketDetail
	json.NewDecoder(resp.Body).Decode(&det)
	resp.Body.Close()
	if det.Brief != "Long brief text" {
		t.Fatalf("ticket detail: %+v", det)
	}
	if resp, _ := http.Get(srv.URL + "/api/ticket?repo=" + r.Name() + "&id=nope"); resp.StatusCode != 404 {
		t.Fatalf("an unknown ticket must be 404, got %d", resp.StatusCode)
	}
}

// The daemon and the builders it starts do work the owner asked for: launchd must not run them as background work.
// A deploy restarts the daemon with SIGTERM: it finishes its tick and exits, instead of dying mid start.
func TestDaemonExitsCleanlyOnSigterm(t *testing.T) {
	c := exec.Command(os.Getenv("SWAIRM_SELF"), "daemon")
	c.Env = append(os.Environ(), "SWAIRM_HOME="+t.TempDir(), "SWAIRM_PORT=0")
	out, _ := c.StdoutPipe()
	c.Stderr = c.Stdout
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, _ := out.Read(buf) // its DAEMON line: up and looping
	c.Process.Signal(syscall.SIGTERM)
	rest, _ := io.ReadAll(out)
	err := c.Wait()
	log := string(buf[:n]) + string(rest)
	if err != nil || !strings.Contains(log, "exits for a restart") {
		t.Fatalf("want a clean exit on SIGTERM, got %v:\n%s", err, log)
	}
}

// A deploy restarts the daemon from whichever swairm command runs next, often an agent's. The daemon must not keep
// that agent's identity (the board refused the owner's focus as the agent's) or its project's PATH.
func TestDaemonForgetsTheAgentThatStartedIt(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "f1", "--title", "focus me")
	r, _ := openRepo(d)
	r.register()
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", r.p("bin")+sep+filepath.Join(r.Main, ".venv", "bin")+sep+os.Getenv("PATH"))
	t.Setenv("SWAIRM_AGENT", "builder-f9-1")
	t.Setenv("SWAIRM_AS", "f9")
	for _, kv := range daemonEnv() {
		if strings.HasPrefix(kv, "SWAIRM_AGENT=") || strings.HasPrefix(kv, "SWAIRM_AS=") || strings.HasPrefix(kv, "PATH=") && strings.Contains(kv, r.Main) {
			t.Fatalf("the daemon's environment keeps %s", kv)
		}
	}
	if p := launchPlist("/x/swairm"); strings.Contains(p, r.Main) || !strings.Contains(p, "<key>PATH</key>") {
		t.Fatalf("the launchd job keeps the repository's PATH:\n%s", p)
	}
	forgetAgent()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/api/focus", strings.NewReader(fmt.Sprintf(`{"repo":%q,"terms":["id:f1"]}`, r.Name())))
	req.Header.Set("X-Swairm", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("the owner's focus from the board: %d %s", resp.StatusCode, b)
	}
}

func TestDaemonJobIsNotBackground(t *testing.T) {
	if p := launchPlist("/x/swairm"); !strings.Contains(p, "<key>ProcessType</key><string>Standard</string>") {
		t.Fatalf("the launchd job must be ProcessType Standard:\n%s", p)
	}
}

type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// Lessons from real runs: bare conduct must not start agents, a model passes through as written, attempts reset,
// and a killed foreground supervisor does not show as on.
func TestConductLessons(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "conduct", "off")
	sw(t, d, "", "ticket", "new", "--id", "m", "--title", "modelled", "--model", "opus")
	out, _ := sw(t, d, "", "conduct")
	must(t, "OFF no agents start", out, 0)
	if fileExists(filepath.Join(d, ".git", "swarm", "agents", "builder-m-1.json")) {
		t.Fatal("bare conduct started an agent")
	}
	out, _ = sw(t, d, "", "ticket", "show", "m")
	must(t, "opus", out, 0)
	out, c := sw(t, d, "", "ticket", "set", "m", "attempts=0", "model=haiku")
	must(t, "SET m", out, c)
	os.WriteFile(filepath.Join(d, ".git", "swarm", "conduct.json"), []byte(`{"pid": 999999}`), 0o644)
	out, _ = sw(t, d, "", "status")
	if strings.Contains(out, "conduct: on") {
		t.Fatalf("stale conduct.json shows as on:\n%s", out)
	}
}

func TestScopesOverlap(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"src/a.py", "src/a.py", true},
		{"src/a.py", "src/b.py", false},
		{"src/**", "src/x/a.go", true},
		{"src/", "src/a.py", true},
		{"src", "srcx/a.py", false},
		{"src/*.py", "src/a.py", true},
		{"src/*.py", "lib/a.py", false},
		{"lib/x/", "lib/", true},
		{"**/*.md", "anything/at/all.go", true},
		{"docs/a.md", "docs/b/**", false},
		{"apps/*/config/steps/*.yaml", "apps/x/shared/src/view.ts", false}, // a glob is not a prefix
		{"apps/*/config/steps/*.yaml", "apps/x/config/steps/a.yaml", true},
		{"src/*", "src/x/a.ts", true}, // src/x may be a directory
		{"src/*.py", "src/x/a.ts", false},
		{"src/*.yaml", "src/*.ts", false},
		{"src/x*.go", "src/*_test.go", true},
		{"src/[ab].go", "src/c.go", false},
		{"./src/", "src/a.py", true},
	}
	for _, c := range cases {
		if got := scopesOverlap(c.a, c.b); got != c.want {
			t.Errorf("scopesOverlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// A ready ticket whose scope overlaps a building ticket's waits instead of colliding at its first save; a ticket
// that changes many files in one directory locks the directory, a few files lock just those files.
func TestFilesDecideWhoStarts(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--scope", "lib/**", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "b", "--scope", "lib/x.go")
	sw(t, d, "", "ticket", "new", "--id", "c", "--title", "c")
	sw(t, d, "", "ticket", "new", "--id", "e", "--title", "e")
	out, _ := sw(t, d, "", "start", "--next")
	must(t, "STARTED a", out, 0)
	out, _ = sw(t, d, "", "start", "--next") // b waits on a's files, so c goes first
	must(t, "STARTED c", out, 0)
	out, _ = sw(t, d, "", "status")
	wc := filepath.Join(d, ".worktrees", "c")
	for i := 0; i < dirLockAt; i++ {
		write(t, filepath.Join(wc, "pkg", fmt.Sprintf("f%d.go", i)), "package pkg\n")
	}
	write(t, filepath.Join(wc, "cmd", "one.go"), "package main\n")
	out, c := sw(t, wc, "", "save", "many files in pkg")
	must(t, "SAVED c", out, c)
	out, _ = sw(t, d, "", "start", "e")
	we := filepath.Join(d, ".worktrees", "e")
	write(t, filepath.Join(we, "pkg", "new.go"), "package pkg\n") // a new file in c's locked directory
	out, _ = sw(t, we, "", "save", "touch pkg")
	must(t, "BUSY pkg/new.go is owned by c", out, 1)
	os.Remove(filepath.Join(we, "pkg", "new.go"))
	write(t, filepath.Join(we, "cmd", "two.go"), "package main\n") // c locked only cmd/one.go there
	out, c = sw(t, we, "", "save", "touch cmd")
	must(t, "SAVED e", out, c)
	wa := filepath.Join(d, ".worktrees", "a")
	write(t, filepath.Join(wa, "lib", "y.go"), "package lib\n")
	out, c = sw(t, wa, "", "done")
	must(t, "LANDED a", out, c)
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED b", out, 0)
}

// Two builders that each wait on the other are reported as a deadlock; --help never runs the command.
func TestDeadlockIsSeen(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "p", "--title", "p", "--scope", "a.txt")
	sw(t, d, "", "ticket", "new", "--id", "q", "--title", "q", "--scope", "b.txt")
	sw(t, d, "", "start", "p")
	sw(t, d, "", "start", "q")
	wp, wq := filepath.Join(d, ".worktrees", "p"), filepath.Join(d, ".worktrees", "q")
	waits := make(chan bool, 2)
	go func() { sw(t, wp, "", "wait", "--for", "0.03", "free:b.txt"); waits <- true }()
	go func() { sw(t, wq, "", "wait", "--for", "0.03", "free:a.txt"); waits <- true }()
	r, _ := openRepo(d)
	reached(func() bool { return len(r.waiting()) == 2 }) // both waits are recorded
	out, _ := sw(t, d, "", "status")
	must(t, "DEADLOCK", out, 0)
	must(t, "p on free:b.txt (q)", out, 0)
	<-waits
	<-waits // both waits have ended before the scopes change below
	out, c := sw(t, d, "", "ticket", "export", "--help")
	if c != 0 || fileExists(filepath.Join(d, "--help")) {
		t.Fatalf("--help ran the command: %d\n%s", c, out)
	}
	// Shared scope: both name the file, the first to save takes it, the other is told who has it.
	out, c = sw(t, d, "", "ticket", "set", "q", "scope=b.txt,a.txt")
	if c == 0 || !strings.Contains(out, "OVERLAP a.txt is being built by p") {
		t.Fatalf("an overlapping scope was accepted: %d\n%s", c, out)
	}
	sw(t, d, "", "ticket", "set", "q", "scope=b.txt,a.txt", "--force")
	write(t, filepath.Join(wq, "a.txt"), "q\n")
	out, c = sw(t, wq, "", "save", "q takes a")
	must(t, "SAVED q", out, c)
	write(t, filepath.Join(wp, "a.txt"), "p\n")
	out, _ = sw(t, wp, "", "save", "p too")
	must(t, "BUSY a.txt is owned by q", out, 1)
	out, _ = sw(t, wq, "", "inbox")
	must(t, "p needs a.txt", out, 0)
	// Giving way: q undoes its change and saves, the lock goes, and p's wait takes the file.
	os.Remove(filepath.Join(wq, "a.txt"))
	out, c = sw(t, wq, "", "save", "gave a back")
	must(t, "SAVED q", out, c)
	out, _ = sw(t, wp, "", "wait", "--for", "0.05", "free:a.txt")
	must(t, "FREE a.txt: it is yours now", out, 0)
}

// Heavy slots are shared fairly: a free slot goes to the waiting repository that holds the fewest (one repository's
// only check queued 20 minutes behind another's three gates). No slot is kept for a repository that is not waiting:
// with three slots, one sat idle while another repository's second check queued.
func TestHeavySlotsAreSharedFairly(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
	seq := 0
	ask := func(repo string) (slotInfo, string) {
		seq++
		w := slotInfo{Repo: repo, Job: fmt.Sprint("j", seq), Pid: os.Getpid(), Since: time.Unix(int64(seq), 0)}
		f := filepath.Join(dir, "queue", fmt.Sprintf("%020d.json", seq))
		writeJSON(f, w)
		return w, f
	}
	turn := func(w slotInfo, f string) (*os.File, string) {
		got, place := slotTurn(dir, 3, w, f)
		if got != nil {
			os.Remove(f)
		}
		return got, place
	}
	var s [3]*os.File
	for i := range s {
		a, f := ask("A")
		if s[i], _ = turn(a, f); s[i] == nil {
			t.Fatalf("with nobody else waiting A takes slot %d of 3", i+1)
		}
	}
	a4, f4 := ask("A")
	if got, place := turn(a4, f4); got != nil || !strings.Contains(place, "3 of 3 in use") {
		t.Fatalf("a fourth job waits: %q", place)
	}
	// B asks after A but holds none: the next free slot is B's.
	b1, g1 := ask("B")
	s[0].Close()
	if got, place := turn(a4, f4); got != nil || !strings.Contains(place, "place 2 in line") {
		t.Fatalf("A should stand behind B: %q", place)
	}
	if got, _ := turn(b1, g1); got == nil {
		t.Fatal("B holds fewer slots and should go first")
	}
	// A job that died frees its slot.
	s[1].Close()
	if got, _ := turn(a4, f4); got == nil {
		t.Fatal("A should get the freed slot")
	}
}

// One conductor answers a question. A repository once had two: the daemon's coordinator shift and a conductor
// session raced on every ask, and once gave opposite answers. While a conductor session is there (waiting, or
// acted in the last ten minutes) no shift starts; once it has gone quiet, shifts cover again. A wrong answer is
// corrected with --replace and reaches the asker as the answer.
func TestOneConductorAnswers(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, `#!/bin/bash
[ "$SWAIRM_AS" = conductor ] && for n in $(swairm inbox | grep -o '^Q[0-9]*' | tr -d Q); do swairm answer $n "shift says skip it"; done
echo '{"type":"result","total_cost_usd":0.01,"result":"done"}'
`)
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	r, _ := openRepo(d)
	sw(t, d, "conductor", "status") // a conductor session is there
	sw(t, d, "b1", "ask", "conductor", "skip the flags?")
	if !r.conductorLive() {
		t.Fatal("the conductor session was not seen")
	}
	sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "0.2")
	if q := r.questions(); q[0].Answer != "" {
		t.Fatalf("a coordinator shift answered beside a live conductor: %+v", q[0])
	}
	out, _ := sw(t, d, "conductor", "answer", "1", "no: the flags are acceptance line a2")
	must(t, "ANSWERED Q1", out, 0)
	out, c := sw(t, d, "conductor", "answer", "1", "second thoughts")
	if c == 0 || !strings.Contains(out, "--replace") {
		t.Fatalf("a second answer must be refused and name --replace: %d %q", c, out)
	}
	out, _ = sw(t, d, "conductor", "answer", "1", "--replace", "do the flags, scope is widened")
	must(t, "ANSWERED Q1", out, 0)
	out, _ = sw(t, d, "b1", "inbox")
	must(t, "ANSWER Q1 CORRECTED", out, 0)
	must(t, "do the flags, scope is widened", out, 0)
	// The session goes quiet: after ten minutes a shift answers the next question.
	sw(t, d, "b1", "ask", "conductor", "and the why line?")
	old := time.Now().Add(-conductorAway - time.Minute)
	os.Chtimes(r.p("conductor.seen"), old, old)
	sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
	if q := r.questions(); q[1].Answer != "shift says skip it" {
		t.Fatalf("no shift covered for an absent conductor: %+v", q[1])
	}
}

// One acceptance check can be corrected in place. A conductor once cancelled and re-created tickets
// three times to fix a check command; go's ten-minute test timeout killed a check on a loaded machine.
func TestAcceptLineIsCorrectedInPlace(t *testing.T) {
	d := newRepo(t, `{"env": {"SLOW_OK": "yes"}}`)
	sw(t, d, "", "ticket", "new", "--id", "k1", "--title", "one", "--accept", "works :: test -f k1.txt && false", "--accept", "env reaches checks :: test \"$SLOW_OK\" = yes")
	sw(t, d, "", "start", "k1")
	wt := filepath.Join(d, ".worktrees", "k1")
	write(t, filepath.Join(wt, "k1.txt"), "x\n")
	out, _ := sw(t, wt, "", "done")
	must(t, "NOT DONE", out, 0)
	if strings.Contains(out, "a2") && !strings.Contains(out, "a1") {
		t.Fatalf("the repository's env did not reach the check: %q", out)
	}
	out, c := sw(t, wt, "", "ticket", "set", "k1", "accept.a1.run=test -f k1.txt")
	if c == 0 || !strings.Contains(out, "ask conductor") {
		t.Fatalf("a builder must not change its own acceptance: %d %q", c, out)
	}
	out, c = sw(t, d, "conductor", "ticket", "set", "k1", "accept.a9.run=true")
	if c == 0 {
		t.Fatalf("an unknown line must be refused: %q", out)
	}
	out, _ = sw(t, d, "conductor", "ticket", "set", "k1", "accept.a1.run=test -f k1.txt")
	must(t, "SET k1", out, 0)
	out, _ = sw(t, d, "", "ticket", "show", "k1")
	must(t, "conductor changed accept a1 run, was: test -f k1.txt", out, 0)
	out, _ = sw(t, wt, "", "done")
	must(t, "ACCEPTANCE CHANGED", out, 0)
	must(t, "LANDED k1", out, 0)
}

// What verifies a ticket is on the record. `GOFLAGS=-timeout=60m swairm done` once changed a check with no trace:
// a check and the gate take PATH, HOME and the like from the caller, and options only from swairm.json "env".
func TestChecksIgnoreCallerOptions(t *testing.T) {
	seen := `test -z "$SNEAK_FLAGS" && test -z "$SNEAK_PLAIN" && test -n "$HOME" && test -n "$PATH" && test "$DECLARED" = yes`
	// The gate tests the same things in other words: a ticket's check may share no part with the gate.
	gate := `[ -z "$SNEAK_FLAGS" ] && [ -z "$SNEAK_PLAIN" ] && [ -n "$HOME" ] && [ -n "$PATH" ] && [ "$DECLARED" = yes ]`
	d := newRepo(t, `{"env": {"DECLARED": "yes"}, "gate": "`+strings.ReplaceAll(gate, `"`, `\"`)+`", "gate_at": "03:00"}`)
	t.Setenv("SNEAK_FLAGS", "-run=none")
	t.Setenv("SNEAK_PLAIN", "1")
	sw(t, d, "", "ticket", "new", "--id", "v1", "--title", "one", "--accept", "clean env :: "+seen)
	sw(t, d, "", "start", "v1")
	wt := filepath.Join(d, ".worktrees", "v1")
	write(t, filepath.Join(wt, "v1.txt"), "x\n")
	out, _ := sw(t, wt, "", "done")
	must(t, "SNEAK_FLAGS", out, 0)
	must(t, "not passed to checks", out, 0)
	must(t, "LANDED v1", out, 0)
	out, c := sw(t, d, "", "gate")
	must(t, "not passed to the gate", out, c)
	must(t, "GREEN", out, c)
}

// A ticket whose checks keep failing is seen. Two fix tickets each failed on tests the other one
// fixed: three hours, builders waking to retry, nobody told. The second refusal on the same checks tells the
// conductor and status shows it; the builder is told to ask, not retry.
func TestStuckTicketIsSeen(t *testing.T) {
	d := newRepo(t, `{}`)
	sw(t, d, "", "ticket", "new", "--id", "s1", "--title", "one", "--accept", "needs the other fix :: test -f other.txt")
	sw(t, d, "", "start", "s1")
	wt := filepath.Join(d, ".worktrees", "s1")
	write(t, filepath.Join(wt, "s1.txt"), "x\n")
	out, _ := sw(t, wt, "", "done")
	must(t, "NOT DONE s1: 1 check(s) fail", out, 0)
	write(t, filepath.Join(wt, "s1.txt"), "y\n")
	out, _ = sw(t, wt, "", "done")
	must(t, "failed again (2 times)", out, 0)
	must(t, "swairm ask conductor", out, 0)
	out, _ = sw(t, d, "conductor", "inbox")
	must(t, "STUCK s1: swairm done refused twice on a1", out, 0)
	out, _ = sw(t, d, "", "status")
	must(t, "STUCK s1 (done refused 2 times on a1)", out, 0)
	sw(t, d, "conductor", "ticket", "set", "s1", "accept.a1.run=test -f s1.txt")
	out, _ = sw(t, wt, "", "done")
	must(t, "LANDED s1", out, 0)
}

// A conductor session does not stand by while the daemon runs the swarm: two sessions grew past 340k tokens of
// context, re-read on every wake of their wait loop. With conduct on, the standing wait hands over what is
// there and returns at once; watching one named thing still waits.
func TestConductorDoesNotStandBy(t *testing.T) {
	d := newRepo(t, `{}`)
	r, _ := openRepo(d)
	sw(t, d, "", "ticket", "new", "--id", "w1", "--title", "one")
	r.conductOff()
	start := time.Now()
	out, _ := sw(t, d, "conductor", "wait", "--for", "0.03")
	must(t, "RUNNING nothing yet", out, 0) // no daemon supervising: the conductor waits
	r.conductOn(2)
	start = time.Now()
	out, _ = sw(t, d, "conductor", "wait", "--for", "5")
	must(t, "NO WAIT conduct is on", out, 0)
	if time.Since(start) > 20*time.Second {
		t.Fatal("the standing wait blocked")
	}
	sw(t, d, "b1", "msg", "conductor", "hello")
	out, _ = sw(t, d, "conductor", "wait", "--for", "5")
	must(t, "hello", out, 0) // what is there is still handed over
	out, _ = sw(t, d, "conductor", "wait", "--for", "0.03", "landed:w1")
	must(t, "RUNNING nothing yet", out, 0) // watching one thing is allowed
	r.conductOff()
}

// The owner's session is a front end: it hears only how many questions wait for the owner, never anyone's messages.
func TestOwnerSessionIsAFrontEnd(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "b1", "msg", "conductor", "for the conductor")
	out, _ := sw(t, d, "", "status")
	if strings.Contains(out, "QUESTIONS for the owner") || strings.Contains(out, "for the conductor") {
		t.Fatalf("the front end saw something not its own:\n%s", out)
	}
	sw(t, d, "b1", "ask", "human", "blue or green?", "--default", "blue")
	out, _ = sw(t, d, "", "status")
	must(t, "QUESTIONS for the owner: 1 (swairm inbox --as human)", out, 0)
	out, _ = sw(t, d, "human", "inbox")
	must(t, "blue or green?", out, 0)
	sw(t, d, "", "answer", "1", "green")
	out, _ = sw(t, d, "", "status")
	if strings.Contains(out, "QUESTIONS for the owner") {
		t.Fatalf("an answered question still shows:\n%s", out)
	}
}

// The board links every agent to its transcript: read from Claude Code's session file (prompt, timestamps), each
// tool call with its result, the end result from the stream log, the command that resumes it, and only new
// blocks when asked from where the last read stopped. A name that is not a plain file name is refused.
func TestAgentTranscript(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, "")
	sw(t, d, "", "conduct", "off")
	sw(t, d, "", "ticket", "new", "--id", "x", "--title", "ex")
	r, _ := openRepo(d)
	r.register()
	wt := filepath.Join(t.TempDir(), "wt.x")
	os.MkdirAll(wt, 0o755)
	log := r.p("agents", "builder-x-1.log")
	write(t, log, `{"type":"system","subtype":"init","cwd":"`+wt+`","session_id":"s1","model":"m"}
not json: the agent's stderr
{"type":"result","result":"landed x","total_cost_usd":0.5,"num_turns":3}
`)
	writeJSON(r.p("agents", "builder-x-1.json"), Agent{Name: "builder-x-1", Role: "builder", Ticket: "x", Log: log,
		Started: time.Now().Add(-time.Minute), Ended: time.Now(), Exit: 0})
	home, _ := os.UserHomeDir()
	write(t, filepath.Join(home, ".claude", "projects", notAlnum.ReplaceAllString(wt, "-"), "s1.jsonl"),
		`{"type":"user","timestamp":"2026-11-29T01:00:00Z","message":{"content":"build x<system-reminder>noise</system-reminder>"}}
{"type":"assistant","timestamp":"2026-11-29T01:00:05Z","message":{"content":[{"type":"text","text":"On it."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make test"}}],"usage":{"output_tokens":7}}}
{"type":"user","timestamp":"2026-11-29T01:00:09Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok","is_error":false}]}}
`)
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	get := func(q string) (int, transcript) {
		resp, err := http.Get(srv.URL + "/api/agent?repo=" + r.Name() + "&" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var tr transcript
		json.NewDecoder(resp.Body).Decode(&tr)
		return resp.StatusCode, tr
	}
	code, tr := get("name=builder-x-1")
	if code != 200 || len(tr.Items) != 4 || tr.Items[0].Kind != "prompt" || tr.Items[0].Text != "build x" || tr.Items[0].TS == 0 ||
		tr.Items[2].Kind != "tool" || tr.Items[3].Kind != "result" || tr.Items[3].ID != "t1" || tr.Usage.Output != 7 {
		t.Fatalf("transcript wrong (%d): %+v", code, tr)
	}
	if tr.Result == nil || tr.Result.Text != "landed x" || !strings.HasSuffix(tr.Resume, "--resume s1") || tr.Live {
		t.Fatalf("result or resume wrong: %+v %q", tr.Result, tr.Resume)
	}
	if _, more := get(fmt.Sprintf("name=builder-x-1&after=%d", tr.Total)); len(more.Items) != 0 {
		t.Fatalf("a read from the end must bring nothing new: %+v", more.Items)
	}
	if code, _ := get("name=../conduct"); code != 404 {
		t.Fatalf("a path for a name must be refused, got %d", code)
	}
	if b := r.boardState(); len(b.Recent) != 1 || len(b.Tickets) != 1 || len(b.Tickets[0].Agents) != 1 {
		t.Fatalf("the board must list the agent and link it to its ticket: %+v %+v", b.Recent, b.Tickets)
	}
}

// Build tiles say what each task is, from the on-device model's cached line. Every unfinished ticket is queued,
// building first; a ticket the model gave nothing for is not asked again; a changed brief is.
func TestTaskDescriptions(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "conduct", "off")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "first", "--brief", "Make the first thing. Details.")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "second", "--brief", "Make the second thing.")
	sw(t, d, "", "ticket", "new", "--id", "c", "--title", "third", "--brief", "Waits on a.", "--deps", "a")
	sw(t, d, "", "start", "b")
	r, _ := openRepo(d)
	todo := r.needSummary(10)
	if len(todo) != 3 || todo[0].ID != "b" || todo[1].ID != "a" || todo[2].ID != "c" {
		t.Fatalf("want b (building), a (ready), then c (waiting): %+v", todo)
	}
	r.saveSummaries(todo, map[string]string{summaryKey(todo[0]): "Builds the second thing."})
	if left := r.needSummary(10); len(left) != 0 {
		t.Fatalf("a ticket the model skipped must not be asked again: %+v", left)

	}
	byTicket := map[string]boardTicket{}
	for _, bt := range r.boardState().Tickets {
		byTicket[bt.ID] = bt
	}
	if b, a := byTicket["b"], byTicket["a"]; b.Summary != "Builds the second thing." || a.Summary != "" {
		t.Fatalf("descriptions wrong: b=%+v a=%+v", b, a)
	}
	sw(t, d, "", "ticket", "set", "b", "brief=Something else now.")
	if left := r.needSummary(10); len(left) != 1 || left[0].ID != "b" {
		t.Fatalf("a changed brief must be described again: %+v", left)
	}
}

// A red base's fix goes first in its repository's line for a heavy slot. A fix's make check once queued behind four
// builders' full suites, 17 minutes each.
func TestPriorityJobsGoFirstInTheirLine(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
	seq := 0
	ask := func(repo string, first bool) (slotInfo, string) {
		seq++
		w := slotInfo{Repo: repo, Job: fmt.Sprint("j", seq), Pid: os.Getpid(), Since: time.Unix(int64(seq), 0), First: first}
		f := filepath.Join(dir, "queue", fmt.Sprintf("%020d.json", seq))
		writeJSON(f, w)
		return w, f
	}
	turn := func(w slotInfo, f string) (*os.File, string) {
		got, place := slotTurn(dir, 3, w, f)
		if got != nil {
			os.Remove(f)
		}
		return got, place
	}
	a1, f1 := ask("A", false)
	s1, _ := turn(a1, f1)
	a2, f2 := ask("A", false)
	turn(a2, f2)
	b1, g1 := ask("B", false)
	if sb, _ := turn(b1, g1); s1 == nil || sb == nil {
		t.Fatal("setup: A should hold two and B one")
	}
	a3, f3 := ask("A", false) // A's builder check, asked first
	a4, f4 := ask("A", true)  // A's red-base fix, asked later
	if got, _ := turn(a3, f3); got != nil {
		t.Fatal("no slot is free yet")
	}
	// One of A's jobs ends: the fix goes ahead of A's older check.
	s1.Close()
	if got, place := turn(a3, f3); got != nil || !strings.Contains(place, "place 2 in line") {
		t.Fatalf("A's older check should stand behind the fix: %q", place)
	}
	if got, _ := turn(a4, f4); got == nil {
		t.Fatal("the red base's fix should get A's freed slot first")
	}
}

// Jobs of fixes, focused tickets and their dependencies, and the gate while the base is red, go first.
func TestJobFirst(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "fix-7", "--title", "base red", "--milestone", "fix")
	sw(t, d, "", "ticket", "new", "--id", "u1", "--title", "plain")
	r, _ := openRepo(d)
	if !r.jobFirst("fix-7") || r.jobFirst("u1") || r.jobFirst("main") || r.jobFirst("gate") {
		t.Fatal("only the fix ticket should go first while the base is green")
	}
	sw(t, d, "", "ticket", "new", "--id", "dep", "--title", "dependency")
	sw(t, d, "", "ticket", "set", "u1", "deps=dep")
	sw(t, d, "", "focus", "id:u1")
	if !r.jobFirst("u1") || !r.jobFirst("dep") {
		t.Fatal("focused work and its dependencies should go first in the heavy queue")
	}
	sw(t, d, "", "focus", "off")
	if r.jobFirst("u1") || r.jobFirst("dep") {
		t.Fatal("ending focus should restore the usual queue order")
	}
	r.gateUpdate(func(g *GateState) { g.State = "red" })
	if !r.jobFirst("gate") {
		t.Fatal("the gate run goes first while the base is red")
	}
}
