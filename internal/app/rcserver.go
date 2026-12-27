package app

// Remote Control: the one `claude remote-control` process of this machine. The daemon calls tick every second; what
// is true of the server is in rcState, so the next daemon carries on from there. It must never run twice in one
// folder: two servers would both serve the same sessions.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// rcOldest is the first Claude Code whose remote-control takes --settings.
var rcOldest = [3]int{2, 1, 321}

const (
	rcNoClaude    = "the claude command is not on this machine's PATH"
	rcNoClaudeFix = "install Claude Code, then swairm rc on"
	rcAskFix      = "swairm rc on" // of Claude Code's two first questions alone: rcAsks knows them by it
)

// rcTooOld is why a version of Claude Code cannot run the server; "" when it can, or when it is not known.
func rcTooOld(version string) string {
	if v, ok := parseVersion(version); !ok || slices.Compare(v[:], rcOldest[:]) >= 0 {
		return ""
	}
	return fmt.Sprintf("Claude Code %s is too old for this: it takes %d.%d.%d or later", version, rcOldest[0], rcOldest[1], rcOldest[2])
}

// rcServer keeps the server as the machine's settings want it. tick is called from one goroutine.
type rcServer struct {
	settings func() (string, error) // writes what a session loads and returns its --settings file
	stale    func(used string) bool // the settings would now differ from the file the server was started with
	tell     func(rcState)          // the owner: the server needs them, or is on again after that. It must not block

	command    string // Claude Code
	caffeinate string // keeps the machine awake beside the server; "" where there is none
	on, awake  func() bool
	now        func() time.Time
	login      func() string // the login Claude Code works under now; "" with none, or when it cannot be read

	startFor time.Duration // on after this long, when the log shows no address
	grace    time.Duration // from the interrupt to stopPid, and between one stopPid and the next
	quiet    time.Duration // no session heard from for this long: it may be restarted
	busyFor  time.Duration // a session that says it is busy and was not heard from for this long has ended
	look     time.Duration // how often it is asked whether a restart is due
	relook   time.Duration // how often the login is looked up
	steady   time.Duration // a server that ran this long starts the count of tries again
	wait     time.Duration // the second wait; it doubles from there
	waitMost time.Duration // the longest wait, and the one between tries when the owner is needed

	run      rcState     // the server as this process started or adopted it; Pid 0: none
	stopping time.Time   // when it was last told to stop
	looked   time.Time   // when it was last asked whether a restart is due
	logSize  int64       // of the log when it was last searched for the address
	awakeFor int         // the server caffeinate was seen to
	version  chan string // `claude --version` is running

	seen, seenBefore string    // the login at the last look and at the one before
	seenAt           time.Time // the last look
}

// rcUnseen stands for a login that was not looked up yet: no login is it.
const rcUnseen = "?"

func newRCServer(settings func() (string, error), stale func(string) bool, tell func(rcState)) *rcServer {
	s := &rcServer{
		settings: settings, stale: stale, tell: tell,
		command:  "claude",
		on:       func() bool { return *machineConfig().RC },
		awake:    func() bool { return *machineConfig().RCAwake },
		now:      time.Now,
		login:    claudeIdentity,
		startFor: 20 * time.Second, grace: 10 * time.Second, quiet: 5 * time.Minute, busyFor: 30 * time.Minute,
		look: 30 * time.Second, relook: 10 * time.Second,
		steady: 10 * time.Minute, wait: time.Minute, waitMost: 15 * time.Minute,
		seen: rcUnseen,
	}
	if runtime.GOOS == "darwin" {
		s.caffeinate = "caffeinate"
	}
	return s
}

// rcRetry has the daemon try again at once a server that waits or needs the owner. Any process may call it.
func rcRetry() error {
	return updateRC(func(st *rcState) {
		if st.Pid == 0 && (st.Phase == rcWaiting || st.Phase == rcNeedsYou) {
			st.Phase, st.Why, st.Fix, st.Retry = rcStarting, "", "", time.Time{}
		}
	})
}

func rcLog() string { return filepath.Join(rcPrivate(), "server.log") }

