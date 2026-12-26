package app

// Remote Control: telling the owner's phone. A session can push to it, but is idle until something wakes it. Claude
// Code wakes an idle session when a background hook of its (asyncRewake) exits with code 2, and shows it the hook's
// stderr. So what waits for the owner is queued as small files (rcTell), and each session runs one hook that watches
// them (swairm _rc wake). The other hooks keep the session's record.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	rcMaxEvents = 100
	rcMaxLines  = 10
	rcTextMax   = 600                 // characters of a text; Claude Code cuts a hook's output at about 10,000
	rcDefMax    = 200                 // characters of a question's default
	rcWakeEvery = 2 * time.Second     // how often the watcher looks
	rcWakeFor   = 19 * 24 * time.Hour // its hook's timeout is 20 days: it ends by itself before that
)

const rcWakeHead = "SWAIRM for the owner: show these, push one line to their phone, then end your turn."

// rcEvent is rcPrivate()/events/<number>.json: something the owner has not dealt with yet.
type rcEvent struct {
	Project string    `json:"project"`
	Kind    string    `json:"kind"`        // question, message or alert
	N       int       `json:"n,omitempty"` // the question's number, 0 for none
	Who     string    `json:"who,omitempty"`
	Text    string    `json:"text"`
	At      time.Time `json:"at"`
}

func rcEventDir() string {
	d := filepath.Join(rcPrivate(), "events")
	_ = os.Mkdir(d, 0o700)
	return d
}

func rcEventLock() string { return filepath.Join(rcPrivate(), "events.lock") }

