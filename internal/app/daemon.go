package app

import (
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The machine daemon: one per user, started on demand (a launchd agent on macOS). It serves the board for every
// registered repository and runs a zero-token supervisor for each one that has `swairm conduct on`.

// devBuild: this is the development binary (bin/swairm-dev). It has its own launchd job, board port and berth name,
// so its daemon never replaces or hides the installed one's.
func devBuild() bool { return filepath.Base(selfPath()) == "swairm-dev" }

func launchLabel() string {
	if devBuild() {
		return "com.swairm.dev"
	}
	return "com.swairm.daemon"
}

type daemonInfo struct {
	Pid     int       `json:"pid"`
	Version string    `json:"version"`
	Exe     string    `json:"exe"`
	Port    int       `json:"port"`
	Started time.Time `json:"started"`
	// Unserved is why the board is not served (its port is taken); empty once it is.
	Unserved string `json:"unserved,omitempty"`
	MCPPort  int    `json:"mcp_port,omitempty"` // where MCP is served (mcp.go), 0 when not
}

// boardPort is the board's port: SWAIRM_PORT, else board_port.
func boardPort() int {
	return pickBoardPort(machineConfig().BoardPort, devBuild(), os.Getenv("SWAIRM_PORT"))
}

// pickBoardPort: the development binary takes the port above board_port. launchd starts its daemon at login too, and
// on the same port it took the installed one's board first: the owner's board showed the dev daemon's empty one.
func pickBoardPort(setting int, dev bool, env string) int {
	p := setting
	if dev && p < 65535 {
		p++
	}
	if env != "" {
		fmt.Sscan(env, &p)
	}
	return p
}

func boardURL(r *Repo) string {
	return fmt.Sprintf("http://127.0.0.1:%d/?repo=%s", boardPort(), r.Name())
}

func daemonFile() string { return filepath.Join(machineHome(), "daemon.json") }

// ensureDaemon starts the daemon if it is not running, and restarts it when this binary is newer.
func ensureDaemon() {
	if os.Getenv("SWAIRM_NO_DAEMON") != "" {
		return
	}
	home := machineHome()
	os.MkdirAll(home, 0o755)
	if f, ok := tryLock(filepath.Join(home, "daemon.lock")); ok {
		f.Close() // nobody holds it: no daemon
		startDaemon(false)
		return
	}
	var d daemonInfo
	if readJSON(daemonFile(), &d) == nil && d.Exe == selfPath() && d.Version != Version {
		startDaemon(true)
	}
}

// startDaemon (re)starts the machine daemon and returns once it is up on this version (or after 5s).
func startDaemon(restart bool) {
	launchDaemon(restart)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var d daemonInfo
		if readJSON(daemonFile(), &d) == nil && d.Version == Version && alive(d.Pid) {
			return
		}
	}
}

// agentVars make a process one agent's (conduct.go sets them on each agent it starts). The daemon serves the
// owner's board for every repository, so it keeps none of them, whoever's swairm command started it: a deploy
// restarts it from the next command, often an agent's, and the board then refused every owner action.
var agentVars = append([]string{"SWAIRM_AGENT", "SWAIRM_AS", "SWAIRM_HOOK"}, slices.Sorted(maps.Keys(bashTimeouts))...)

// machinePath is path without the directories inside a registered repository (a project's .venv/bin, the agents'
// swairm link in its .git/swarm/bin): the daemon runs every repository's agents, gates and jobs, and one
// project's tools must not come first for another's.
func machinePath(path string) string {
	repos := registeredRepos()
	var keep []string
	for _, d := range filepath.SplitList(path) {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(repos)), func(m string) bool {
			return d == m || strings.HasPrefix(d, m+string(filepath.Separator))
		}) {
			keep = append(keep, d)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// daemonEnv is this process's environment as the daemon's: no agent's identity, no repository's PATH.
func daemonEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case slices.Contains(agentVars, k):
		case k == "PATH":
			out = append(out, "PATH="+machinePath(v))
		default:
			out = append(out, kv)
		}
	}
	return out
}