// tick makes one step towards what the settings want and returns: it waits for nothing.
func (s *rcServer) tick() {
	st := readRC()
	if st.Pid != s.run.Pid && alive(s.run.Pid) {
		// The record was lost while the server runs: without it a second one would be started.
		if updateRC(func(r *rcState) { *r = s.run }) != nil {
			return
		}
		st = s.run
	}
	if st.Pid != 0 && alive(st.Pid) {
		if s.run.Pid != st.Pid {
			cmd, err := commandLine(st.Pid)
			if err != nil {
				return // it cannot be told whose it is: neither started nor signalled until it can
			}
			// Its settings file as well: an agent whose task speaks of remote-control has the word in its command too.
			if !strings.Contains(cmd, "remote-control") || !strings.Contains(cmd, st.Settings) {
				s.gone() // the pid is another process's now
				return
			}
		}
		s.run = st
		if !s.stopping.IsZero() || !s.on() || s.moved(&st) || s.outdated(st) {
			s.stop(st.Pid)
			return
		}
		s.watch(st)
		return
	}
	stopped := !s.stopping.IsZero()
	s.run, s.stopping = rcState{}, time.Time{}
	switch {
	case !s.on():
		s.version = nil
		if st != (rcState{Phase: rcOff}) {
			_ = updateRC(func(r *rcState) { *r = rcState{Phase: rcOff} })
		}
	case st.Pid != 0 && stopped:
		s.gone()
	case st.Pid != 0:
		s.ended(st)
	case (st.Phase == rcWaiting || st.Phase == rcNeedsYou) && s.now().Before(st.Retry):
		s.relogged(st)
	default:
		s.start(st)
	}
}

// logged is the login Claude Code works under, looked up every relook. It is known once two looks in a row found
// the same: a login that is being changed is not acted on half way.
func (s *rcServer) logged() (login string, known bool) {
	if now := s.now(); s.seenAt.IsZero() || now.Sub(s.seenAt) >= s.relook {
		s.seenBefore, s.seen, s.seenAt = s.seen, s.login(), now
	}
	return s.seen, s.seen == s.seenBefore
}

// moved is whether Claude Code works under another login than the one the running server was started under. That
// server is restarted at once, whoever uses it: it is in the other login's claude.ai, and Claude Code has paused
// its sessions. With nobody signed in it is left alone. One whose login is not known, as one an older swairm
// started, takes the login that is there.
func (s *rcServer) moved(st *rcState) bool {
	login, known := s.logged()
	if !known || login == "" || login == st.Account {
		return false
	}
	if st.Account != "" {
		return true
	}
	if updateRC(func(r *rcState) { r.Account = login }) == nil {
		st.Account, s.run.Account = login, login
	}
	return false
}

// relogged has a server that waits or needs the owner tried at once when Claude Code works under another login
// than at its last start: what was in its way may have gone with that login. That nobody is signed in is only
// noted, so that the same login, signed in again, is another one too.
func (s *rcServer) relogged(st rcState) {
	login, known := s.logged()
	if !known || login == st.Account {
		return
	}
	_ = updateRC(func(r *rcState) {
		if r.Account = login; login != "" {
			r.Phase, r.Why, r.Fix, r.Retry = rcStarting, "", "", time.Time{}
		}
	})
}

// gone forgets a server that no longer runs and that nothing went wrong with: the next tick starts another.
func (s *rcServer) gone() {
	_ = updateRC(func(r *rcState) { r.Pid, r.Awake, r.Link, r.Phase = 0, 0, "", rcStarting })
}

