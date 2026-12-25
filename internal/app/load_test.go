package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// load sets the machine's load averages as multiples of its core count.
func load(t *testing.T, l1, l5 float64) {
	c := float64(runtime.NumCPU())
	t.Setenv("SWAIRM_LOAD", fmt.Sprintf("%f %f", l1*c, l5*c))
}

// Builders kept waiting up to 55 minutes for the load to fall while their tickets sat ready. An agent editing
// files is light: builders fill the lanes whatever the load; heavy jobs are what is limited.
func TestBusyMachineStillStartsBuilders(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 2\necho '{\"type\":\"result\",\"total_cost_usd\":0,\"result\":\"done\"}'\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`"}`)
	for _, id := range []string{"b1", "b2", "b3"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
	}
	r, _ := openRepo(d)
	r.conductOn(3)
	var o bytes.Buffer
	s, err := newSupervisor(r, &Env{Out: &o, Cwd: d, As: "main"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	load(t, 3, 3)
	s.tick(false)
	if n := s.count("builder"); n != 3 {
		t.Fatalf("a busy machine still fills the lanes, got %d", n)
	}
}

// A pool of five heavy slots let two repositories' suites and native builds run at once on 10 cores, each using
// every core. Three heavy jobs run on the machine at most, whatever the load and whatever a repository's swairm.json
// once set.
func TestHeavyJobsAreThreePerMachine(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
	seq := 0
	turn := func() (*os.File, string) {
		seq++
		w := slotInfo{Repo: "A", Job: fmt.Sprint("j", seq), Pid: os.Getpid(), Since: time.Unix(int64(seq), 0)}
		f := filepath.Join(dir, "queue", fmt.Sprintf("%020d.json", seq))
		writeJSON(f, w)
		got, place := slotTurn(dir, heavySlots, w, f)
		os.Remove(f)
		return got, place
	}
	load(t, 3, 3) // a busy machine holds no heavy job back
	for i := 1; i <= 3; i++ {
		if got, place := turn(); got == nil {
			t.Fatalf("heavy job %d of 3 should start at once: %q", i, place)
		}
	}
	if got, place := turn(); got != nil || !strings.Contains(place, "3 of 3 in use") {
		t.Fatalf("a fourth heavy job must wait: %v %q", got != nil, place)
	}
	d := newRepo(t, `{"heavy_slots": 5}`)
	if r, _ := openRepo(d); r == nil {
		t.Fatal("a swairm.json that still sets heavy_slots must load")
	}
}

// A perf test on a busy machine measures the machine: run --quiet skips it with a clear line and exit 0.
func TestRunQuietSkipsOnABusyMachine(t *testing.T) {
	d := newRepo(t, "")
	load(t, 2, 2)
	out, c := sw(t, d, "", "run", "--quiet", "--name", "perf", "--", "echo measured")
	must(t, "SKIPPED job:perf: the machine is busy (1-minute load", out, c)
	if c != 0 || strings.Contains(out, "measured") {
		t.Fatalf("a skipped quiet run must not run and must exit 0: %d %q", c, out)
	}
	load(t, 0.1, 0.1)
	out, c = sw(t, d, "", "run", "--quiet", "--name", "perf2", "--", "echo measured")
	must(t, "DONE job:perf2 exit 0", out, c)
	must(t, "measured", out, c)
}

// swairm jobs shows what runs and who holds the heavy slots; a wait that times out says how long its job has run.
func TestJobsListsRunningJobsAndSlots(t *testing.T) {
	d := newRepo(t, "")
	load(t, 0.1, 0.1)
	out, _ := sw(t, d, "", "run", "--bg", "--heavy", "--name", "long", "--", "sleep 5")
	must(t, "STARTED job:long", out, 0)
	defer sw(t, d, "", "run", "--stop", "long")
	r0, _ := openRepo(d)
	if !reached(func() bool { j, _ := r0.job("long"); return !j.Ran.IsZero() }) { // its runner is another process
		t.Fatal("the job never took its heavy slot")
	}
	out, c := sw(t, d, "", "jobs")
	must(t, "JOBS ", out, c)
	must(t, "long main", out, c)
	must(t, "heavy slot", out, c)
	must(t, "sleep 5", out, c)
	must(t, "HEAVY 1 held:", out, c)
	must(t, "LOAD ", out, c)
	out, _ = sw(t, d, "b1", "wait", "--for", "0.02", "job:long")
	must(t, "job:long has run", out, 0)
}

// Which jobs run, for how long and at what cost: swairm jobs gives each job's CPU and memory, --all lists every
// repository's jobs as repo/name, and the board's state carries the same (with when each job's log last grew and
// the machine's heavy slots) for one repository and for All projects.
func TestJobsShowUsageAcrossRepositories(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	a, b := newRepo(t, `{"conduct": false}`), newRepo(t, `{"conduct": false}`)
	sw(t, a, "", "ticket", "new", "--id", "t1", "--title", "one")
	out, _ := sw(t, a, "t1", "run", "--bg", "--heavy", "--name", "build", "--", "sleep 30")
	must(t, "STARTED job:build", out, 0)
	defer sw(t, a, "", "run", "--stop", "build")
	out, _ = sw(t, b, "", "run", "--bg", "--name", "serve", "--", "sleep 30")
	must(t, "STARTED job:serve", out, 0)
	defer sw(t, b, "", "run", "--stop", "serve")
	for i := 0; i < 500; i++ { // the job takes its heavy slot a moment after it starts
		if held, _ := heavyUse(machineSlots()); len(held) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	na, nb := filepath.Base(a), filepath.Base(b)

	out, c := sw(t, a, "", "jobs")
	must(t, "JOBS "+na+": 1 running", out, c)
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "build t1 ") {
			line = l
		}
	}
	for _, want := range []string{" · cpu ", "% · ", " MB · heavy slot ", " · sleep 30"} {
		if !strings.Contains(line, want) {
			t.Fatalf("the job's line lacks %q: %q in\n%s", want, line, out)
		}
	}
	if strings.Contains(out, "serve") {
		t.Fatalf("jobs without --all lists this repository only:\n%s", out)
	}
	out, c = sw(t, a, "", "jobs", "--all")
	must(t, "JOBS all repositories: 2 running", out, c)
	must(t, na+"/build t1 ", out, c)
	must(t, nb+"/serve main ", out, c)
	if out, c = sw(t, a, "", "jobs", "--every"); c != 2 || !strings.Contains(out, "usage: swairm jobs [--all]") {
		t.Fatalf("an unknown flag is a usage error: %d %q", c, out)
	}

	stateCache.Delete(allRepos) // another test's All projects may still be cached
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	state := func(repo string) boardState {
		resp, err := http.Get(srv.URL + "/api/state?repo=" + url.QueryEscape(repo))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var st boardState
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := state(na)
	if len(st.Jobs) != 1 {
		t.Fatalf("the board lists the repository's running job: %+v", st.Jobs)
	}
	if j := st.Jobs[0]; j.Name != "build" || j.Owner != "t1" || j.Repo != "" || j.Mem <= 0 || j.Output.IsZero() || j.Slot.IsZero() || j.Cmd != "sleep 30" {
		t.Fatalf("a job carries its owner, memory, last output and heavy slot: %+v", j)
	}
	if m := st.Machine; m.Slots != heavySlots || m.Held != 1 || m.Cores < 1 {
		t.Fatalf("the board carries the machine's heavy slots and cores: %+v", m)
	}
	st = state(allRepos)
	got := map[string]boardJob{}
	for _, j := range st.Jobs {
		got[j.Repo+"/"+j.Name] = j
	}
	if len(st.Jobs) != 2 || got[na+"/build"].Owner != "t1" || got[nb+"/serve"].Mem <= 0 || st.Machine.Held != 1 {
		t.Fatalf("All projects lists every repository's jobs, each with its repository: %+v %+v", st.Jobs, st.Machine)
	}
}

// The board manages jobs: a job's log is read from the Jobs view, and Stop ends the job, records it and tells the
// ticket that started it. Only the board's own page may stop one (X-Swairm), and only a job by its plain name.
func TestBoardShowsAndStopsJobs(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "t1", "--title", "one")
	out, _ := sw(t, d, "t1", "run", "--bg", "--name", "long", "--", "echo started-ok; sleep 30")
	must(t, "STARTED job:long", out, 0)
	defer sw(t, d, "", "run", "--stop", "long")
	r, _ := openRepo(d)
	r.register()
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	call := func(method, path, body string, ok bool) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if ok {
			req.Header.Set("X-Swairm", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		b.ReadFrom(resp.Body)
		return resp.StatusCode, b.String()
	}
	q := "?repo=" + url.QueryEscape(r.Name())
	var log string
	for i := 0; i < 200 && !strings.Contains(log, "started-ok"); i++ {
		_, log = call("GET", "/api/job/log"+q+"&name=long", "", false)
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(log, "started-ok") {
		t.Fatalf("the board reads the job's log: %q", log)
	}
	if c, _ := call("GET", "/api/job/log"+q+"&name=..%2Fgate", "", false); c != 404 {
		t.Fatalf("a name with a path is refused: %d", c)
	}
	body := `{"repo":"` + r.Name() + `","name":"long"}`
	if c, _ := call("POST", "/api/job/stop", body, false); c != 403 {
		t.Fatalf("a stop without the board's header is refused: %d", c)
	}
	c, out := call("POST", "/api/job/stop", body, true)
	if c != 200 || !strings.Contains(out, "STOPPED job:long") {
		t.Fatalf("the board stops the job: %d %s", c, out)
	}
	j, _ := r.job("long")
	for i := 0; i < 200 && alive(j.Pid); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if alive(j.Pid) {
		t.Fatal("the stopped job must end")
	}
	if ms, _ := r.unread("t1"); len(ms) != 1 || !strings.Contains(ms[0].Text, "The owner stopped your job long") {
		t.Fatalf("the ticket that started it is told: %+v", ms)
	}
	must(t, "STOPPED job:long by the owner", readFile(r.p("events.log")), 0)
	if _, out = call("POST", "/api/job/stop", body, true); !strings.Contains(out, "ENDED job:long already") {
		t.Fatalf("stopping an ended job says so: %s", out)
	}
}

// Restart on the board stops a job and starts the same command again under its name, owner and environment, and a
// builder waiting for it waits for the new run instead of taking the stop for its end.
func TestBoardRestartsAJob(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "ticket", "new", "--id", "t1", "--title", "one")
	f := filepath.Join(t.TempDir(), "runs")
	out, _ := sw(t, d, "t1", "run", "--bg", "--name", "srv", "--", "echo run >> "+f+"; echo $SWAIRM_JOB; sleep 30")
	must(t, "STARTED job:srv", out, 0)
	defer sw(t, d, "", "run", "--stop", "srv")
	r, _ := openRepo(d)
	r.register()
	old, _ := r.job("srv")
	waited := make(chan bool)
	go func() { waited <- r.waitJob("srv", 3*time.Second, "") }()
	time.Sleep(300 * time.Millisecond)
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/api/job/restart", strings.NewReader(`{"repo":"`+r.Name()+`","name":"srv"}`))
	req.Header.Set("X-Swairm", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(b.String(), "RESTARTED job:srv") {
		t.Fatalf("the board restarts the job: %d %s", resp.StatusCode, b.String())
	}
	nj, _ := r.job("srv")
	if nj.Pid == old.Pid || !nj.running() || nj.Owner != "t1" || strings.Join(nj.Argv, " ") != strings.Join(old.Argv, " ") {
		t.Fatalf("the same job runs again under a new pid: %+v (was %d)", nj, old.Pid)
	}
	for i := 0; i < 200 && strings.Count(readFile(f), "run") < 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := strings.Count(readFile(f), "run"); n != 2 {
		t.Fatalf("the command ran again: %d runs", n)
	}
	if ended := <-waited; ended {
		t.Fatal("a wait for the job must wait for the new run, not end at the restart")
	}
	if ms, _ := r.unread("t1"); len(ms) != 1 || !strings.Contains(ms[0].Text, "restarted your job srv") {
		t.Fatalf("the ticket is told: %+v", ms)
	}
}

// Claude Code gives its tools ~/.claude/settings.json's env over the process's own, so the 60-minute shell timeout
// goes in every agent's --settings.
func TestAgentSettingsCarryTheShellTimeout(t *testing.T) {
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(hookSettings("/x", "b1", "builder-b1-1", true)), &s); err != nil {
		t.Fatal(err)
	}
	if s.Env["BASH_DEFAULT_TIMEOUT_MS"] != "3600000" || s.Env["BASH_MAX_TIMEOUT_MS"] != "3600000" {
		t.Fatalf("agent settings lack the shell timeout: %+v", s.Env)
	}
}

// A job that waits for a heavy slot starts at once when the owner says so, from a terminal or the board, without
// taking a slot; an agent is refused.
func TestOwnerRunsAWaitingJobNow(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	load(t, 0.1, 0.1)
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "config", "heavy_slots=1")
	sw(t, d, "", "ticket", "new", "--id", "t1", "--title", "one")
	out, _ := sw(t, d, "", "run", "--bg", "--heavy", "--name", "hog", "--", "sleep 30")
	must(t, "STARTED job:hog", out, 0)
	defer sw(t, d, "", "run", "--stop", "hog")
	r, _ := openRepo(d)
	r.register()
	start := func(name string) {
		out, _ := sw(t, d, "t1", "run", "--bg", "--heavy", "--name", name, "--", "echo ran-"+name)
		must(t, "STARTED job:"+name, out, 0)
		for i := 0; i < 500; i++ {
			if j, _ := r.job(name); j.Queued != "" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s must wait for the one heavy slot", name)
	}
	start("late")
	defer sw(t, d, "", "run", "--stop", "late")
	out, _ = sw(t, d, "", "jobs")
	must(t, "swairm run --now late", out, 0)
	out, c := sw(t, d, "t1", "run", "--now", "late")
	must(t, "REFUSED", out, c)
	if c == 0 {
		t.Fatal("an agent's run --now must fail")
	}
	waited := make(chan string)
	go func() { // a builder already waiting for the job waits for its new process, not the stopped wait
		out, _ := sw(t, d, "t1", "wait", "--for", "0.3", "job:late")
		waited <- out
	}()
	time.Sleep(300 * time.Millisecond)
	out, c = sw(t, d, "", "run", "--now", "late")
	must(t, "STARTED job:late now, without a heavy slot", out, c)
	must(t, "ran-late", <-waited, 0)
	out, _ = sw(t, d, "", "wait", "--for", "0.2", "job:late")
	must(t, "ran-late", out, 0)
	if j, _ := r.job("late"); !j.Now || j.Exit != 0 {
		t.Fatalf("the job ran without a slot: %+v", j)
	}
	if held, _ := heavyUse(machineSlots()); len(held) != 1 || held[0].Job != "hog" {
		t.Fatalf("the slot stays with hog: %+v", held)
	}
	must(t, "RAN NOW job:late by the owner", readFile(r.p("events.log")), 0)
	out, _ = sw(t, d, "", "run", "--now", "hog")
	must(t, "RUNNING job:hog already", out, 0)

	start("board")
	defer sw(t, d, "", "run", "--stop", "board")
	srv := httptest.NewServer(boardHandler())
	defer srv.Close()
	body := `{"repo":"` + r.Name() + `","name":"board"}`
	if resp, err := http.Post(srv.URL+"/api/job/now", "application/json", strings.NewReader(body)); err != nil || resp.StatusCode != 403 {
		t.Fatalf("Run now without the board's header is refused: %v", err)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/job/now", strings.NewReader(body))
	req.Header.Set("X-Swairm", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.ReadFrom(resp.Body)
	resp.Body.Close()
	must(t, "STARTED job:board now", b.String(), resp.StatusCode)
	out, _ = sw(t, d, "", "wait", "--for", "0.2", "job:board")
	must(t, "ran-board", out, 0)
	must(t, "RAN NOW job:board by the owner (on the board)", readFile(r.p("events.log")), 0)
}

// A heavy run that must queue returns at once with the job's name instead of blocking; the job starts by itself.
// Inside a check or another job a run still waits for its result.
func TestRunThatMustQueueReturnsAtOnce(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	load(t, 0.1, 0.1)
	d := newRepo(t, `{"conduct": false}`)
	sw(t, d, "", "config", "heavy_slots=1")
	// The hog holds the slot until the test releases it, however slow the machine (and ends by itself in the end).
	release := filepath.Join(t.TempDir(), "release")
	out, _ := sw(t, d, "", "run", "--bg", "--heavy", "--name", "hog", "--",
		"i=0; while [ ! -e '"+release+"' ] && [ $i -lt 1200 ]; do sleep 0.1; i=$((i+1)); done")
	must(t, "STARTED job:hog", out, 0)
	defer sw(t, d, "", "run", "--stop", "hog")
	for i := 0; ; i++ {
		if held, _ := heavyUse(machineSlots()); len(held) == 1 {
			break
		}
		if i == 3000 {
			t.Fatal("the hog never took the heavy slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
	began := time.Now()
	out, c := sw(t, d, "b1", "run", "--heavy", "--name", "next", "--", "echo ran-next")
	must(t, "QUEUED job:next for a heavy slot: place 1 in line", out, c)
	must(t, "Wait: swairm wait job:next", out, c)
	if time.Since(began) > 5*time.Second {
		t.Fatalf("a queued run must return at once, took %s", time.Since(began))
	}
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = sw(t, d, "b1", "wait", "--for", "0.2", "job:next")
	must(t, "ran-next", out, 0)

	out, _ = sw(t, d, "", "run", "--bg", "--heavy", "--name", "hog2", "--", "sleep 1")
	must(t, "STARTED job:hog2", out, 0)
	defer sw(t, d, "", "run", "--stop", "hog2")
	t.Setenv("SWAIRM_CHECK", "1")
	out, c = sw(t, d, "b1", "run", "--heavy", "--name", "inside", "--", "echo ran-inside")
	must(t, "DONE job:inside exit 0", out, c)
	must(t, "ran-inside", out, c)
}
