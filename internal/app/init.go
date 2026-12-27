package app

import (
	"crypto/sha1"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A project's init (decision 0092): the command in its swairm.json that sets a machine up with everything the
// project needs. It installs what it can; what only a person can do (a login, a licence, a password) it says on
// its last lines and exits non-zero, and swairm passes those lines on to the owner. It runs as a job named init, in
// the main checkout, when the project arrives on a machine (send.go) and by `swairm init`, and it must be safe to
// run again. On a machine a project has arrived on, nothing is built until its init has passed there.

const initDesc = "Sets this machine up with everything the project needs (swairm.json's init)"

// initRec is how the project's init stands on this machine.
type initRec struct {
	Due bool      `json:"due,omitempty"` // the project arrived here: nothing is built until its init has passed
	OK  bool      `json:"ok,omitempty"`  // its last run passed
	At  time.Time `json:"at,omitzero"`   // when its last run ended
	Err string    `json:"err,omitempty"` // why the last run failed: the end of what it printed
	Job time.Time `json:"job,omitzero"`  // the start of the run this is from: each run is recorded once
}

func (r *Repo) initState() initRec {
	var rec initRec
	readJSON(r.p("init.json"), &rec)
	return rec
}

// initWaits: the project arrived on this machine and its init has not passed here yet, so no agent starts.
func (r *Repo) initWaits() bool { return r.initState().Due }

// initShown is the init's state for the board and status: "" when nothing waits on it, "running", or why it failed.
func (r *Repo) initShown() string {
	rec := r.initState()
	switch {
	case !rec.Due:
		return ""
	case rec.Err != "":
		return rec.Err
	}
	return "running"
}

// settleInit records how the init job ended, once for each run. A run that passed lets the project be built
// here; one that failed keeps it waiting, and the owner is told what its last lines asked for. The daemon's pass
// and the command that waited for the run both come by when it ends, so reading the record and writing it is one
// step under a lock: whoever comes second finds it recorded.
func (r *Repo) settleInit() initRec {
	var rec initRec
	settle := func() error {
		rec = r.initState()
		j, err := r.job("init")
		if err != nil || j.running() || j.Started.Equal(rec.Job) {
			return nil
		}
		rec.Job, rec.At = j.Started, j.Ended
		if rec.At.IsZero() {
			rec.At = time.Now() // it went away without an exit code
		}
		if j.Exit == 0 && !j.Ended.IsZero() {
			rec.OK, rec.Due, rec.Err = true, false, ""
			r.event("INIT passed on %s: the project has what it needs here", machineName())
		} else {
			said := strings.Join(lines(tailOf(readFile(j.Log), 6, 600)), " · ")
			rec.OK, rec.Err = false, fmt.Sprintf("exit %d: %s", j.Exit, oneLine(said, 500))
			r.event("INIT failed on %s (%s)", machineName(), oneLine(rec.Err, 200))
			r.alertOnce(fmt.Sprintf("init-%x", sha1.Sum([]byte(rec.Err)))[:17], "", "Swarm: "+r.Name()+" needs you on "+machineName(),
				"Its init could not set the machine up, so nothing is built there yet. "+rec.Err+". When that is done: swairm init")
		}
		writeJSON(r.p("init.json"), rec)
		return nil
	}
	if withLock(r.p("init-settle.lock"), settle) != nil {
		settle() // no lock file can be made: recorded twice is better than not at all
	}
	return rec
}

// arrived notes that the project has just come to this machine and starts its init, if it has one: until that
// passes nothing is built here. It is whether there is one to wait for.
func (r *Repo) arrived() bool {
	if strings.TrimSpace(r.Cfg.Init) == "" {
		os.Remove(r.p("init.json"))
		return false
	}
	writeJSON(r.p("init.json"), initRec{Due: true})
	r.startInit()
	return true
}

// startInit runs `swairm init` for the project in a process of its own, which waits for the job and records how
// it ended.
func (r *Repo) startInit() {
	c := exec.Command(selfPath(), "init", "--for", "120")
	c.Dir, c.Env = r.Main, daemonEnv()
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// settleInits is the daemon's look at every project whose init is due on this machine: a run that ended is
// recorded, and one that never started (the process that was to run it went away) is started.
func settleInits() {
	for dir := range registeredRepos() {
		var rec initRec
		if readJSON(filepath.Join(dir, ".git", "swarm", "init.json"), &rec) != nil || !rec.Due {
			continue
		}
		r, err := openRepoQuiet(dir)
		if err != nil {
			continue
		}
		rec = r.settleInit()
		if _, err := r.job("init"); rec.Due && rec.Job.IsZero() && err != nil && strings.TrimSpace(r.Cfg.Init) != "" {
			r.startInit()
		}
	}
}

// cmdInit runs the project's init on this machine now and says how it went: what the script printed last, then
// one line. It waits as swairm run does; a run that takes longer goes on by itself and is recorded when it ends.
// A run already going (the one started when the project arrived) is waited for, never started beside.
func cmdInit(e *Env, r *Repo, who string, args []string) int {
	forMin := waitMin()
	for i := 0; i < len(args); i++ {
		if args[i] != "--for" || i+1 >= len(args) {
			return e.usage("init [--for MIN]   (runs swairm.json's init on this machine: it sets the machine up for the project)")
		}
		fmt.Sscan(args[i+1], &forMin)
		i++
	}
	cmd := strings.TrimSpace(r.Cfg.Init)
	if cmd == "" {
		e.say("NO INIT %s has no init in swairm.json: the command that sets a machine up with everything the project needs. Set it: swairm config init='<command>'", r.Name())
		return 1
	}
	var started strings.Builder
	code := 0
	withLock(r.p("init.lock"), func() error {
		if j, err := r.job("init"); err == nil && j.running() {
			return nil
		}
		code = cmdRun(&Env{Out: &started, Cwd: r.Main, As: e.As}, r, who, []string{"--bg", "--name", "init", "--desc", initDesc, "--", cmd})
		return nil
	})
	if code != 0 {
		e.say("%s", strings.TrimSpace(started.String()))
		return code
	}
	if !r.waitJob("init", time.Duration(forMin*float64(time.Minute)), who) {
		e.say("INIT still runs on %s: you are told if it fails, and swairm status says how it stands", machineName())
		return 0
	}
	r.sayJob(e, "init")
	if rec := r.settleInit(); !rec.OK {
		e.say("INIT FAILED on %s. Do what its last lines ask, then: swairm init", machineName())
		return 1
	}
	e.say("INIT passed on %s: the project has what it needs there", machineName())
	return 0
}