// start starts the server, once `claude --version` has answered. It is always a plain start: that brings back the
// sessions of a server stopped less than about four hours ago, which --continue and --session-id do not.
func (s *rcServer) start(st rcState) {
	exe, err := exec.LookPath(s.command)
	if err != nil {
		s.needsYou(rcNoClaude, rcNoClaudeFix)
		return
	}
	if s.version == nil {
		if st.Phase != rcStarting &&
			updateRC(func(r *rcState) { r.Phase, r.Why, r.Fix, r.Retry = rcStarting, "", "", time.Time{} }) != nil {
			return // a server whose pid cannot be written down is not started
		}
		s.version = make(chan string, 1)
		go func(out chan string) { out <- claudeVersion(exe) }(s.version)
		return
	}
	var version string
	select {
	case version = <-s.version:
		s.version = nil
	default:
		return
	}
	if why := rcTooOld(version); why != "" {
		s.needsYou(why, "claude update")
		return
	}
	file, err := s.settings()
	if err != nil {
		s.waits(st, "its settings could not be written: "+oneLine(err.Error(), 160))
		return
	}
	_ = os.Rename(rcLog(), rcLog()+".1")
	log, err := os.OpenFile(rcLog(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		s.waits(st, "its log could not be written: "+oneLine(err.Error(), 160))
		return
	}
	defer log.Close() // the server has its own copy
	c := rcCommand(exe, file)
	c.Stdout, c.Stderr = log, log // no Stdin: /dev/null
	detach(c)
	if err := c.Start(); err != nil {
		s.waits(st, "it could not be started: "+oneLine(err.Error(), 160))
		return
	}
	go c.Wait()
	s.run = rcState{Pid: c.Process.Pid, Started: s.now().Round(0), Version: version, Swairm: Version, Settings: file,
		Account: s.login(), Name: rcName(), Phase: rcStarting, Told: st.Told, Tries: st.Tries}
	s.logSize, s.looked = 0, time.Time{}
	_ = updateRC(func(r *rcState) { *r = s.run }) // if it fails, the next tick writes it again
}

// rcCommand is the server's command, with the settings in file.
func rcCommand(exe, file string) *exec.Cmd {
	c := exec.Command(exe, "remote-control", "--name", rcName(), "--spawn", "same-dir",
		"--permission-mode", "default", "--settings", file, "--no-chrome")
	c.Dir, c.Env = rcHome(), rcEnv(daemonEnv())
	return c
}

// rcEnv is env as the server's: with any of these three Remote Control refuses to start.
func rcEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "NO_COLOR":
		default:
			out = append(out, kv)
		}
	}
	return append(out, "NO_COLOR=1")
}

// watch looks after a running server: its address, its phase, and what keeps the machine awake.
func (s *rcServer) watch(st rcState) {
	long := s.now().Sub(st.Started) >= s.startFor
	link := st.Link
	if info, err := os.Stat(rcLog()); link == "" && err == nil && (info.Size() != s.logSize || long && st.Phase != rcOn) {
		link = rcAddress(readPart(rcLog(), 0, 1<<18), long)
		s.logSize = info.Size()
	}
	if link != st.Link || st.Phase != rcOn && long {
		again := st.Told != ""
		st.Link, st.Phase, st.Why, st.Fix, st.Retry, st.Told = link, rcOn, "", "", time.Time{}, ""
		if updateRC(func(r *rcState) { *r = st }) != nil {
			return
		}
		s.run = st
		if again {
			s.tell(st)
		}
	}
	s.keepAwake(st)
}

// keepAwake runs one caffeinate beside the server while rc_awake is on. It ends with the server (-w), holds only on
// mains power (-s), and does not keep a closed laptop awake: nothing does.
func (s *rcServer) keepAwake(st rcState) {
	want := s.caffeinate != "" && s.awake()
	if !want {
		s.awakeFor = 0
	}
	if want && s.awakeFor == st.Pid || !want && st.Awake == 0 {
		return
	}
	pid, ours := 0, false
	if alive(st.Awake) {
		cmd, err := commandLine(st.Awake)
		if err != nil {
			return
		}
		ours = strings.HasSuffix(strings.TrimSpace(cmd), fmt.Sprintf("-w %d", st.Pid))
	}
	if want {
		s.awakeFor = st.Pid // once, whatever comes of it: one that fails is not started every second
		if ours {
			return
		}
		c := exec.Command(s.caffeinate, "-s", "-w", strconv.Itoa(st.Pid))
		detach(c)
		if c.Start() == nil {
			pid = c.Process.Pid
			go c.Wait()
		}
	} else if ours {
		stopPid(st.Awake)
	}
	if updateRC(func(r *rcState) { r.Awake = pid }) == nil {
		s.run.Awake = pid
	}
}

