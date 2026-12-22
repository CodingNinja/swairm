package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Job is a command running detached, with its output in a log. It survives the agent's tool call.
type Job struct {
	Name    string    `json:"name"`
	Argv    []string  `json:"argv"`
	Dir     string    `json:"dir"`
	Env     []string  `json:"env,omitempty"`
	Heavy   bool      `json:"heavy,omitempty"`
	Owner   string    `json:"owner,omitempty"`
	Repo    string    `json:"repo,omitempty"`
	Desc    string    `json:"desc,omitempty"`   // what it is for, in markdown (what it serves, its URLs): shown under it on the board
	Type    string    `json:"type,omitempty"`   // daemon (run --daemon: runs until stopped) or oneshot, the default
	Queued  string    `json:"queued,omitempty"` // while it waits for a heavy slot: its place in line
	First   bool      `json:"first,omitempty"`  // a fix, focused or awaited ticket, or red gate run: first in its repository's line
	Alone   string    `json:"alone,omitempty"`  // its heavy_alone word: no other job of its repository with that word runs beside it
	Log     string    `json:"log"`
	Pid     int       `json:"pid,omitempty"`
	Started time.Time `json:"started"`
	Ran     time.Time `json:"ran,omitzero"`  // when its command started: after any wait for a heavy slot
	Now     bool      `json:"now,omitempty"` // the owner started it at once, past the heavy slots: it holds none
	Ended   time.Time `json:"ended,omitzero"`
	Exit    int       `json:"exit"`
}

func (r *Repo) jobFile(name string) string { return r.p("jobs", name+".json") }

func (r *Repo) job(name string) (Job, error) {
	var j Job
	err := readJSON(r.jobFile(name), &j)
	return j, err
}

func (j Job) running() bool { return j.Ended.IsZero() && alive(j.Pid) }

