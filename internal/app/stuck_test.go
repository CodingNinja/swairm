package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// reapAll waits for the supervisor's agents to end and records them.
func reapAll(t *testing.T, s *supervisor) {
	t.Helper()
	for i := 0; i < 400 && len(s.agents) > 0; i++ {
		s.reap()
		time.Sleep(25 * time.Millisecond)
	}
	if len(s.agents) > 0 {
		t.Fatal("an agent never ended")
	}
}

// building starts ticket id and returns its worktree.
func building(t *testing.T, d, id string) string {
	t.Helper()
	sw(t, d, "", "ticket", "new", "--id", id, "--title", "ticket "+id)
	out, c := sw(t, d, "", "start", id)
	must(t, "STARTED "+id, out, c)
	return filepath.Join(d, ".worktrees", id)
}

// A builder blocked on a long job is heard from every second, so it never goes stale: a job once held a heavy slot
// for most of an hour on a result already known to be useless, and nothing noticed. The watcher sees the job, an
// investigator stops it, and what it cannot fix reaches the owner. A server by name, a wait for a landing and a
// ticket waiting for a heavy slot are left alone.
func TestBuilderBlockedOnALongJobIsInvestigated(t *testing.T) {
	dir := t.TempDir()
	told := filepath.Join(dir, "told")
	fake := filepath.Join(dir, "claude")
	write(t, fake, `#!/bin/bash
printf '%s\0' "$@" > `+dir+`/args.$$
swairm task > `+dir+`/task.$$
case "$(cat `+dir+`/task.$$)" in
*"Ticket s1 "*) swairm run --stop long >/dev/null
  echo '{"type":"result","total_cost_usd":0.01,"result":"looked at it\nfixed: s1 stopped job long, a duplicate"}' ;;
*) echo '{"type":"result","total_cost_usd":0.01,"result":"not fixed: s2 job hang waits for input; look at its log"}' ;;
esac
`)
	os.Chmod(fake, 0o755)
	t.Setenv("SWAIRM_NO_NOTIFY", "")
	d := newRepo(t, `{"agent": "`+fake+`", "notify": "echo \"$TITLE|$MESSAGE\" >> `+told+`", "stuck": {"servers": "^srv-"}}`)
	w1 := building(t, d, "s1")
	w2 := building(t, d, "s2")
	building(t, d, "s3") // waits for a landing: the plan, not a suspect
	w4 := building(t, d, "s4")
	for _, j := range [][]string{{w1, "long"}, {w1, "srv-preview"}, {w2, "hang"}} {
		out, c := sw(t, j[0], "", "run", "--bg", "--name", j[1], "--", "sleep 60")
		must(t, "STARTED job:"+j[1], out, c)
	}
	r, _ := openRepo(d)
	defer func() {
		for _, n := range []string{"long", "srv-preview", "hang"} {
			sw(t, d, "", "run", "--stop", n)
		}
	}()
	os.MkdirAll(r.p("waits"), 0o755)
	writeJSON(r.p("waits", "s3.json"), waitRec{Who: "s3", Conds: []string{"landed:s1"}, Since: time.Now(), Pid: os.Getpid()})
	out, c := sw(t, w4, "", "ask", "human", "which colour?")
	must(t, "ASKED Q1", out, c)
	writeJSON(r.p("waits", "s4.json"), waitRec{Who: "s4", Conds: []string{"answer:1"}, Since: time.Now(), Pid: os.Getpid()})

	now := time.Now()
	if got := r.suspects(now.Add(20 * time.Minute)); len(got) != 0 {
		t.Fatalf("nothing is stuck after 20 minutes: %+v", got)
	}
	later := now.Add(31 * time.Minute)
	keys := func(at time.Time) string {
		var ks []string
		for _, f := range r.suspects(at) {
			ks = append(ks, f.Key)
		}
		return strings.Join(ks, " ")
	}
	if got := keys(later); got != "job:long job:hang wait:s4:answer:1" {
		t.Fatalf("suspects after 31 minutes = %q", got)
	}
	// Ten hours on, the tickets with a job or a wait are still judged by those alone: no "nothing saved" for them.
	if got := keys(now.Add(10 * time.Hour)); got != "job:long job:hang wait:s4:answer:1" {
		t.Fatalf("suspects after 10 hours = %q", got)
	}
	if l := r.suspectLine(later); !strings.Contains(l, "s1 job long running 31m") || !strings.Contains(l, "Q1 to human: which colour?") {
		t.Fatalf("status line: %q", l)
	}

	var log bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &log, Cwd: d}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r.p("conduct.json"))
	s.watchStuck(later, true)
	if n := s.count("investigator"); n != 2 {
		t.Fatalf("%d investigators started, want one each for s1 and s2:\n%s", n, log.String())
	}
	reapAll(t, s)
	if j, _ := r.job("long"); j.running() {
		t.Fatal("the investigator's swairm run --stop did not stop job long")
	}
	if j, _ := r.job("srv-preview"); !j.running() {
		t.Fatal("the server was stopped")
	}
	seen := r.lookedAt()
	if l := seen["job:long"]; !strings.HasPrefix(l.Result, "fixed: s1 stopped job long") {
		t.Fatalf("s1's result: %+v", l)
	}
	if l := seen["job:hang"]; !strings.HasPrefix(l.Result, "not fixed: s2") {
		t.Fatalf("s2's result: %+v", l)
	}
	// The owner hears what was not fixed and the wait for an answer, never what was fixed.
	var heard string
	for i := 0; i < 100; i++ { // the notify command runs detached
		if heard = readFile(told); strings.Count(heard, "\n") >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	for _, want := range []string{"Swarm: look at s2|s2 job hang waits for input", "Swarm: s4 waits for an answer|s4 waiting on answer:1 for 31m (Q1 to human: which colour?)"} {
		if !strings.Contains(heard, want) {
			t.Fatalf("the owner was not told %q:\n%s", want, heard)
		}
	}
	if strings.Contains(heard, "s1") {
		t.Fatalf("the owner was told of a fixed ticket:\n%s", heard)
	}
	// An investigator has one tool, a small model unless the repository names one, no hook, and its ticket is not
	// its own: nothing it does counts as a try of the ticket.
	// Its first message is the fixed one, so its start is read from cache; what was found comes from swairm task.
	var args []string
	var task string
	for _, f := range mustGlob(t, filepath.Join(dir, "task.*")) {
		if x := readFile(f); strings.Contains(x, "Ticket s2 ") {
			args, task = strings.Split(readFile(filepath.Join(dir, "args"+filepath.Ext(f))), "\x00"), x
		}
	}
	if v, _ := argAfter(args, "--tools"); v != "Bash" {
		t.Fatalf("--tools = %q in %q", v, args)
	}
	if v, _ := argAfter(args, "--model"); v != "sonnet" {
		t.Fatalf("--model = %q", v)
	}
	if v, _ := argAfter(args, "--settings"); strings.Contains(v, "_hook") {
		t.Fatalf("an investigator got the message hook: %s", v)
	}
	if v, _ := argAfter(args, "-p"); v != taskPrompt {
		t.Fatalf("its first message = %q, want the fixed one", v)
	}
	if !strings.Contains(task, "SUSPECT job hang running 31m") || !strings.Contains(task, "MACHINE ") {
		t.Fatalf("its task lacks what was found: %q", task)
	}
	for _, id := range []string{"s1", "s2"} {
		if tk, _ := r.load(id); tk.State != Building || tk.Attempts != 0 {
			t.Fatalf("%s is %s with %d tries after its investigator ended", id, tk.State, tk.Attempts)
		}
	}
	// Looked at once: nothing more for two hours, then again while it is still there. By then s1, its job stopped
	// and only a server left running, has saved nothing for over an hour: a suspect of its own.
	s.watchStuck(later.Add(20*time.Minute), true)
	if n := s.count("investigator"); n != 0 {
		t.Fatalf("%d investigators started 20 minutes on for what was already looked at", n)
	}
	if got := keys(later.Add(121 * time.Minute)); got != "save:s1 job:hang wait:s4:answer:1" {
		t.Fatalf("suspects two hours on = %q", got)
	}
	s.watchStuck(later.Add(121*time.Minute), true)
	if n := s.count("investigator"); n != 2 {
		t.Fatalf("%d investigators two hours on, want one for s2's job and one for s1:\n%s", n, log.String())
	}
	reapAll(t, s)
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	m, err := filepath.Glob(pattern)
	if err != nil || len(m) == 0 {
		t.Fatalf("no file matches %s", pattern)
	}
	return m
}