// outdated is whether the server is to be restarted now: it was started with other settings or by another swairm,
// and nobody is using it. One that has just started counts as in use: its sessions have not been heard from yet.
// A session that ended in the middle of a turn never said it was idle, so one that says it is busy counts for
// busyFor after its last word: that is a bound, not something known of it.
func (s *rcServer) outdated(st rcState) bool {
	now := s.now()
	if st.Phase != rcOn || now.Sub(st.Started) < s.quiet || now.Sub(s.looked) < s.look {
		return false
	}
	s.looked = now
	for _, x := range rcSessions() {
		if x.Busy && now.Sub(x.At) < s.busyFor || now.Sub(x.At) < s.quiet {
			return false
		}
	}
	return st.Swairm != Version || s.stale(st.Settings)
}

// stop interrupts the server alone, as Ctrl+C does: that is what keeps its sessions for the next start. One that
// does not end is stopped with all it started.
func (s *rcServer) stop(pid int) {
	now := s.now()
	switch {
	case s.stopping.IsZero():
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Signal(os.Interrupt)
		}
	case now.Sub(s.stopping) >= s.grace:
		stopPid(pid)
	default:
		return
	}
	s.stopping = now
}

// ended sorts why the server ended by itself.
func (s *rcServer) ended(st rcState) {
	if s.now().Sub(st.Started) >= s.steady {
		st.Tries = 0
	}
	var size int64
	if info, err := os.Stat(rcLog()); err == nil {
		size = info.Size()
	}
	if why, fix := rcReason(readPart(rcLog(), size-1<<13, 1<<13)); why != "" {
		s.needsYou(why, fix)
		return
	}
	s.waits(st, "the server ended by itself, as it does without a network; its log is "+rcLog())
}

// waits has the server tried again: at once the first time, then after wait, doubling to waitMost.
func (s *rcServer) waits(st rcState, why string) {
	var d time.Duration
	if st.Tries > 0 {
		d = s.wait
		for i := 1; i < st.Tries && d < s.waitMost; i++ {
			d *= 2
		}
		d = min(d, s.waitMost)
	}
	_ = updateRC(func(r *rcState) {
		r.Pid, r.Awake, r.Link, r.Phase, r.Why, r.Fix = 0, 0, "", rcWaiting, why, ""
		r.Tries, r.Retry = st.Tries+1, s.now().Add(d).Round(0)
	})
}

// needsYou records what only the owner can put right, and tells them once for each reason.
func (s *rcServer) needsYou(why, fix string) {
	var st rcState
	isNew := false
	err := updateRC(func(r *rcState) {
		isNew = r.Told != why
		r.Pid, r.Awake, r.Link, r.Phase, r.Why, r.Fix, r.Told = 0, 0, "", rcNeedsYou, why, fix, why
		r.Tries, r.Retry = 0, s.now().Add(s.waitMost).Round(0)
		st = *r
	})
	if err == nil && isNew {
		s.tell(st)
	}
}