// selfPath is this binary's real file, links resolved. Run through the agents' PATH link it would otherwise be
// that link: a daemon an agent's command started then pointed the link at itself (a loop), and every swairm call
// in that repository failed with "too many levels of symbolic links".
func selfPath() string {
	p := os.Getenv("SWAIRM_SELF")
	if p == "" {
		p, _ = os.Executable()
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

var nameRe = strings.NewReplacer("/", "-", " ", "-", ":", "-")

// Job types: a daemon serves until it is stopped (a server, a watcher); a oneshot runs to an end (a build, the
// checks, a script). It is said when the job starts (run --daemon); a job started without it is a oneshot.
const (
	jobDaemon  = "daemon"
	jobOneshot = "oneshot"
)

// kind is the job's type: daemon or oneshot.
func (j Job) kind() string { return cmp.Or(j.Type, jobOneshot) }

// daemon: a job that runs until stopped, said so when it started or named by stuck.servers.
func (r *Repo) daemon(j Job) bool { return j.Type == jobDaemon || r.Cfg.Stuck.server(j.Name) }

// startJob starts argv detached, or returns the job of that name if it is still running. alone is the job's
// heavy_alone word ("" for none): such a job is heavy, and waits while another with the same word runs.
// A daemon (typ, or a name stuck.servers matches) has no such word: it runs for hours beside the jobs that use the
// same data, and would otherwise hold their place, and a heavy slot, until it is stopped. desc is what it is for.
func (r *Repo) startJob(name string, argv []string, dir string, heavy bool, alone, owner, desc, typ string, env ...string) (Job, error) {
	name = nameRe.Replace(name)
	if j, err := r.job(name); err == nil && j.running() {
		return j, nil
	}
	j := Job{Name: name, Argv: argv, Dir: dir, Env: env, Heavy: heavy || alone != "", Alone: alone, Owner: owner, Repo: r.Name(), Desc: desc, Type: typ,
		Log: r.p("jobs", name+".log"), Started: time.Now(), Exit: -1, First: r.jobFirst(owner)}
	if r.daemon(j) {
		j.Alone, j.Heavy = "", heavy
	}
	r.announceOn(owner, "job started", name+": "+oneLine(strings.Join(argv, " "), 200), r.jobLink(name))
	return r.launch(j)
}

// launch writes job j and starts the detached process that runs it.
func (r *Repo) launch(j Job) (Job, error) {
	name := j.Name
	if err := writeJSON(r.jobFile(name), j); err != nil {
		return j, err
	}
	logf, err := os.Create(j.Log)
	if err != nil {
		return j, err
	}
	defer logf.Close()
	c := exec.Command(selfPath(), "_job", r.jobFile(name))
	c.Stdout, c.Stderr = logf, logf
	detach(c)
	if err := c.Start(); err != nil {
		return j, err
	}
	go c.Wait()                // reap it if we are still here when it ends
	for i := 0; i < 100; i++ { // the child records its own pid; wait briefly for it
		if jj, err := r.job(name); err == nil && jj.Pid != 0 {
			return jj, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	j.Pid = c.Process.Pid
	return j, nil
}

// findJob finds a job by its repository and name for a board request. A name is one path element.
func findJob(repo, name string) (*Repo, Job, error) {
	if name == "" || name != nameRe.Replace(name) || strings.Contains(name, "..") {
		return nil, Job{}, fmt.Errorf("no job %q", name)
	}
	r, _, err := repoByName(repo)
	if err != nil {
		return nil, Job{}, err
	}
	j, err := r.job(name)
	if err != nil {
		return nil, Job{}, fmt.Errorf("no job %q in %s", name, r.Name())
	}
	return r, j, nil
}

// logTail is the end of a job's log, at most n bytes, starting at a whole line.
func (r *Repo) logTail(j Job, n int64) string {
	f, err := os.Open(j.Log)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, _ := f.Stat()
	off := max(0, st.Size()-n)
	b := make([]byte, st.Size()-off)
	n2, _ := f.ReadAt(b, off)
	s := string(b[:n2])
	if off > 0 {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return s
}

// stopJob waits for the process tree to stop before recording its end or allowing a restart under the same name.
func (r *Repo) stopJob(j Job) error {
	if err := stopJobProcess(j.Pid); err != nil {
		return err
	}
	f := r.jobFile(j.Name)
	return withLock(f+".lock", func() error {
		var cur Job
		if err := readJSON(f, &cur); err != nil {
			return err
		}
		if cur.Pid != j.Pid || !cur.Started.Equal(j.Started) {
			return nil // another run has already replaced it
		}
		cur.Ended, cur.Exit, cur.Queued = time.Now(), -2, ""
		return writeJSON(f, cur)
	})
}

// stopJobByOwner stops a job for the owner (the board's Stop): the event log records it and the ticket that started
// it is told, so its builder does not take the stop for a crash. It says what happened in one line.
func (r *Repo) stopJobByOwner(j Job) string {
	if !j.running() {
		return "ENDED job:" + j.Name + " already"
	}
	if err := r.stopJob(j); err != nil {
		return "FAILED job:" + j.Name + ": " + err.Error()
	}
	r.event("STOPPED job:%s by the owner (on the board), after %s", j.Name, ago(time.Since(j.Started)))
	if idRe.MatchString(j.Owner) {
		if _, err := os.Stat(r.ticketFile(j.Owner)); err == nil {
			r.tell("human", j.Owner, fmt.Sprintf("The owner stopped your job %s on the board after %s. Do not start it again unless you need its result; if you do, say why in your next save.", j.Name, ago(time.Since(j.Started))))
		}
	}
	return "STOPPED job:" + j.Name
}

// restartJobByOwner stops a running job and starts it again as it was first started: the same name, command,
// directory, environment, heavy slot and owner (the board's Restart). Whoever waits for it waits for the new run, and
// the ticket that started it is told.
func (r *Repo) restartJobByOwner(j Job) (string, error) {
	if j.running() {
		if err := r.stopJob(j); err != nil {
			return "", err
		}
	}
	nj, err := r.startJob(j.Name, j.Argv, j.Dir, j.Heavy, j.Alone, j.Owner, j.Desc, j.Type, j.Env...)
	if err != nil {
		return "", err
	}
	r.event("RESTARTED job:%s by the owner (on the board)", j.Name)
	if idRe.MatchString(j.Owner) {
		if _, err := os.Stat(r.ticketFile(j.Owner)); err == nil {
			r.tell("human", j.Owner, fmt.Sprintf("The owner restarted your job %s on the board. Its earlier output is gone; swairm wait job:%s waits for the new run.", j.Name, j.Name))
		}
	}
	return fmt.Sprintf("RESTARTED job:%s (pid %d)", nj.Name, nj.Pid), nil
}

// runJobNow starts a job that waits for a heavy slot at once, without one (the board's Run now, `run --now`): the
// owner's call, so the machine runs one heavy job more than its slots for as long as it takes. It is the owner's
// only: an agent that could do it would skip every queue. The waiting process has not started the command yet, so
// it is stopped and the job started again as it was, marked to take no slot. That works whatever binary the waiting
// process runs: one started before a deploy never looks for anything new. Whoever waits for the job waits for the
// new process (waitJob follows a restart). It says what happened in one line.
func (r *Repo) runJobNow(j Job, by string) string {
	if !j.running() {
		return "ENDED job:" + j.Name + " already"
	}
	if !j.Ran.IsZero() || !j.Heavy {
		return "RUNNING job:" + j.Name + " already: it is not waiting for a heavy slot"
	}
	nj := j
	nj.Pid, nj.Queued, nj.Now, nj.Ran, nj.Ended, nj.Exit = 0, "", true, time.Time{}, time.Time{}, -1
	// Recorded with no process first, so a builder's wait does not take the waiting process's end for the job's.
	saveJob(r.jobFile(j.Name), &nj)
	if err := stopJobProcess(j.Pid); err != nil {
		saveJob(r.jobFile(j.Name), &j)
		return fmt.Sprintf("BUSY job:%s could not stop its wait: %v", j.Name, err)
	}
	nj, err := r.launch(nj)
	if err != nil {
		return "FAILED job:" + j.Name + ": " + err.Error()
	}
	r.event("RAN NOW job:%s by %s, without a heavy slot, after %s waiting", j.Name, by, ago(time.Since(j.Started)))
	return fmt.Sprintf("STARTED job:%s now, without a heavy slot (pid %d)", nj.Name, nj.Pid)
}

// waitJob waits up to d for the job to end, keeping the owner's heartbeat. It reports whether it ended. A message
// to the owner ends the wait early (the job runs on): the caller prints it with sayUnread.
func (r *Repo) waitJob(name string, d time.Duration, owner string) bool {
	deadline := time.Now().Add(d)
	for {
		j, err := r.job(name)
		if err != nil {
			return false
		}
		if !j.Ended.IsZero() {
			return true
		}
		if j.Pid != 0 && !alive(j.Pid) {
			time.Sleep(200 * time.Millisecond)
			now, _ := r.job(name)
			if now.Pid != j.Pid { // restarted under the same name (the board's Restart): wait for the new one
				continue
			}
			if now.Ended.IsZero() {
				now.Ended, now.Exit = time.Now(), -2
				writeJSON(r.jobFile(name), now)
			}
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		if owner != "" {
			if ms, _ := r.unread(owner); len(ms) > 0 {
				return false
			}
		}
		if owner != "" && idRe.MatchString(owner) {
			if _, err := os.Stat(r.ticketFile(owner)); err == nil {
				r.touch(owner)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// saveJob writes job j to its file f under the job's lock, keeping the description set while it ran (describeJob).
func saveJob(f string, j *Job) {
	withLock(f+".lock", func() error {
		var cur Job
		if readJSON(f, &cur) == nil {
			j.Desc, j.Type = cur.Desc, cur.Type // set while it runs (describeJob, setJobType)
		}
		return writeJSON(f, *j)
	})
}

// describeJob sets what job name is for, in markdown, while it runs or after; "" clears it.
func (r *Repo) describeJob(name, desc string) error {
	f := r.jobFile(nameRe.Replace(name))
	return withLock(f+".lock", func() error {
		var j Job
		if err := readJSON(f, &j); err != nil {
			return fmt.Errorf("no job %s", name)
		}
		j.Desc = strings.TrimSpace(desc)
		return writeJSON(f, j)
	})
}

// setJobType makes job name a daemon or a oneshot, while it runs or after.
func (r *Repo) setJobType(name, typ string) error {
	if typ != jobDaemon && typ != jobOneshot {
		return fmt.Errorf("a job's type is %s or %s", jobDaemon, jobOneshot)
	}
	f := r.jobFile(nameRe.Replace(name))
	return withLock(f+".lock", func() error {
		var j Job
		if err := readJSON(f, &j); err != nil {
			return fmt.Errorf("no job %s", name)
		}
		j.Type = typ
		return writeJSON(f, j)
	})
}

// cmdJobChild is the detached process behind a job: take a slot if heavy, run, record the exit code.
func cmdJobChild(args []string) int {
	if len(args) != 1 {
		return 2
	}
	f := args[0]
	var j Job
	if err := readJSON(f, &j); err != nil {
		return 1
	}
	j.Pid = os.Getpid()
	saveJob(f, &j)
	if j.Now {
		fmt.Println("swairm: started now by the owner, without a heavy slot")
	} else if j.Heavy {
		r, _ := openRepoQuiet(j.Dir) // nil: the job's folder is in no repository, so it takes the machine's
		dir, n := slotPool(r)
		slot := takeSlot(dir, n, j.Repo, j.Name, j.Alone, j.First, func(q string) {
			j.Queued = q
			saveJob(f, &j)
			if q != "" {
				fmt.Println("swairm: waiting for a heavy slot:", q)
			}
		})
		defer slot.Close()
	}
	j.Queued, j.Ran = "", time.Now()
	saveJob(f, &j)
	c := exec.Command(j.Argv[0], j.Argv[1:]...)
	c.Dir = j.Dir
	c.Env = append(append(os.Environ(), j.Env...), jobPidVar+"="+fmt.Sprint(j.Pid)) // its detached runs are still its own (detach.go)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	err := c.Run()
	j.Exit = 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		j.Exit = ee.ExitCode()
	} else if err != nil {
		fmt.Println("swairm:", err)
		j.Exit = 127
	}
	j.Ended = time.Now()
	saveJob(f, &j)
	if r, err := openRepoQuiet(j.Dir); err == nil {
		what, how := "job finished", "exit 0"
		if j.Exit != 0 {
			what, how = "job failed", fmt.Sprintf("exit %d", j.Exit)
		}
		r.announceOn(j.Owner, what, fmt.Sprintf("%s: %s after %s", j.Name, how, ago(j.Ended.Sub(j.Started))), "")
		if waited := j.Ran.Sub(j.Started); j.Heavy && waited >= time.Second {
			got := "got a slot"
			if j.Now {
				got = "run now by the owner"
			}
			r.activity(span{Start: j.Started, End: j.Ran, Kind: "slot", Ticket: r.ticketOf(j.Owner), Who: j.Owner, What: j.Name, Result: got})
		}
		r.activity(span{Start: j.Ran, End: j.Ended, Kind: "job", Ticket: r.ticketOf(j.Owner), Who: j.Owner, What: j.Name,
			Result: how, Note: strings.Join(j.Argv, " ")})
	}
	return 0
}

// The machine's heavy slots are shared fairly between the repositories that have none of their own: a free slot
// goes to the waiting repository that holds the fewest, then to fixes, focused or awaited work, then to whoever has
// waited longest. No slot is kept for a repository that is not waiting: with three slots that left one idle while
// another repository's jobs queued. A repository that sets heavy_own has that many slots of its own, in a folder
// apart: its jobs wait only for each other (decision 0088).
//
// A slot is a file lock, so a job that dies frees its slot.
type slotInfo struct {
	Repo  string    `json:"repo"`
	Job   string    `json:"job"`
	Pid   int       `json:"pid"`
	Since time.Time `json:"since"`
	First bool      `json:"first,omitempty"`
	Alone string    `json:"alone,omitempty"` // its repository's heavy_alone word, if its command has one
}

// machineSlots is the folder of the machine's heavy slots.
func machineSlots() string { return filepath.Join(machineHome(), "slots") }

// slotPool is where a repository's heavy jobs take their slot and how many slots there are: its own heavy_own, in
// a folder of its own under the machine's, else the machine's heavy_slots. r is nil for a job with no repository.
func slotPool(r *Repo) (dir string, n int) {
	if r != nil && r.Cfg.HeavyOwn > 0 {
		h := fnv.New32a()
		h.Write([]byte(r.Main))
		return filepath.Join(machineSlots(), "own", fmt.Sprintf("%s-%08x", notAlnum.ReplaceAllString(r.Name(), "-"), h.Sum32())), r.Cfg.HeavyOwn
	}
	return machineSlots(), machineConfig().HeavySlots
}

// takeSlot blocks until this job may have one of the n slots in dir; note is called when its place in line changes.
func takeSlot(dir string, n int, repo, job, alone string, first bool, note func(string)) *os.File {
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
	me := slotInfo{Repo: repo, Job: job, Pid: os.Getpid(), Since: time.Now(), First: first, Alone: alone}
	ticket := filepath.Join(dir, "queue", fmt.Sprintf("%020d-%d.json", me.Since.UnixNano(), me.Pid))
	writeJSON(ticket, me)
	defer os.Remove(ticket)
	last := ""
	for {
		var got *os.File
		place := ""
		withLock(filepath.Join(dir, "queue.lock"), func() error {
			got, place = slotTurn(dir, n, me, ticket)
			return nil
		})
		if got != nil {
			if last != "" {
				note("")
			}
			return got
		}
		if place != last {
			last = place
			note(place)
		}
		time.Sleep(time.Second)
	}
}

// slotTurn decides, under the queue lock, whether me is next and a slot is free; else it says where me stands.
func slotTurn(dir string, n int, me slotInfo, ticket string) (*os.File, string) {
	held := map[string]int{}
	alone := map[[2]string]string{} // repository and heavy_alone word: the running job that has it
	var free []*os.File
	var freeAt []int
	inUse := 0
	for i := 0; i < n; i++ {
		if f, ok := tryLock(filepath.Join(dir, fmt.Sprintf("slot-%d", i))); ok {
			free, freeAt = append(free, f), append(freeAt, i)
			continue
		}
		inUse++
		var h slotInfo
		readJSON(filepath.Join(dir, fmt.Sprintf("slot-%d.json", i)), &h)
		held[h.Repo]++
		if h.Alone != "" {
			alone[[2]string{h.Repo, h.Alone}] = h.Job
		}
	}
	closeAll := func(keep int) {
		for i, f := range free {
			if i != keep {
				f.Close()
			}
		}
	}
	var line []slotInfo // waiters, best first
	names, _ := filepath.Glob(filepath.Join(dir, "queue", "*.json"))
	for _, f := range names { // sorted by name: oldest first
		var w slotInfo
		if readJSON(f, &w) != nil || !alive(w.Pid) {
			os.Remove(f)
			continue
		}
		line = append(line, w)
	}
	// Fewest held first, so every repository gets its share; then a red base's fix ahead of its repository's other
	// jobs (a fix's make check once queued behind four builders' full suites, 17 minutes each).
	sort.SliceStable(line, func(i, j int) bool {
		if hi, hj := held[line[i].Repo], held[line[j].Repo]; hi != hj {
			return hi < hj
		}
		return line[i].First && !line[j].First
	})
	// A job whose heavy_alone word a running job of its repository has stands aside until that one ends: the same
	// command on the same data never runs twice at once (two copies of one large build once filled the machine's
	// swap and every agent crawled). The others in line pass it.
	pos, behind := -1, ""
	var may []slotInfo
	for _, w := range line {
		mine := w.Pid == me.Pid && w.Since.Equal(me.Since)
		if j, ok := alone[[2]string{w.Repo, w.Alone}]; ok && w.Alone != "" {
			if mine {
				behind = j
			}
			continue
		}
		if mine {
			pos = len(may)
		}
		may = append(may, w)
	}
	if pos == 0 && len(free) > 0 {
		me.Since = time.Now()
		writeJSON(filepath.Join(dir, fmt.Sprintf("slot-%d.json", freeAt[0])), me)
		closeAll(0)
		return free[0], ""
	}
	closeAll(-1)
	var who []string
	for r, c := range held {
		if r == "" {
			r = "another job"
		}
		who = append(who, fmt.Sprintf("%s %d", r, c))
	}
	sort.Strings(who)
	use := fmt.Sprintf("%d of %d in use (%s)", inUse, n, strings.Join(who, ", "))
	if behind != "" {
		return nil, fmt.Sprintf("after job:%s, one %q job at a time (heavy_alone); %s", behind, me.Alone, use)
	}
	if pos < 0 {
		return nil, use
	}
	return nil, fmt.Sprintf("place %d in line; %s", pos+1, use)
}

// jobFirst: a job of a red base's fix ticket, a focused ticket or one someone waits on, or the gate run while
// the base is red, goes first in its line.
func (r *Repo) jobFirst(owner string) bool {
	if owner == "gate" {
		return r.gateState().State == "red"
	}
	t, err := r.load(owner)
	if err != nil || t.State == Landed || t.State == Cancelled {
		return false
	}
	if t.Milestone == "fix" {
		return true
	}
	ts := r.all()
	_, focused := r.focus(ts)
	return focused[owner] || r.awaitedSet(ts)[owner]
}

// runShell runs a shell command in dir with output to log; it returns the exit code.
// passEnv is all a check or the gate takes from its caller's environment: where things are, never options.
// Anything else a check needs (GOFLAGS, PYTEST_ADDOPTS, ...) is declared in "env" in swairm.json or written in
// the command, so what verified a ticket is on the record. `GOFLAGS=... swairm done` once changed a check with
// no trace. tox (pass_env) and Bazel (strict action env) work the same way.
var passEnv = map[string]bool{"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "TMPDIR": true,
	"LANG": true, "TZ": true, "TERM": true, "SSH_AUTH_SOCK": true,
	"SYSTEMROOT": true, "PATHEXT": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true, "TEMP": true,
	"TMP": true, "COMSPEC": true, "HOMEDRIVE": true, "HOMEPATH": true}

// verifyEnv splits the caller's environment into what a check gets and the names it does not get.
func verifyEnv() (pass, dropped []string) {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if passEnv[u] || strings.HasPrefix(u, "LC_") || strings.HasPrefix(u, "XDG_") || strings.HasPrefix(u, "SWAIRM_") {
			pass = append(pass, kv)
		} else if k != "" {
			dropped = append(dropped, k)
		}
	}
	return pass, dropped
}

// droppedOptions names the caller's variables that look like tool options and will not reach a check.
func droppedOptions() []string {
	var out []string
	_, dropped := verifyEnv()
	for _, k := range dropped {
		u := strings.ToUpper(k)
		if u == "XPC_FLAGS" { // launchd's own
			continue
		}
		for _, suf := range []string{"FLAGS", "OPTS", "OPTIONS", "ARGS"} {
			if strings.HasSuffix(u, suf) {
				out = append(out, k)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

const droppedNote = `NOTE %s not passed to %s: only "env" in swairm.json and the command itself set options`

// runShell runs a check or the gate: the caller's environment is cut down to passEnv, then env is added.
func runShell(cmd, dir, log string, env []string) int {
	return runShellCtx(context.Background(), cmd, dir, log, env)
}

// runShellCtx is runShell stopped when ctx ends (a deadline that catches a hang).
func runShellCtx(ctx context.Context, cmd, dir, log string, env []string) int {
	f, err := os.Create(log)
	if err != nil {
		return 127
	}
	defer f.Close()
	c := exec.CommandContext(ctx, "bash", "-c", cmd)
	c.WaitDelay = 5 * time.Second
	c.Dir = dir
	base, _ := verifyEnv()
	c.Env = append(append(base, env...), "SWAIRM_CHECK=1") // a `swairm run` inside waits for its result (queuedNow)
	c.Stdout, c.Stderr = f, f
	err = c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		fmt.Fprintln(f, "swairm:", err)
		return 127
	}
	return 0
}

func cmdRun(e *Env, r *Repo, who string, args []string) int {
	heavy, bg, quiet, typ := false, false, false, ""
	name, stop, desc, hasDesc, now := "", "", "", false, ""
	forMin := waitMin()
	var cmd []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			cmd = args[i+1:]
			i = len(args)
		case a == "--heavy":
			heavy = true
		case a == "--bg":
			bg = true
		case a == "--quiet":
			quiet = true
		case a == "--daemon":
			typ = jobDaemon
		case a == "--oneshot":
			typ = jobOneshot
		case a == "--name" && i+1 < len(args):
			name = args[i+1]
			i++
		case a == "--desc" && i+1 < len(args):
			desc, hasDesc = args[i+1], true
			i++
		case a == "--stop" && i+1 < len(args):
			stop = args[i+1]
			i++
		case a == "--now" && i+1 < len(args):
			now = args[i+1]
			i++
		case a == "--for" && i+1 < len(args):
			fmt.Sscan(args[i+1], &forMin)
			i++
		default:
			cmd = args[i:]
			i = len(args)
		}
	}
	if stop != "" {
		j, err := r.job(stop)
		if err != nil {
			return e.fail(fmt.Errorf("no job %s", stop))
		}
		if j.running() {
			if err := r.stopJob(j); err != nil {
				return e.fail(err)
			}
		}
		e.say("STOPPED job:%s", stop)
		return 0
	}
	if now != "" {
		if !ownerSession(who) {
			return e.fail(errors.New("REFUSED running a job before its heavy slot is the owner's call, from the board or their own session"))
		}
		j, err := r.job(nameRe.Replace(now))
		if err != nil {
			return e.fail(fmt.Errorf("no job %s", now))
		}
		e.say("%s", r.runJobNow(j, "the owner"))
		return 0
	}
	if len(cmd) == 0 && typ != "" && name != "" { // a job's type, changed after it started
		if err := r.setJobType(name, typ); err != nil {
			return e.fail(err)
		}
		r.event("TYPE job:%s %s by %s", name, typ, who)
		e.say("TYPE job:%s %s", name, typ)
		if !hasDesc {
			return 0
		}
	}
	if len(cmd) == 0 && hasDesc && name != "" { // a job's description, set or changed after it started
		if err := r.describeJob(name, desc); err != nil {
			return e.fail(err)
		}
		r.event("DESCRIBED job:%s by %s", name, who)
		e.say("DESCRIBED job:%s", name)
		return 0
	}
	if len(cmd) == 0 {
		return e.usage("run [--heavy] [--quiet] [--daemon] [--name N] [--desc \"markdown\"] [--for MIN] [--bg] -- <command>   ·   run --stop N   ·   run --now N\n--daemon: it runs until stopped (a server, a watcher): never counted as stuck, shown as a daemon on the board; run --name N --daemon|--oneshot changes it\n--now: the owner starts a job that waits for a heavy slot at once, without one\n--quiet: only on a quiet machine (1-minute load under the core count), else SKIPPED, exit 0: for perf tests and benchmarks\n--desc: what it is for, shown under it on the board's Jobs (what it serves, its URLs); run --name N --desc \"...\" sets it after it started")
	}
	if name == "" {
		n, _ := r.next("job")
		name = fmt.Sprintf("%s-%d", who, n)
	}
	// A perf test or benchmark on a busy machine measures the machine, not the code: it is skipped, never waited
	// for (a benchmark once ran at load 40 on 10 cores). Skipping passes, so a check may use it.
	if ok, why := quietMachine(); quiet && !ok {
		r.event("SKIPPED job:%s (quiet run on a busy machine: %s)", name, why)
		e.say("SKIPPED job:%s: the machine is busy (%s). Not run, exit 0: list it as still to run on a quiet machine", name, why)
		return 0
	}
	env := append(r.cfgEnv(), "SWAIRM_JOB="+name)
	if t, err := r.load(who); err == nil {
		env = append(env, checkEnv(t)...)
	}
	script := jobScript(cmd)
	j, err := r.startJob(name, []string{"bash", "-c", script}, e.Cwd, heavy, aloneWord(r.Cfg, script), who, desc, typ, env...)
	if err != nil {
		return e.fail(err)
	}
	if bg {
		e.say("STARTED job:%s (log %s). Wait: swairm wait job:%s", j.Name, j.Log, j.Name)
		return 0
	}
	if q := r.queuedNow(j); q != "" {
		e.say("QUEUED job:%s for a heavy slot: %s. It starts by itself; do not run it again. Wait: swairm wait job:%s", j.Name, q, j.Name)
		return 0
	}
	if !r.waitJob(j.Name, time.Duration(forMin*float64(time.Minute)), who) {
		r.sayUnread(e, who)
		e.say("RUNNING job:%s after %s (log %s). Wait: swairm wait job:%s", j.Name, ago(time.Since(j.Started)), j.Log, j.Name)
		return 0
	}
	return r.sayJob(e, j.Name)
}

// queuedNow is where a heavy job just started stands in line, "" once it has a slot (or ends) within two seconds.
// A run that must queue returns at once with the job's name instead of blocking the agent's command while it
// waits: the owner sees which job holds the agent up and can start it now (runJobNow), and the agent may do
// something else meanwhile. A run inside a check, the gate or another job still waits, for its result decides
// what runs next.
func (r *Repo) queuedNow(j Job) string {
	if !j.Heavy || os.Getenv("SWAIRM_CHECK") != "" || os.Getenv("SWAIRM_JOB") != "" {
		return ""
	}
	for i := 0; i < 40; i++ {
		jj, err := r.job(j.Name)
		if err != nil || !jj.Ran.IsZero() || !jj.Ended.IsZero() {
			return ""
		}
		if jj.Queued != "" {
			return jj.Queued
		}
		time.Sleep(50 * time.Millisecond)
	}
	return ""
}

// jobScript is the bash script for the words after `run --`. One word is a script as written
// ('cd x && make'); several are a command and its arguments, each quoted so the caller's quoting survives
// (bash -c "cd x && make" stays one argument to bash -c).
func jobScript(cmd []string) string {
	if len(cmd) == 1 {
		return cmd[0]
	}
	q := make([]string, len(cmd))
	for i, a := range cmd {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

// sayJob prints a finished job's result: one line, then the tail of its log.
func (r *Repo) sayJob(e *Env, name string) int {
	j, err := r.job(name)
	if err != nil {
		return e.fail(err)
	}
	out := readFile(j.Log)
	secs := j.Ended.Sub(j.Started).Seconds()
	switch {
	case j.Exit == 0:
		e.say("DONE job:%s exit 0 in %.1fs", name, secs)
		if t := strings.TrimSpace(lastLines(out, 10)); t != "" {
			e.say("%s", t)
		}
	case j.Exit == -2:
		e.say("DIED job:%s (its process went away without an exit code; log %s)", name, j.Log)
		e.say("%s", lastLines(out, 20))
	default:
		e.say("FAIL job:%s exit %d in %.1fs (log %s)", name, j.Exit, secs, j.Log)
		e.say("%s", lastLines(out, 40))
	}
	if j.Exit != 0 {
		return 1
	}
	return 0
}