// A builder that neither waits nor runs a job and saves nothing for an hour is a suspect; a save clears it. An
// investigator that never got to look (it died at once, as under a usage limit) leaves the suspect open and the
// owner untold; while agents cannot be started, none is.
func TestBuilderThatSavesNothingIsSeen(t *testing.T) {
	d := newRepo(t, "") // the agent command is `false`: it dies at once
	w := building(t, d, "q1")
	r, _ := openRepo(d)
	now := time.Now()
	if got := r.suspects(now.Add(59 * time.Minute)); len(got) != 0 {
		t.Fatalf("suspects before the hour: %+v", got)
	}
	got := r.suspects(now.Add(61 * time.Minute))
	if len(got) != 1 || got[0].Key != "save:q1" {
		t.Fatalf("suspects after an hour without a save: %+v", got)
	}
	var log bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &log, Cwd: d}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r.p("conduct.json"))
	s.watchStuck(now.Add(61*time.Minute), false)
	if len(s.agents) != 0 || len(r.lookedAt()) != 0 {
		t.Fatal("an investigator started while agents may not be started")
	}
	s.watchStuck(now.Add(61*time.Minute), true)
	if s.count("investigator") != 1 {
		t.Fatalf("no investigator:\n%s", log.String())
	}
	reapAll(t, s)
	if l := r.lookedAt(); len(l) != 0 {
		t.Fatalf("a look that never happened was recorded: %+v", l)
	}
	if !s.pauseUntil.After(time.Now()) {
		t.Fatal("an agent that dies at once should pause launching")
	}
	// A save without a note counts as saved.
	write(t, filepath.Join(w, "f.txt"), "x\n")
	out, c := sw(t, w, "", "save")
	must(t, "SAVED q1", out, c)
	if got := r.suspects(now.Add(59 * time.Minute)); len(got) != 0 {
		t.Fatalf("suspects 59 minutes after a save: %+v", got)
	}
	// stuck.save -1 turns the rule off.
	write(t, filepath.Join(d, "swairm.json"), `{"stuck": {"save": -1}}`)
	r, _ = openRepo(d)
	if got := r.suspects(now.Add(5 * time.Hour)); len(got) != 0 {
		t.Fatalf("suspects with the rule off: %+v", got)
	}
}

