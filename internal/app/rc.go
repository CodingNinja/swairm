package app

// Remote Control: `swairm rc`, with which the owner turns it on and off and sees its link, and the daemon's loop
// that keeps the server as the settings say (rcserver.go).

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"
)

var (
	rcOnWait = 30 * time.Second // how long swairm rc on waits for the server
	rcEvery  = time.Second      // how often the daemon looks after it
)

const (
	rcHello   = "Open it once and say hello: until then it cannot tell your phone about questions"
	rcBuzz    = "To make your phone buzz: /config in any Claude Code session, turn on `Push when Claude decides`"
	rcAskText = "Claude Code asks you two things, once. Trust this folder: press the down arrow to `Yes, I trust this folder`, then Enter. Enable Remote Control: yes. When it shows the address, press Ctrl+C: the daemon keeps it running from then on."
)

// cmdRC is swairm rc [on|off].
func cmdRC(e *Env, args []string) int {
	switch {
	case len(args) == 0:
		if *machineConfig().RC {
			ensureDaemon()
		}
		e.say("%s", rcStatus(rcNow()))
		for _, m := range rcMachines() {
			e.say("%s", m.line())
		}
		return 0
	case len(args) == 1 && args[0] == "on":
		return rcTurnOn(e)
	case len(args) == 1 && args[0] == "off":
		if code := rcTurn(e, false); code != 0 {
			return code
		}
		ensureDaemon() // it stops the server. No wait for that: this may run in one of its sessions
		e.say("OFF the server stops within seconds; its sessions stay in the Claude app, offline. swairm rc on brings them back")
		return 0
	}
	return e.usage("rc [on|off]")
}

// rcTurn writes the setting; it says something only when it could not.
func rcTurn(e *Env, on bool) int {
	var out bytes.Buffer
	code := setConfig(&Env{Out: &out, Cwd: e.Cwd}, nil, []string{fmt.Sprintf("rc=%t", on)})
	if code != 0 {
		_, _ = e.Out.Write(out.Bytes())
	}
	return code
}

// rcNow is the server's record as it is true now: the daemon may not have seen the last change yet.
func rcNow() rcState {
	st := readRC()
	switch {
	case !*machineConfig().RC:
		return rcState{Phase: rcOff}
	case st.Phase == rcOff, st.Phase == rcOn && !alive(st.Pid):
		st.Phase = rcStarting
	}
	return st
}

// rcStatus says how the server is, and the next step.
func rcStatus(st rcState) string {
	switch st.Phase {
	case rcOff:
		return "OFF swairm rc on lets you control swairm from claude.ai or the Claude app"
	case rcWaiting:
		return fmt.Sprintf("WAITING %s, tries again at %s", st.Why, st.Retry.Local().Format("15:04"))
	case rcNeedsYou:
		return fmt.Sprintf("NEEDS YOU %s. Then: %s", st.Why, st.Fix)
	case rcOn:
	default:
		return "STARTING swairm rc shows its link in a few seconds"
	}
	sessions, watched, next := rcSessions(), false, "swairm rc off ends it"
	for _, s := range sessions {
		watched = watched || s.Watching
	}
	if !watched && machineConfig().RCAfter >= 0 {
		next = rcHello
		if q := rcQuestionsWaiting(); q == 1 {
			next += " (1 question waits)"
		} else if q > 1 {
			next += fmt.Sprintf(" (%d questions wait)", q)
		}
	}
	n := fmt.Sprintf("%d sessions", len(sessions))
	if len(sessions) == 1 {
		n = "1 session"
	}
	return fmt.Sprintf("ON %q %s (%s, since %s)\n%s", st.Name, rcLink(), n, st.Started.Local().Format("Mon 2 Jan 15:04"), next)
}

// rcAsks is whether the server waits for the two questions Claude Code asks a person, once.
func rcAsks(st rcState) bool { return st.Phase == rcNeedsYou && st.Fix == rcAskFix }

