package app

// Remote Control: the paths and records every part of it shares. The daemon, hooks and commands all write them,
// so each change is made under a lock.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The phases of the Remote Control server.
const (
	rcOff      = "off"
	rcStarting = "starting"
	rcOn       = "on"
	rcWaiting  = "waiting"
	rcNeedsYou = "needs-you"
)

// rcState is rcPrivate()/state.json: the machine's one Remote Control server.
type rcState struct {
	Pid      int       `json:"pid,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Version  string    `json:"version,omitempty"`  // of Claude Code
	Settings string    `json:"settings,omitempty"` // the settings file it was started with (rcFiles)
	Name     string    `json:"name,omitempty"`
	Link     string    `json:"link,omitempty"`
	Phase    string    `json:"phase"`
	Why      string    `json:"why,omitempty"`     // one plain line
	Fix      string    `json:"fix,omitempty"`     // the one command that puts it right
	Retry    time.Time `json:"retry,omitzero"`    // when it is tried again
	Told     string    `json:"told,omitempty"`    // the reason the owner was last told
	Swairm   string    `json:"swairm,omitempty"`  // the swairm version that started it
	Account  string    `json:"account,omitempty"` // the login it was started under (claudeIdentity); "" when not known
	Awake    int       `json:"awake,omitempty"`   // the process that keeps the machine awake beside it
	Tries    int       `json:"tries,omitempty"`   // starts that ended early, in a row
}

// rcSession is rcPrivate()/sessions/<id>.json: one Claude Code session of the server.
type rcSession struct {
	ID       string    `json:"id"`               // Claude Code's session id
	Bridge   string    `json:"bridge,omitempty"` // the id in its claude.ai address
	At       time.Time `json:"at,omitzero"`      // last heard from
	Busy     bool      `json:"busy,omitempty"`
	Watching bool      `json:"watching,omitempty"`
}

// rcDefault is whether Remote Control is on where the owner has not said: on the machine's own home it is. A home
// set with SWAIRM_HOME is a scratch machine, and each would put a server of its own in the owner's Claude account.
var rcDefault = func() bool { return os.Getenv("SWAIRM_HOME") == "" }

// rcChosen is whether the owner said themselves whether Remote Control is on: the setting is in the machine's file.
func rcChosen() bool {
	var m struct {
		RC *bool `json:"rc"`
	}
	_ = readJSON(machineConfigFile(), &m)
	return m.RC != nil
}

// rcHome is the folder the server's sessions work in: nothing private goes in it (rcPrivate).
func rcHome() string { return rcDir("rc") }

// rcPrivate holds what a session must not read, and what holds its link.
func rcPrivate() string { return rcDir("rc-state") }

// rcDir is a folder of the machine home only its owner can open. A folder that cannot be made shows as the error of
// whatever is then written in it.
func rcDir(name string) string {
	d := filepath.Join(machineHome(), name)
	_ = os.MkdirAll(machineHome(), 0o755)
	_ = os.Mkdir(d, 0o700)
	_ = os.Chmod(d, 0o700)
	return d
}

// rcName is what the owner looks for in the Claude app's list.
func rcName() string { return "swairm " + machineName() }

// readRC is the server's record; off when there is none.
func readRC() rcState {
	var s rcState
	if readJSON(filepath.Join(rcPrivate(), "state.json"), &s) != nil || s.Phase == "" {
		s.Phase = rcOff
	}
	return s
}

// updateRC changes the server's record.
func updateRC(fn func(*rcState)) error {
	dir := rcPrivate()
	return withLock(filepath.Join(dir, "state.lock"), func() error {
		s := readRC()
		fn(&s)
		return writeJSON(filepath.Join(dir, "state.json"), s)
	})
}

var rcSessionID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func rcSessionDir() string {
	d := filepath.Join(rcPrivate(), "sessions")
	_ = os.Mkdir(d, 0o700)
	return d
}

// updateRCSession changes a session's record, making it when there is none. The id names a file: any other than
// letters, digits, - and _ is refused.
func updateRCSession(id string, fn func(*rcSession)) error {
	if !rcSessionID.MatchString(id) {
		return fmt.Errorf("bad session id %q", id)
	}
	dir := rcSessionDir()
	return withLock(filepath.Join(rcPrivate(), "sessions.lock"), func() error {
		f := filepath.Join(dir, id+".json")
		var s rcSession
		_ = readJSON(f, &s)
		fn(&s)
		s.ID = id
		return writeJSON(f, s)
	})
}

// rcSessions lists the sessions heard from since the running server started; none when no server runs.
func rcSessions() []rcSession {
	st := readRC()
	if !alive(st.Pid) {
		return nil
	}
	var out []rcSession
	for _, f := range listJSON(rcSessionDir()) {
		var s rcSession
		if readJSON(f, &s) != nil || s.At.Before(st.Started) {
			continue
		}
		if s.ID+".json" == filepath.Base(f) && rcSessionID.MatchString(s.ID) {
			out = append(out, s)
		}
	}
	return out
}

// rcLink is the address to open: the server's own, else the newest session's, else claude.ai's list.
func rcLink() string {
	if l := readRC().Link; l != "" {
		return l
	}
	var newest rcSession
	for _, s := range rcSessions() {
		if s.Bridge != "" && (newest.Bridge == "" || s.At.After(newest.At)) {
			newest = s
		}
	}
	return strings.TrimSuffix("https://claude.ai/code/"+newest.Bridge, "/")
}