// The same wait asked again after its deadline is one wait: it keeps the time it began, so a builder that wakes
// every few minutes is still seen to have waited half an hour.
func TestWaitAskedAgainKeepsItsStart(t *testing.T) {
	d := newRepo(t, "")
	w := building(t, d, "w1")
	r, _ := openRepo(d)
	began := time.Now()
	out, _ := sw(t, w, "", "wait", "--for", "0.005", "ticket:w1")
	must(t, "RUNNING nothing yet", out, 0)
	if ws := r.waiting(); len(ws) != 0 {
		t.Fatalf("a wait that ended still shows as waiting: %+v", ws)
	}
	done := make(chan bool)
	go func() { sw(t, w, "", "wait", "--for", "0.03", "ticket:w1"); done <- true }()
	var ws []waitEdge
	reached(func() bool { ws = r.waiting(); return len(ws) == 1 })
	if len(ws) != 1 || ws[0].Since.After(began.Add(200*time.Millisecond)) {
		t.Fatalf("the wait asked again should count from %s: %+v", began.Format("15:04:05.000"), ws)
	}
	<-done
	// Another wait starts its own clock.
	sw(t, w, "", "ask", "conductor", "which port?") // a wait on an answer names a question that exists
	fresh := time.Now()
	go func() { sw(t, w, "", "wait", "--for", "0.02", "answer:1", "ticket:w1"); done <- true }()
	reached(func() bool { ws = r.waiting(); return len(ws) == 2 })
	if len(ws) != 2 || ws[0].Since.Before(fresh) {
		t.Fatalf("a different wait should start now: %+v", ws)
	}
	sw(t, d, "", "ticket", "set", "w1", "state=hold", "reason=test") // the ticket changes: the wait ends
	<-done
	if fileExists(r.p("waits", "w1.json")) {
		t.Fatal("a wait whose condition came true left its record")
	}
}

