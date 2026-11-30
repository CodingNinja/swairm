package app

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// The machine daemon: one per user, started on demand (a launchd agent on macOS). It serves the board for every
// registered repository and runs a zero-token supervisor for each one that has `swairm conduct on`.

// launchLabel: the development binary (bin/swairm-dev) gets its own launchd job, so it never replaces an install.
func launchLabel() string {
	if filepath.Base(selfPath()) == "swairm-dev" {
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
}

func boardPort() int {
	p := machineConfig().BoardPort
	if s := os.Getenv("SWAIRM_PORT"); s != "" {
		fmt.Sscan(s, &p)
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

func launchDaemon(restart bool) {
	exe := selfPath()
	if runtime.GOOS == "darwin" {
		plist := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", launchLabel()+".plist")
		want := launchPlist(exe)
		old, _ := os.ReadFile(plist)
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
	c.Stdout, c.Stderr = log, log
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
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
		if v := os.Getenv(k); v != "" {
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
			e.say("RUNNING pid %d version %s since %s · board http://127.0.0.1:%d/", d.Pid, d.Version, d.Started.Format("15:04"), d.Port)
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
	stop := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	go func() { <-sig; quitting.Store(true) }()
	return runDaemon(e, boardPort(), stop)
}

// quitting: the daemon was asked to exit (a deploy restarts it with SIGTERM). It finishes what it is doing, so a
// ticket is never left half started, and exits; its agents run on and the next daemon adopts them.
var quitting atomic.Bool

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
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		e.say("WARN board not served: %v", err)
	} else {
		srv := &http.Server{Handler: boardHandler(), ReadHeaderTimeout: 10 * time.Second}
		go srv.Serve(ln)
		defer srv.Close()
		port = ln.Addr().(*net.TCPAddr).Port
	}
	writeJSON(daemonFile(), daemonInfo{Pid: os.Getpid(), Version: Version, Exe: selfPath(), Port: port, Started: time.Now()})
	e.say("%s DAEMON %s pid %d board http://127.0.0.1:%d/", time.Now().Format(time.RFC3339), Version, os.Getpid(), port)
	go summarizeLoop(e, stop)
	go usageLoop(stop)
	go topLoop(stop)
	go quotaLoop(stop)
	sups := map[string]*daemonSup{}
	stopped := false
	for {
		if quitting.Load() {
			e.say("%s DAEMON %s pid %d exits for a restart", time.Now().Format(time.RFC3339), Version, os.Getpid())
			return 0
		}
		select {
		case <-stop:
			stopped = true
		default:
		}
		for dir := range registeredRepos() {
			if sups[dir] == nil && !stopped {
				if r, err := openRepoQuiet(dir); err == nil {
					if f, on := r.conductFlag(); on {
						if l, ok := tryLock(r.p("conduct.lock")); ok {
							if s, err := newSupervisor(r, e, f.Lanes); err == nil {
								sups[dir] = &daemonSup{s: s, lock: l}
							} else {
								l.Close()
							}
						}
					}
				}
			}
		}
		for dir, d := range sups {
			d.s.r.freshConfig()
			f, on := d.s.r.conductFlag()
			if on {
				d.s.lanes = f.Lanes
			}
			on = on && !stopped
			d.s.tick(!on)
			if !on && len(d.s.agents) == 0 {
				os.Remove(d.s.r.p("conduct.json"))
				d.lock.Close()
				delete(sups, dir)
			}
		}
		if stopped && len(sups) == 0 {
			return 0
		}
		time.Sleep(time.Second)
	}
}

type daemonSup struct {
	s    *supervisor
	lock *os.File
}

// openRepoQuiet opens a registered repository, or fails if it has gone.
func openRepoQuiet(dir string) (*Repo, error) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return nil, err
	}
	return openRepo(dir)
}