// forgetAgent makes the running daemon's own environment daemonEnv, however it was started.
func forgetAgent() {
	for _, k := range agentVars {
		os.Unsetenv(k)
	}
	os.Setenv("PATH", machinePath(os.Getenv("PATH")))
}

func launchDaemon(restart bool) {
	exe := selfPath()
	if runtime.GOOS == "darwin" {
		plist := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", launchLabel()+".plist")
		want := launchPlist(exe)
		old, _ := os.ReadFile(plist)
		if os.Getenv("SWAIRM_AGENT") != "" && len(old) > 0 {
			want = string(old) // an agent restarts the owner's job as it is; it never writes its own settings into it
		}
		// A daemon launchd did not start (the fallback below) holds the lock, and launchd's own then exits at once,
		// again every 10 seconds: stop it first, so the restart is launchd's.
		var d daemonInfo
		if restart && readJSON(daemonFile(), &d) == nil && alive(d.Pid) && !launchdRuns(d.Pid) {
			stopPid(d.Pid)
			for end := time.Now().Add(5 * time.Second); alive(d.Pid) && time.Now().Before(end); {
				time.Sleep(100 * time.Millisecond)
			}
		}
		if err := os.WriteFile(plist, []byte(want), 0o644); err == nil {
			uid := fmt.Sprint(os.Getuid())
			// kickstart restarts the job as launchd loaded it: a changed job file only takes effect when loaded again.
			if restart && string(old) == want {
				if exec.Command("launchctl", "kickstart", "-k", "gui/"+uid+"/"+launchLabel()).Run() == nil {
					return
				}
			}
			tries := 1
			if exec.Command("launchctl", "bootout", "gui/"+uid+"/"+launchLabel()).Run() == nil {
				tries = 10 // a job was loaded: bootout can return before it is gone, and bootstrap fails until then
			}
			for i := 0; i < tries; i++ {
				if exec.Command("launchctl", "bootstrap", "gui/"+uid, plist).Run() == nil {
					return
				}
				time.Sleep(300 * time.Millisecond)
			}
		}
	}
	// Elsewhere (or if launchd refused): a detached process.
	if restart {
		var d daemonInfo
		if readJSON(daemonFile(), &d) == nil && alive(d.Pid) {
			stopPid(d.Pid)
			time.Sleep(500 * time.Millisecond)
		}
	}
	log, _ := os.OpenFile(filepath.Join(machineHome(), "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	c := exec.Command(exe, "daemon")
	c.Stdout, c.Stderr, c.Env, c.Dir = log, log, daemonEnv(), machineHome()
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// launchdRuns is whether pid is the process launchd runs for the daemon's job.
func launchdRuns(pid int) bool {
	out, _ := exec.Command("launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchLabel())).Output()
	return strings.Contains(string(out), fmt.Sprintf("\n\tpid = %d\n", pid))
}

// launchPlist is the launchd job. ProcessType is Standard, never Background: the daemon serves the board and
// starts the builders, and Background put all of them at the lowest priority with throttled disk, so on a busy
// machine the board took seconds to answer and every build ran slow.
func launchPlist(exe string) string {
	esc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
	}
	env := ""
	for _, k := range []string{"PATH", "HOME", "SWAIRM_HOME", "SWAIRM_PORT"} {
		v := os.Getenv(k)
		if k == "PATH" {
			v = machinePath(v)
		}
		if v != "" {
			env += fmt.Sprintf("<key>%s</key><string>%s</string>", k, esc(v))
		}
	}
	log := esc(filepath.Join(machineHome(), "daemon.log"))
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + launchLabel() + `</string>
<key>ProgramArguments</key><array><string>` + esc(exe) + `</string><string>daemon</string></array>
<key>EnvironmentVariables</key><dict>` + env + `</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ThrottleInterval</key><integer>10</integer>
<key>ProcessType</key><string>Standard</string>
<key>StandardOutPath</key><string>` + log + `</string>
<key>StandardErrorPath</key><string>` + log + `</string>
</dict></plist>
`
}

// cmdDaemon runs the daemon in the foreground (launchd runs it this way). --stop stops it; --status reports.
func cmdDaemon(e *Env, args []string) int {
	if len(args) > 0 {
		var d daemonInfo
		readJSON(daemonFile(), &d)
		switch args[0] {
		case "--status":
			if !alive(d.Pid) {
				e.say("NOT RUNNING")
				return 1
			}
			board := fmt.Sprintf("board http://127.0.0.1:%d/", d.Port)
			if d.Unserved != "" {
				board = "no board: " + d.Unserved
			}
			e.say("RUNNING pid %d version %s since %s · %s", d.Pid, d.Version, d.Started.Format("15:04"), board)
			return 0
		case "--stop":
			if runtime.GOOS == "darwin" {
				exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchLabel())).Run()
			}
			if alive(d.Pid) {
				stopPid(d.Pid)
			}
			e.say("STOPPED (the next swairm command starts it again)")
			return 0
		}
		return e.usage("daemon [--status | --stop]")
	}
	forgetAgent()
	stop := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	go func() { <-sig; quitting.Store(true) }()
	return runDaemon(e, boardPort(), stop)
}

// quitting: the daemon was asked to exit (a deploy restarts it with SIGTERM). It finishes what it is doing, so a
// ticket is never left half started, and exits; its agents run on and the next daemon adopts them.
var quitting atomic.Bool

// boardRetry is how often a daemon without its board tries the port again.
var boardRetry = 10 * time.Second

// daemonBoard is the daemon's board server. Its port can be taken when the daemon starts (another program, or a
// daemon launchd started first), and the daemon then ran on with no board until its next restart while the owner
// looked at whatever held the port: now it supervises without one and serves it as soon as the port is free.
type daemonBoard struct {
	mu     sync.Mutex
	srv    *http.Server
	closed bool
}

// listen serves the board on info's port if it is free and writes daemon.json with the port served; if it is not,
// info gets the error. It is false once close has run.
func (b *daemonBoard) listen(e *Env, info *daemonInfo) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", info.Port))
	if err != nil {
		info.Unserved = err.Error()
		return false
	}
	b.srv = &http.Server{Handler: boardHandler(), ReadHeaderTimeout: 10 * time.Second}
	go b.srv.Serve(ln)
	info.Port, info.Unserved = ln.Addr().(*net.TCPAddr).Port, ""
	writeJSON(daemonFile(), *info)
	go registerBoard(e, info.Port)
	return true
}