func rcTurnOn(e *Env) int {
	if os.Getenv("SWAIRM_AGENT") != "" {
		e.say("REFUSED Remote Control is the owner's to turn on")
		return 2
	}
	exe, why, fix := rcReady()
	if why != "" {
		e.say("NEEDS YOU %s. Then: %s", why, fix)
		return 1
	}
	first := !*machineConfig().RC
	if code := rcTurn(e, true); code != 0 {
		return code
	}
	ensureDaemon()
	st, err := rcAwait()
	if err == nil && st.Phase == rcNeedsYou && st.Why == rcNoClaude && os.Getenv("SWAIRM_NO_DAEMON") == "" {
		startDaemon(true) // it runs with an older PATH than this terminal, where claude was just found
		st, err = rcAwait()
	}
	if err == nil && rcAsks(st) {
		if !rcTerminal(e) {
			e.say("NEEDS YOU run swairm rc on in a terminal, once: Claude Code asks you to confirm")
			return 1
		}
		if err = rcAnswer(e, exe); err == nil {
			first = true
			st, err = rcAwait()
		}
	}
	if err != nil {
		return e.fail(err)
	}
	e.say("%s", rcStatus(st))
	if st.Phase == rcOn && first {
		e.say("%s", rcBuzz)
	}
	if st.Phase == rcNeedsYou {
		return 1
	}
	return 0
}

// rcReady finds Claude Code, or says why it cannot be used for this and what puts it right.
func rcReady() (exe, why, fix string) {
	exe, err := exec.LookPath("claude")
	if err != nil {
		return "", rcNoClaude, rcNoClaudeFix
	}
	if why := rcTooOld(claudeVersion(exe)); why != "" {
		return "", why, "claude update"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, exe, "auth", "status")
	c.Dir, c.Env, c.WaitDelay = rcHome(), rcEnv(daemonEnv()), time.Second
	b, _ := c.Output() // exit 1 when signed out
	var auth struct {
		Method string `json:"authMethod"` // the rest is private: never shown
	}
	if json.Unmarshal(b, &auth) != nil || auth.Method != "claude.ai" {
		return "", "Claude Code is not signed in with a claude.ai account", "claude auth login"
	}
	return exe, "", ""
}

// rcAwait asks the daemon to try at once, and waits until the server is on or needs the owner, or rcOnWait is over.
func rcAwait() (rcState, error) {
	if err := rcRetry(); err != nil {
		return rcState{}, err
	}
	for end := time.Now().Add(rcOnWait); ; time.Sleep(100 * time.Millisecond) {
		st := rcNow()
		if st.Phase == rcOn || st.Phase == rcNeedsYou || time.Now().After(end) {
			return st, nil
		}
	}
}

// rcTerminal is whether a person is at e's stdin and stdout. test asks the system: /dev/null is a character device
// as a terminal is.
func rcTerminal(e *Env) bool {
	in, ok1 := e.in().(*os.File)
	out, ok2 := e.Out.(*os.File)
	if !ok1 || !ok2 {
		return false
	}
	for _, fd := range []string{"0", "1"} {
		c := exec.Command("test", "-t", fd)
		c.Stdin, c.Stdout = in, out
		if c.Run() != nil {
			return false
		}
	}
	return true
}

// rcHold is the lock a server is started under, by the daemon or, for its first questions, in the owner's terminal.
func rcHold() (*os.File, bool) { return tryLock(filepath.Join(rcPrivate(), "start.lock")) }

// rcAnswer runs the server in the owner's terminal, so that Claude Code can ask them its two questions, until they
// press Ctrl+C. The daemon starts none meanwhile, and its own then brings the session back.
func rcAnswer(e *Env, exe string) error {
	hold, ok := rcHold()
	for end := time.Now().Add(5 * time.Second); !ok && time.Now().Before(end); hold, ok = rcHold() { // the daemon's step
		time.Sleep(20 * time.Millisecond)
	}
	if !ok {
		return fmt.Errorf("another swairm rc on is asking: answer there")
	}
	defer hold.Close()
	if alive(readRC().Pid) {
		return nil // the daemon's own runs by now
	}
	file, err := rcFiles()
	if err != nil {
		return err
	}
	// Notify, not Ignore: Claude Code would inherit that, and Ctrl+C is what ends it.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	e.say("%s", rcAskText)
	c := rcCommand(exe, file)
	c.Stdin, c.Stdout, c.Stderr = e.in(), e.Out, os.Stderr
	if err := c.Start(); err != nil {
		return err
	}
	_ = c.Wait() // how it ended does not matter: the daemon's own shows whether it was answered
	return nil
}