// rcReasons sorts the end of the server's log into what the owner has to do; the first that fits counts. In why and
// fix, VAR is the variable the text names: nothing else of the log is shown, as it can hold an address or a token.
var rcReasons = []struct {
	any      []string // one of these, in lower case
	and      string   // and this
	variable bool     // and the name of a variable
	why, fix string
}{
	{any: []string{"not trusted", "got no answer"},
		why: "Claude Code asks two questions before its first start, which only you can answer, in a terminal", fix: rcAskFix},
	{any: []string{"organization's policy"}, and: "disableremotecontrol",
		why: "disableRemoteControl in Claude Code's settings turns Remote Control off", fix: "take disableRemoteControl out of Claude Code's settings (managed settings: ask who manages them)"},
	{any: []string{"disabled by your organization's policy", "turned off by your organization's policy"},
		why: "your organisation's policy turns Remote Control off", fix: "an owner of the organisation turns it on at claude.ai/admin-settings/claude-code"},
	{any: []string{"isn't enabled for this account"},
		why: "Remote Control is not enabled for the account Claude Code is signed in to", fix: "claude auth logout, then claude auth login"},
	{any: []string{"subscription auth", "api.anthropic.com"}, variable: true,
		why: "VAR is set, and with it Claude Code does not use your claude.ai plan", fix: "take VAR out of your environment and of env in Claude Code's settings"},
	{any: []string{"feature-flag"}, variable: true,
		why: "VAR is set, and with it Claude Code cannot check whether you may use Remote Control", fix: "take VAR out of your environment and of env in Claude Code's settings"},
	{any: []string{"must be logged in", "requires a claude.ai subscription", "requires claude.ai subscription", "login expired",
		"login was rejected", "signed out", "run /login", "full-scope login token", "`claude auth login`"},
		why: "Claude Code is not signed in with a claude.ai account that has a plan", fix: "claude auth login"},
	{any: []string{"unknown option", "unknown argument"},
		why: "this Claude Code is too old: it does not know an option Remote Control is started with", fix: "claude update"},
}

// rcVariable is a variable of Claude Code's; an error code in the same text (UND_ERR_SOCKET) is not one.
var rcVariable = regexp.MustCompile(`\b(ANTHROPIC|CLAUDE|DISABLE|DO_NOT)_[A-Z0-9_]+`)

// rcReason is why the server ended and what puts it right, from the last lines of its log; "" when only time does.
func rcReason(log string) (why, fix string) {
	lines := strings.Split(strings.TrimSpace(rcText(log)), "\n")
	log = strings.ReplaceAll(strings.Join(lines[max(0, len(lines)-20):], "\n"), "’", "'")
	low, name := strings.ToLower(log), rcVariable.FindString(log)
	for _, r := range rcReasons {
		if strings.Contains(low, r.and) && (!r.variable || name != "") &&
			slices.ContainsFunc(r.any, func(t string) bool { return strings.Contains(low, t) }) {
			return strings.ReplaceAll(r.why, "VAR", name), strings.ReplaceAll(r.fix, "VAR", name)
		}
	}
	return "", ""
}

var (
	rcHyperlink = regexp.MustCompile(`\x1b\]8;[^;\x07\x1b]*;([^\x07\x1b]*)(\x07|\x1b\\)`)
	rcEscape    = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[@-_]`)
	rcCodeURL   = regexp.MustCompile(`(https://claude\.ai/code[^\s"'<>()\[\]]*)\s`)
)

// rcText is the log without its escape sequences; the address of a hyperlink stays, as a word.
func rcText(log string) string {
	log = rcHyperlink.ReplaceAllString(log, " $1 ")
	return strings.ReplaceAll(rcEscape.ReplaceAllString(log, ""), "\r", "\n")
}

// rcAddress is the claude.ai address the log shows. One at its very end may be half written: it counts only once
// the log is whole.
func rcAddress(log string, whole bool) string {
	log = rcText(log)
	if whole {
		log += "\n"
	}
	m := rcCodeURL.FindStringSubmatch(log)
	if m == nil {
		return ""
	}
	return strings.TrimRight(m[1], ".,;:")
}

// readPart is up to n bytes of a file from an offset (from its start when that is negative); "" when it cannot be read.
func readPart(path string, from int64, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.NewSectionReader(f, max(0, from), n))
	return string(b)
}

// commandLine is a process's command and arguments; "" when there is no such process, an error when it cannot be told.
func commandLine(pid int) (string, error) {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if os.IsNotExist(err) {
			return "", nil
		}
		return string(bytes.ReplaceAll(b, []byte{0}, []byte{' '})), err
	}
	b, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil && alive(pid) {
		return "", err
	}
	return string(b), nil
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// claudeVersion asks Claude Code for its version; "" when it does not say.
func claudeVersion(exe string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, exe, "--version")
	c.Dir, c.Env, c.WaitDelay = rcHome(), rcEnv(daemonEnv()), time.Second
	b, _ := c.Output()
	return versionRe.FindString(string(b))
}

func parseVersion(s string) (v [3]int, ok bool) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}