// retry tries the port every boardRetry until the board is served there or the daemon closes it.
func (b *daemonBoard) retry(e *Env, info daemonInfo) {
	for {
		time.Sleep(boardRetry)
		b.mu.Lock()
		closed := b.closed
		b.mu.Unlock()
		if closed {
			return
		}
		if b.listen(e, &info) {
			e.say("%s BOARD served at http://127.0.0.1:%d/ (its port was taken until now)", time.Now().Format(time.RFC3339), info.Port)
			return
		}
	}
}

func (b *daemonBoard) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.srv != nil {
		b.srv.Close()
	}
}

// runDaemon serves the board and supervises repositories until stop is closed.
func runDaemon(e *Env, port int, stop chan struct{}) int {
	home := machineHome()
	os.MkdirAll(home, 0o755)
	lock, ok := tryLock(filepath.Join(home, "daemon.lock"))
	if !ok {
		e.say("RUNNING already")
		return 0
	}
	defer lock.Close()
	info := daemonInfo{Pid: os.Getpid(), Version: Version, Exe: selfPath(), Port: port, Started: time.Now()}
	if mcp := listenMCP(e, &info); mcp != nil {
		defer mcp.Close() // before the lock is let go, as the board's
	}
	board := &daemonBoard{}
	defer board.close()         // before the lock is let go: the next daemon takes the lock, then the port
	if board.listen(e, &info) { // it writes daemon.json
		e.say("%s DAEMON %s pid %d board http://127.0.0.1:%d/", time.Now().Format(time.RFC3339), Version, os.Getpid(), info.Port)
	} else {
		writeJSON(daemonFile(), info)
		e.say("%s DAEMON %s pid %d, no board: %s. It tries the port again every %s; swairm doctor names what holds it", time.Now().Format(time.RFC3339), Version, os.Getpid(), info.Unserved, boardRetry)
		go board.retry(e, info)
	}
	go summarizeLoop(e, stop)
	go usageLoop(stop)
	go topLoop(stop)
	go netLoop(stop)
	go quotaLoop(stop)
	go healthLoop(stop)
	go peerLoop(e, stop) // other machines: listening for them, and the projects they build (peer.go)
	remote := make(chan struct{})
	go func() { rcLoop(stop); close(remote) }()
	defer func() { <-remote }() // never in the middle of a start: the next daemon would not know that server
	// Each repository's supervisor runs in a goroutine of its own (daemonSup.run): one repository's slow pass
	// never holds up another's launches, reaping, context limits or lane changes. This loop starts them and
	// forgets the ones that ended.
	sups := map[string]*daemonSup{}
	var stopped atomic.Bool
	for {
		if quitting.Load() {
			for _, d := range sups {
				<-d.done // its pass ends, and the builders whose worktree_reset still runs are started
			}
			e.say("%s DAEMON %s pid %d exits for a restart", time.Now().Format(time.RFC3339), Version, os.Getpid())
			return 0
		}
		select {
		case <-stop:
			stopped.Store(true)
		default:
		}
		for dir, d := range sups {
			select {
			case <-d.done:
				delete(sups, dir)
			default:
			}
		}
		for dir := range registeredRepos() {
			if sups[dir] == nil && !stopped.Load() {
				if r, err := openRepoQuiet(dir); err == nil {
					if f, on := r.conductFlag(); on {
						if l, ok := tryLock(r.p("conduct.lock")); ok {
							d := &daemonSup{lock: l, done: make(chan struct{})}
							sups[dir] = d
							go d.run(r, e, f.Lanes, &stopped)
						}
					}
				}
			}
		}
		if stopped.Load() && len(sups) == 0 {
			return 0
		}
		time.Sleep(time.Second)
	}
}