// rcServes is whether this binary's daemon may run the server: the development binary only in a home of its own, as
// two servers must not share the folder.
func rcServes() bool { return !devBuild() || os.Getenv("SWAIRM_HOME") != "" }

// rcLoop is the daemon's: it keeps the server as the settings say until the daemon exits, and leaves it running then.
// The setting is on unless the owner turned it off (rcDefault), so the daemon starts the server by itself.
func rcLoop(stop chan struct{}) {
	if !rcServes() {
		return
	}
	s := newRCServer(rcFiles, rcFilesStale, rcTellOwner)
	for !quitting.Load() {
		select {
		case <-stop:
			return
		default:
		}
		// A machine where it is off, and never was on, gets no folders.
		if s.run.Pid != 0 || *machineConfig().RC || fileExists(filepath.Join(machineHome(), "rc-state", "state.json")) {
			if hold, ok := rcHold(); ok {
				s.tick()
				hold.Close()
			}
		}
		time.Sleep(rcEvery)
	}
}

// rcNoteID is the machine's one notification about the server: a later one takes its place.
const rcNoteID = "swairm-rc"

// rcTells is whether the owner is told of st. Where it is on only by default, they are told of Claude Code's two
// questions and no other need: what else is in its way (no plan, a policy) is nothing they asked for, and swairm rc
// and the board say it.
func rcTells(st rcState) bool {
	return st.Phase != rcNeedsYou || rcAsks(st) || rcChosen()
}

// rcTellOwner tells the owner through Herald that the server needs them, or is on again after that.
func rcTellOwner(st rcState) {
	h := heraldPath()
	if h == "" || os.Getenv("SWAIRM_NO_NOTIFY") != "" || !rcTells(st) {
		return
	}
	c := exec.Command(h, rcNote(st)...)
	detach(c)
	if c.Start() == nil {
		go c.Wait()
	}
}

// rcNote is that notification's flags. A click opens the link, or the board while there is none, or a terminal that
// asks Claude Code's two questions.
func rcNote(st rcState) []string {
	n := heraldNote{Title: "Remote Control needs you", Subtitle: cmp.Or(st.Name, rcName()), Message: st.Why + ". Then: " + st.Fix,
		Thread: "swairm", Level: "timeSensitive", Relevance: .8, Open: fmt.Sprintf("http://127.0.0.1:%d/", boardPort())}
	if st.Phase == rcOn {
		n.Title, n.Message, n.Level, n.Open = "Remote Control is on", "Click to open it.", "active", rcLink()
	} else if f := rcAskFile(); f != "" && rcAsks(st) {
		n.Message, n.Open = rcAskNote, f
	}
	return append((&Repo{}).heraldArgs(n), "--id", rcNoteID)
}

const rcAskNote = "Claude Code asks two questions before its first start, once. Click to answer them in a terminal; swairm rc off if you never want it"

// rcAskFile is a file that runs swairm rc on in a terminal when it is opened, as macOS does with a .command file;
// "" where nothing opens one so.
func rcAskFile() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	f := filepath.Join(rcPrivate(), "answer.command")
	if rcWrite(f, []byte("#!/bin/sh\nexec "+shq(selfPath())+" rc on\n")) != nil || os.Chmod(f, 0o700) != nil {
		return ""
	}
	return f
}

// rcUninstall turns Remote Control off, stops its server and removes its two folders. The daemon has ended by now.
func rcUninstall() error {
	home, private := filepath.Join(machineHome(), "rc"), filepath.Join(machineHome(), "rc-state")
	if !rcServes() || !fileExists(home) && !fileExists(private) {
		return nil
	}
	if *machineConfig().RC { // else the next command's daemon would start it again
		var out bytes.Buffer
		if setConfig(&Env{Out: &out}, nil, []string{"rc=false"}) != 0 {
			return fmt.Errorf("%s", oneLine(out.String(), 160))
		}
	}
	s := newRCServer(rcFiles, rcFilesStale, func(rcState) {})
	s.on = func() bool { return false }
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if s.tick(); readRC().Pid == 0 {
			break
		}
		if time.Now().After(end) {
			return fmt.Errorf("its server (pid %d) does not stop: its folders stay", readRC().Pid)
		}
	}
	if err := os.RemoveAll(home); err != nil {
		return err
	}
	return os.RemoveAll(private)
}