// heavy_alone: jobs whose command has the same word never run together in one repository. The one that comes
// second stands aside (others pass it) and starts when the first ends; another repository's is not held up.
func TestHeavyAloneJobsRunOneAtATime(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
	seq := 0
	ask := func(repo, alone string) (slotInfo, string) {
		seq++
		w := slotInfo{Repo: repo, Job: fmt.Sprint("j", seq), Pid: os.Getpid(), Since: time.Unix(int64(seq), 0), Alone: alone}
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
	a1, f1 := ask("A", "store")
	s1, _ := turn(a1, f1)
	if s1 == nil {
		t.Fatal("the first job takes a slot")
	}
	a2, f2 := ask("A", "store")
	if got, place := turn(a2, f2); got != nil || !strings.Contains(place, `after job:j1, one "store" job at a time`) {
		t.Fatalf("the second job on the same data should wait for the first: %q", place)
	}
	a3, f3 := ask("A", "")
	s3, _ := turn(a3, f3)
	b1, g1 := ask("B", "store")
	sb, _ := turn(b1, g1)
	if s3 == nil || sb == nil {
		t.Fatal("a job without the word, and another repository's, pass the one that stands aside")
	}
	s3.Close()
	if got, _ := turn(a2, f2); got != nil {
		t.Fatal("a free slot is not enough while the first job runs")
	}
	s1.Close()
	if got, _ := turn(a2, f2); got == nil {
		t.Fatal("the second job starts when the first ends")
	}

	// End to end: the word makes a job heavy without --heavy, and the second starts only after the first has ended.
	d := newRepo(t, `{"heavy_alone": ["shared-store"]}`)
	r, _ := openRepo(d)
	out, c := sw(t, d, "", "run", "--bg", "--name", "one", "--", "sleep 2; : shared-store")
	must(t, "STARTED job:one", out, c)
	reached(func() bool { j, _ := r.job("one"); return !j.Ran.IsZero() }) // one has its place and runs
	out, c = sw(t, d, "", "run", "--bg", "--name", "two", "--", ": shared-store")
	must(t, "STARTED job:two", out, c)
	reached(func() bool { j, _ := r.job("two"); return strings.Contains(j.Queued, "after job:one") })
	if j, _ := r.job("two"); !j.Heavy || j.Alone != "shared-store" || !strings.Contains(j.Queued, "after job:one") {
		t.Fatalf("job two should be heavy and wait for job one: %+v", j)
	}
	out, c = sw(t, d, "", "wait", "--for", "0.2", "job:two")
	must(t, "DONE job:two", out, c)
	one, _ := r.job("one")
	two, _ := r.job("two")
	if one.Ended.IsZero() || two.Ran.Before(one.Ended) {
		t.Fatalf("job two ran at %s, before job one ended at %s", two.Ran, one.Ended)
	}

	// A server runs for hours beside the jobs that use the same data: named by stuck.servers, it is not made heavy
	// and holds nobody's place. Without that, restarting a server whose command names the shared data would block
	// every other job on it until the server stopped.
	d = newRepo(t, `{"heavy_alone": ["shared-store"], "stuck": {"servers": "^srv-"}}`)
	out, c = sw(t, d, "", "run", "--bg", "--name", "srv-web", "--", "sleep 30; : shared-store")
	must(t, "STARTED job:srv-web", out, c)
	defer sw(t, d, "", "run", "--stop", "srv-web")
	r, _ = openRepo(d)
	if j, _ := r.job("srv-web"); j.Heavy || j.Alone != "" {
		t.Fatalf("a server took the one-at-a-time place: %+v", j)
	}
	out, c = sw(t, d, "", "run", "--name", "three", "--for", "0.2", "--", ": shared-store; echo ran")
	must(t, "DONE job:three", out, c)
	if j, _ := r.job("three"); !j.Heavy || j.Alone != "shared-store" {
		t.Fatalf("the job beside the server should still be heavy and alone: %+v", j)
	}
}

// A card's CPU and memory cover the agent, everything under it and its ticket's jobs, each process once. An
// agent's shell commands run in process groups of their own and a job is detached into its own session, so the
// agent's group alone held only the agent: a card showed a few hundred MB beside its 3 GB build.
func TestUsageCountsTheWholeTreeAndJobs(t *testing.T) {
	p := parseProcs(`
  100     1   100  10.0  204800
  110   100   110  50.0  102400
  111   110   110 150.0 1048576
  200     1   200   0.0   10240
  201   200   200  95.5 3072000
  202   201   202   4.5   51200
  300     1   300  70.0  512000
`)
	if cpu, mb, _, ok := p.usage(100); !ok || cpu != 210 || mb != 1324 {
		t.Fatalf("the agent with its shell command and that command's child: cpu %d, %d MB, %v", cpu, mb, ok)
	}
	// Its ticket's job (session leader 200, a child in the job's group, a grandchild in a group of its own).
	if cpu, mb, _, ok := p.usage(100, 200); !ok || cpu != 310 || mb != 4384 {
		t.Fatalf("the agent and its job: cpu %d, %d MB, %v", cpu, mb, ok)
	}
	if cpu, mb, _, _ := p.usage(100, 110, 100); cpu != 210 || mb != 1324 {
		t.Fatalf("a process named twice is counted once: cpu %d, %d MB", cpu, mb)
	}
	if _, _, _, ok := p.usage(999); ok {
		t.Fatal("a process that is gone has no usage")
	}
	// A real job: its command's memory is found through the job's pid.
	d := newRepo(t, "")
	w := building(t, d, "u1")
	out, c := sw(t, w, "", "run", "--bg", "--name", "napper", "--", "sleep 30")
	must(t, "STARTED job:napper", out, c)
	defer sw(t, d, "", "run", "--stop", "napper")
	r, _ := openRepo(d)
	roots := r.jobRoots()["u1"]
	if len(roots) != 1 {
		t.Fatalf("job roots of u1: %v", r.jobRoots())
	}
	if _, _, _, ok := readProcs().usage(roots...); !ok {
		t.Fatal("the running job's processes were not found")
	}
}