type daemonSup struct {
	s    *supervisor
	lock *os.File
	done chan struct{} // closed when its loop has ended
}

// run is one repository's supervisor: it starts it (adopting the agents a previous daemon left, which reads every
// agent record and takes a while in a big repository), then makes a pass a second until its agents are turned off
// and none is left, or the daemon exits for a restart. One that cannot start ends, and the next round tries again.
func (d *daemonSup) run(r *Repo, e *Env, lanes int, stopped *atomic.Bool) {
	defer close(d.done)
	s, err := newSupervisor(r, e, lanes)
	if err != nil {
		d.lock.Close()
		return
	}
	d.s = s
	for !quitting.Load() {
		d.s.r.freshConfig()
		f, on := d.s.r.conductFlag()
		if on {
			d.s.lanes = f.Lanes
		}
		on = on && !stopped.Load()
		d.s.tick(!on)
		if !on && d.s.idle() {
			os.Remove(d.s.r.p("conduct.json"))
			d.lock.Close()
			return
		}
		time.Sleep(time.Second)
	}
	if len(d.s.resetting) > 0 {
		d.s.e.say("WAITING for the worktree_reset of %d ticket(s) in %s before the restart", len(d.s.resetting), d.s.r.Name())
	}
	d.s.resetsEnded(true)
	d.s.spreadEnded(true)
}

// openRepoQuiet opens a registered repository, or fails if it has gone.
func openRepoQuiet(dir string) (*Repo, error) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return nil, err
	}
	return openRepo(dir)
}