// rcTell queues ev for the owner's session. A question has one event: a later alert about it changes that one, which
// keeps its time and place, so an alert never puts the question off.
func rcTell(ev rcEvent) {
	if m := machineConfig(); !*m.RC || m.RCAfter < 0 {
		return
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	dir := rcEventDir()
	_ = withLock(rcEventLock(), func() error {
		files, last := listJSON(dir), 0
		for _, f := range files {
			last, _ = strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json"))
			var old rcEvent
			if ev.N > 0 && readJSON(f, &old) == nil && old.N == ev.N && old.Project == ev.Project {
				ev.At = old.At
				return writeJSON(f, ev)
			}
		}
		for len(files) >= rcMaxEvents {
			_ = os.Remove(files[0])
			files = files[1:]
		}
		return writeJSON(filepath.Join(dir, fmt.Sprintf("%08d.json", last+1)), ev)
	})
}

// rcWithdraw takes back the event of project's question n, which was answered.
func rcWithdraw(project string, n int) {
	if !*machineConfig().RC { // nothing is told while it is off, and the watcher drops an answered one later
		return
	}
	dir := rcEventDir()
	_ = withLock(rcEventLock(), func() error {
		for _, f := range listJSON(dir) {
			var ev rcEvent
			if readJSON(f, &ev) == nil && ev.N == n && ev.Project == project {
				_ = os.Remove(f)
			}
		}
		return nil
	})
}

// rcQuestionsWaiting is how many open questions are queued for a session to be told of.
func rcQuestionsWaiting() (n int) {
	_ = withLock(rcEventLock(), func() error {
		for _, f := range listJSON(rcEventDir()) {
			var ev rcEvent
			if readJSON(f, &ev) != nil || ev.N == 0 {
				continue
			}
			if _, state := rcLine(ev); state != rcDrop {
				n++
			}
		}
		return nil
	})
	return n
}

// cmdRCHook is swairm _rc <what>, run by a session's hooks. It prints nothing and exits 0 whatever happens, but for
// the watcher's 2: Claude Code takes a 2 from any other hook as a refusal of the owner's prompt, and a Go program
// that panics exits with 2.
func cmdRCHook(e *Env, args []string) (code int) {
	defer func() {
		if recover() != nil {
			code = 0
		}
	}()
	if len(args) != 1 {
		return 0
	}
	var in struct {
		ID     string `json:"session_id"`
		Source string `json:"source"` // of a SessionStart: startup, resume, clear or compact
	}
	b, _ := io.ReadAll(io.LimitReader(e.in(), 16<<20))
	if json.Unmarshal(b, &in) != nil || !rcSessionID.MatchString(in.ID) {
		return 0
	}
	switch args[0] {
	case "start":
		rcHeard(in.ID, func(s *rcSession) { s.Busy = s.Busy && in.Source == "compact" }) // compacted in mid-turn
	case "busy":
		rcHeard(in.ID, func(s *rcSession) { s.Busy = true })
	case "idle":
		rcHeard(in.ID, func(s *rcSession) { s.Busy = false })
	case "end":
		rcForget(in.ID)
	case "wake":
		return newRCWatch(in.ID).run()
	}
	return 0
}

// rcHeard records that a session was heard from, and its claude.ai id while it is connected.
func rcHeard(id string, fn func(*rcSession)) {
	_ = updateRCSession(id, func(s *rcSession) {
		s.At = time.Now()
		if b := os.Getenv("CLAUDE_CODE_BRIDGE_SESSION_ID"); rcSessionID.MatchString(b) {
			s.Bridge = b
		}
		fn(s)
	})
}

// rcForget drops the record of a session that ended, which also ends its watcher. The watcher's lock goes too, so
// that the session's next one, when it is brought back at once, does not find it held.
func rcForget(id string) {
	f := filepath.Join(rcSessionDir(), id)
	_ = withLock(filepath.Join(rcPrivate(), "sessions.lock"), func() error {
		_ = os.Remove(f + ".lock")
		return os.Remove(f + ".json")
	})
}

// rcWatch is one session's watcher. The fields that are functions are what a test replaces.
type rcWatch struct {
	id     string
	parent func() int // the process of the session
	now    func() time.Time
	sleep  func(time.Duration)
	after  func() (minutes int, on bool)
	err    io.Writer
}

func newRCWatch(id string) *rcWatch {
	return &rcWatch{id: id, parent: os.Getppid, now: time.Now, sleep: time.Sleep, err: os.Stderr,
		after: func() (int, bool) { m := machineConfig(); return m.RCAfter, *m.RC }}
}

// run watches until something is due, and then says it and returns 2. Every session has a watcher, but only the one
// that holds the machine's lock speaks; the others wait for the lock, so one takes over when that session ends.
func (w *rcWatch) run() int {
	parent := w.parent()
	if _, on := w.after(); !on || parent <= 1 { // 1: the session ended before this began
		return 0
	}
	private, record := rcPrivate(), filepath.Join(rcSessionDir(), w.id+".json")
	mine, ok := tryLock(filepath.Join(rcSessionDir(), w.id+".lock"))
	if !ok {
		return 0
	}
	defer mine.Close()
	rcHeard(w.id, func(s *rcSession) { s.Watching = true })
	defer func() {
		if fileExists(record) { // a session that ended has none, and gets none back
			rcHeard(w.id, func(s *rcSession) { s.Watching = false })
		}
	}()
	var speaks *os.File
	defer func() {
		if speaks != nil {
			speaks.Close()
		}
	}()
	// Round(0): by the wall clock, since the other one stands still while the machine sleeps.
	for start := w.now().Round(0); ; w.sleep(rcWakeEvery) {
		after, on := w.after()
		if !on || w.parent() != parent || w.now().Round(0).Sub(start) >= rcWakeFor || !fileExists(record) {
			return 0
		}
		if speaks == nil {
			if speaks, ok = tryLock(filepath.Join(private, "wake.lock")); !ok {
				speaks = nil
				continue
			}
		}
		if after < 0 {
			continue
		}
		if said, err := w.say(time.Duration(after) * time.Minute); err != nil {
			return 0 // it could not take them off the queue: to wake the session would do so again after every turn
		} else if said {
			return 2
		}
	}
}

// say writes the events that have waited for after to stderr and removes them, and drops those that need no telling
// any more. It is whether it said anything.
func (w *rcWatch) say(after time.Duration) (said bool, err error) {
	dir := rcEventDir()
	if len(listJSON(dir)) == 0 {
		return false, nil
	}
	err = withLock(rcEventLock(), func() error {
		var lines, done []string
		checked := false
		for _, f := range listJSON(dir) {
			var ev rcEvent
			if readJSON(f, &ev) != nil {
				_ = os.Remove(f)
				continue
			}
			if w.now().Round(0).Sub(ev.At) < after {
				continue
			}
			// The session runs on the same plan: at its limit it could not answer, so everything waits.
			if !checked && w.now().Before(readLimit(claudeAccount()).Until) {
				return nil
			}
			checked = true
			switch line, state := rcLine(ev); state {
			case rcDrop:
				_ = os.Remove(f)
			case rcSay:
				lines, done = append(lines, line), append(done, f)
			}
		}
		if len(lines) == 0 {
			return nil
		}
		if n := len(lines) - rcMaxLines; n > 0 {
			lines = append(lines[:rcMaxLines], fmt.Sprintf("and %d more: status shows them", n))
		}
		// Said before they are removed: a watcher killed between the two has woken nobody, and the next says them.
		if _, err := fmt.Fprintln(w.err, rcWakeHead+"\n"+strings.Join(lines, "\n")); err != nil {
			return err
		}
		for _, f := range done {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		said = true
		return nil
	})
	return said && err == nil, err
}

// What to do with an event that is due.
const (
	rcSay  = iota
	rcDrop // its project is gone, or its question answered
	rcKeep // it could not be looked up now
)

// rcLine is the line that tells the owner of ev. A question's words and default are read from its project, where it
// must still be open.
func rcLine(ev rcEvent) (line string, state int) {
	if !rcProject(ev.Project) {
		return "", rcDrop
	}
	what, text := ev.Kind, rcClean(ev.Text, rcTextMax)
	if ev.N > 0 {
		r, _, err := repoByName(ev.Project)
		if err != nil {
			return "", rcKeep
		}
		var q Question
		if err := readJSON(r.questionFile(ev.N), &q); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", rcKeep
		} else if err != nil || q.Answer != "" {
			return "", rcDrop
		}
		what, text = fmt.Sprintf("Q%d", ev.N), q.Text
		if ev.Kind == "alert" && ev.Text != "" && ev.Text != q.Text { // why it comes up again
			text = ev.Text + ": " + q.Text
		}
		text = rcClean(text, rcTextMax)
		if q.Default != "" {
			text += " (default: " + rcClean(q.Default, rcDefMax) + ")"
		}
	}
	line = rcClean(ev.Project, rcDefMax) + " " + what
	if ev.Who != "" {
		line += " from " + rcClean(ev.Who, rcDefMax)
	}
	return line + ": " + text, rcSay
}

// rcProject is whether a project of this name is still on the machine.
func rcProject(name string) bool {
	for dir, n := range registeredRepos() {
		if n == name && fileExists(filepath.Join(dir, ".git")) {
			return true
		}
	}
	return false
}

// rcClean is s on one line without control characters, cut to n characters: agents write these texts, and none may
// look like a line of swairm's own.
func rcClean(s string, n int) string {
	s = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && !unicode.IsSpace(c) {
			return -1
		}
		return c
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}
