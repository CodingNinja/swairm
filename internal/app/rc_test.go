package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const rcTestLink = "https://claude.ai/code/session_1"

// onPath makes f's scripts this machine's claude and caffeinate, signed in to claude.ai.
func (f *rcFake) onPath() {
	f.t.Setenv("PATH", f.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.t.Setenv("SWAIRM_AGENT", "")
	f.auth("claude.ai")
	old := rcEvery
	rcEvery = 20 * time.Millisecond
	f.t.Cleanup(func() { rcEvery = old })
}

// auth is what `claude auth status` says, with what swairm must never show.
func (f *rcFake) auth(method string) {
	f.write("auth", `{"loggedIn": true, "authMethod": "`+method+`", "email": "me@private.example", "orgName": "Private Org"}`)
}

// daemon runs a daemon until the returned function is called.
func (f *rcFake) daemon() (stop func()) {
	ch, done := make(chan struct{}), make(chan int)
	var log bytes.Buffer
	var mu sync.Mutex
	os.Remove(daemonFile())
	go func() { done <- runDaemon(&Env{Out: &lockedWriter{w: &log, mu: &mu}}, 0, ch) }()
	stop = sync.OnceFunc(func() { close(ch); <-done })
	f.t.Cleanup(stop)
	waitUntil(f.t, "a daemon", func() bool {
		var d daemonInfo
		return readJSON(daemonFile(), &d) == nil && d.Pid == os.Getpid()
	})
	return stop
}

// loop runs the daemon's Remote Control part alone.
func (f *rcFake) loop() (stop func()) {
	ch, done := make(chan struct{}), make(chan struct{})
	go func() { rcLoop(ch); close(done) }()
	stop = sync.OnceFunc(func() { close(ch); <-done })
	f.t.Cleanup(stop)
	return stop
}

func TestRCCommand(t *testing.T) {
	f := newRCFake(t)
	f.onPath()
	d := t.TempDir() // no repository
	rc := func(wantCode int, want string, args ...string) string {
		t.Helper()
		out, code := sw(t, d, "", append([]string{"rc"}, args...)...)
		if code != wantCode || !strings.HasPrefix(out, want) {
			t.Fatalf("rc %v: exit %d, want %d and %q:\n%s", args, code, wantCode, want, out)
		}
		if low := strings.ToLower(out); strings.Contains(low, "private") || strings.Contains(out, "@") {
			t.Fatalf("rc %v shows what is private:\n%s", args, out)
		}
		return out
	}

	// Each phase's line.
	rc(0, "OFF swairm rc on lets you control swairm from claude.ai or the Claude app\n")
	rc(2, "usage: swairm rc [on|off]", "maybe")
	if out, code := sw(t, d, "", "config", "rc=true"); code != 0 {
		t.Fatal(out)
	}
	state := func(st rcState) { t.Helper(); updateRC(func(r *rcState) { *r = st }) }
	at := time.Date(2026, 3, 4, 15, 4, 0, 0, time.Local)
	rc(0, "STARTING ")
	state(rcState{Phase: rcWaiting, Why: "no network", Retry: at})
	rc(0, "WAITING no network, tries again at 15:04\n")
	state(rcState{Phase: rcNeedsYou, Why: "it is too old", Fix: "claude update"})
	rc(0, "NEEDS YOU it is too old. Then: claude update\n")
	on := rcState{Phase: rcOn, Pid: os.Getpid(), Name: "swairm here", Link: rcTestLink, Started: at}
	state(on)
	line := `ON "swairm here" ` + rcTestLink + " (0 sessions, since Wed 4 Mar 15:04)\n"
	rc(0, line+rcHello+"\n")
	updateRCSession("one", func(s *rcSession) { s.At, s.Watching = time.Now(), true })
	if out := rc(0, strings.Replace(line, "0 sessions", "1 session", 1)); strings.Contains(out, rcHello) {
		t.Fatalf("it can tell the phone already:\n%s", out)
	}
	on.Pid = 0
	state(on) // it ended, and the daemon has not seen it yet
	rc(0, "STARTING ")
	state(rcState{Phase: rcOff})
	sw(t, d, "", "config", "rc=")

	// What on refuses; it then changes nothing.
	t.Setenv("SWAIRM_AGENT", "a1")
	rc(2, "REFUSED ", "on")
	t.Setenv("SWAIRM_AGENT", "")
	f.write("version", "2.1.320 (Claude Code)\n")
	rc(1, "NEEDS YOU Claude Code 2.1.320 is too old for this: it takes 2.1.321 or later. Then: claude update\n", "on")
	f.write("version", "2.1.321 (Claude Code)\n")
	for _, method := range []string{"api_key", ""} {
		f.auth(method)
		rc(1, "NEEDS YOU Claude Code is not signed in with a claude.ai account. Then: claude auth login\n", "on")
	}
	f.write("auth", "me@private.example is signed out")
	rc(1, "NEEDS YOU Claude Code is not signed in", "on")
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	if out, code := sw(t, d, "", "rc", "on"); code != 1 || out != "NEEDS YOU "+rcNoClaude+". Then: "+rcNoClaudeFix+"\n" {
		t.Fatalf("no claude: exit %d:\n%s", code, out)
	}
	t.Setenv("PATH", path)
	if *machineConfig().RC || f.starts() != 0 {
		t.Fatal("a refused on turned it on")
	}

	// Nobody has answered Claude Code's questions, and there is no terminal to answer them in.
	f.auth("claude.ai")
	f.ends("Error: Workspace not trusted. me@private.example")
	f.loop()
	rc(1, "NEEDS YOU run swairm rc on in a terminal, once: Claude Code asks you to confirm\n", "on")
	if f.starts() != 1 {
		t.Fatalf("%d servers were started, want the daemon's one", f.starts())
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if rcTerminal(&Env{In: null, Out: null}) {
		t.Fatal(os.DevNull + " is no terminal")
	}

	// On; what makes the phone buzz ends the first ON alone.
	rc(0, "OFF ", "off")
	waitUntil(t, "off", func() bool { return readRC().Phase == rcOff })
	f.serves(rcTestLink+"\n", "exit 0")
	if out := rc(0, `ON "`+rcName()+`" `+rcTestLink+" (0 sessions, since ", "on"); !strings.HasSuffix(out, "\n"+rcHello+"\n"+rcBuzz+"\n") {
		t.Fatalf("the first on:\n%s", out)
	}
	if out := rc(0, "ON ", "on"); strings.Contains(out, rcBuzz) {
		t.Fatalf("on again:\n%s", out)
	}
	pid := readRC().Pid
	t.Setenv("SWAIRM_AGENT", "a1")
	rc(2, "REFUSED ", "off")
	t.Setenv("SWAIRM_AGENT", "")
	rc(0, "OFF ", "off")
	waitUntil(t, "the server stopped", func() bool { return !alive(pid) && readRC().Phase == rcOff })
	rc(0, "OFF ")

	// The hooks print nothing.
	var out bytes.Buffer
	if code := Run(&Env{Out: &out, In: strings.NewReader(`{"session_id":"two"}`), Cwd: d}, []string{"_rc", "start"}); code != 0 || out.Len() != 0 {
		t.Fatalf("_rc start: exit %d, %q", code, out.String())
	}
	if !fileExists(filepath.Join(rcSessionDir(), "two.json")) {
		t.Fatal("_rc start kept no record")
	}
}

func TestRCDaemon(t *testing.T) {
	f := newRCFake(t)
	f.onPath()
	f.serves(rcTestLink+"\n", "exit 0")
	stop := f.daemon()
	time.Sleep(50 * time.Millisecond)
	if fileExists(filepath.Join(machineHome(), "rc-state")) {
		t.Fatal("a daemon made the folder before it was turned on")
	}
	d := t.TempDir()
	if out, code := sw(t, d, "", "rc", "on"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	st := readRC()
	if want, _ := rcSettingsNow(); st.Settings != want || !fileExists(want) || !fileExists(filepath.Join(rcHome(), ".mcp.json")) {
		t.Fatalf("its files: %+v", st)
	}

	// It outlives its daemon, and the next one takes it on.
	stop()
	if !alive(st.Pid) {
		t.Fatal("the daemon took its server along")
	}
	f.daemon()
	time.Sleep(10 * rcEvery)
	if got := readRC(); got.Pid != st.Pid || got.Phase != rcOn {
		t.Fatalf("not taken on: %+v", got)
	}
	if out, code := sw(t, d, "", "rc", "off"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	waitUntil(t, "the server stopped", func() bool { return !alive(st.Pid) && readRC() == rcState{Phase: rcOff} })
	if f.starts() != 1 {
		t.Fatalf("%d servers were started, want 1", f.starts())
	}
}

// The development binary runs a server only in a home of its own.
func TestRCDevelopmentBinary(t *testing.T) {
	t.Setenv("SWAIRM_SELF", filepath.Join(t.TempDir(), "swairm-dev"))
	if !rcServes() {
		t.Error("not in a home of its own")
	}
	t.Setenv("SWAIRM_HOME", "")
	if rcServes() {
		t.Error("beside the installed one")
	}
}

// While the owner answers Claude Code in their terminal the daemon starts none; the Ctrl+C that ends it leaves
// swairm running, which has the daemon start its own.
func TestRCFirstTimeInATerminal(t *testing.T) {
	if _, err := exec.LookPath("script"); err != nil {
		t.Skip("no script command to make a terminal with")
	}
	f := newRCFake(t)
	f.onPath()
	// It asks at a terminal and remembers the answer.
	f.write("says", `if [ ! -f "$D/trusted" ]; then
	if ! test -t 0; then echo "Workspace not trusted" >&2; exit 1; fi
	echo "Enable Remote Control? (y/n)"; read a; [ "$a" = y ] || exit 1; touch "$D/trusted"; echo serving here
fi
trap 'echo interrupted >> "$D/int"; exit 0' INT
echo `+rcTestLink+`
while :; do sleep 0.05; done
`)
	args := []string{"-q", "/dev/null", selfPath(), "rc", "on"}
	if runtime.GOOS != "darwin" {
		args = []string{"-qec", selfPath() + " rc on", "/dev/null"}
	}
	f.loop()
	c := exec.Command("script", args...)
	c.Dir = t.TempDir()
	in, _ := c.StdinPipe()
	var out bytes.Buffer
	var mu sync.Mutex
	c.Stdout, c.Stderr = &lockedWriter{w: &out, mu: &mu}, &lockedWriter{w: &out, mu: &mu}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	defer c.Process.Kill()
	said := func() string { mu.Lock(); defer mu.Unlock(); return out.String() }
	shows := func(s string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !strings.Contains(said(), s); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("never showed %q:\n%s", s, said())
			}
		}
	}
	shows("(y/n)")
	if !strings.Contains(said(), rcAskText) {
		t.Fatalf("it does not say what comes:\n%s", said())
	}
	io.WriteString(in, "y\n")
	shows("serving here")
	rcRetry()
	time.Sleep(10 * rcEvery)
	if f.starts() != 2 {
		t.Fatalf("%d servers were started, want the daemon's first and the terminal's", f.starts())
	}
	io.WriteString(in, "\x03")
	select {
	case err := <-ended:
		if err != nil {
			t.Fatalf("%v:\n%s", err, said())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("it did not end:\n%s", said())
	}
	shows(`ON "` + rcName() + `" ` + rcTestLink)
	shows(rcBuzz)
	if st := readRC(); st.Phase != rcOn || !alive(st.Pid) || f.starts() != 3 || !fileExists(filepath.Join(f.dir, "int")) {
		t.Fatalf("%d started, %+v:\n%s", f.starts(), st, said())
	}
}

func TestRCUninstall(t *testing.T) {
	f := newRCFake(t)
	f.onPath()
	home, private := filepath.Join(machineHome(), "rc"), filepath.Join(machineHome(), "rc-state")
	if err := rcUninstall(); err != nil || fileExists(home) || fileExists(private) {
		t.Fatalf("with nothing there: %v", err)
	}
	f.serves(rcTestLink+"\n", "exit 0")
	stop := f.loop()
	if out, code := sw(t, t.TempDir(), "", "rc", "on"); code != 0 {
		t.Fatal(out)
	}
	stop()
	pid := readRC().Pid
	if err := rcUninstall(); err != nil {
		t.Fatal(err)
	}
	if alive(pid) || *machineConfig().RC || fileExists(home) || fileExists(private) {
		t.Fatalf("left behind: server %v, setting %v", alive(pid), *machineConfig().RC)
	}
}

// rcByDefault makes this test's machine one whose home is its own: Remote Control is on there unless turned off.
func rcByDefault(t *testing.T) {
	old := rcDefault
	rcDefault = func() bool { return true }
	t.Cleanup(func() { rcDefault = old })
}

// On the machine's own home the daemon starts the server with no command; off stays off, and the default is on again.
func TestRCOnByDefault(t *testing.T) {
	if m := machineConfig(); *m.RC || rcChosen() {
		t.Fatalf("a home set with SWAIRM_HOME has it on: %+v", m)
	}
	f := newRCFake(t)
	f.onPath()
	rcByDefault(t)
	f.serves(rcTestLink+"\n", "exit 0")
	stop := f.loop()
	on := func() bool { st := readRC(); return st.Phase == rcOn && alive(st.Pid) }
	waitUntil(t, "the server, with no command", on)
	if m := machineConfig(); !*m.RC || rcChosen() {
		t.Fatalf("the default: %+v", m)
	}
	d, pid := t.TempDir(), readRC().Pid
	if out, code := sw(t, d, "", "rc", "off"); code != 0 {
		t.Fatal(out)
	}
	waitUntil(t, "the server stopped", func() bool { return !alive(pid) && readRC() == rcState{Phase: rcOff} })
	time.Sleep(10 * rcEvery)
	if m := machineConfig(); *m.RC || !rcChosen() || f.starts() != 1 {
		t.Fatalf("off did not stay off: %+v, %d starts", m, f.starts())
	}
	if out, code := sw(t, d, "", "config", "rc="); code != 0 {
		t.Fatal(out)
	}
	waitUntil(t, "the server, by default again", on)
	stop()
	if err := rcUninstall(); err != nil || *machineConfig().RC {
		t.Fatalf("uninstalled, it would start again: %v", err)
	}
}

// Where it is on only by default, the owner is told of Claude Code's two questions and of no other need.
func TestRCTellsByDefault(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	rcByDefault(t)
	asks := rcState{Phase: rcNeedsYou, Why: "it asks", Fix: rcAskFix}
	other := rcState{Phase: rcNeedsYou, Why: "it is signed out", Fix: "claude auth login"}
	if !rcTells(asks) || !rcTells(rcState{Phase: rcOn}) || rcTells(other) {
		t.Fatalf("by default: asks %v, on %v, signed out %v", rcTells(asks), rcTells(rcState{Phase: rcOn}), rcTells(other))
	}
	if out, code := sw(t, t.TempDir(), "", "config", "rc=true"); code != 0 {
		t.Fatal(out)
	}
	if !rcTells(other) {
		t.Fatal("the owner turned it on and is not told what it needs")
	}
}

func TestRCNote(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	has := func(args []string, flag, want string) {
		t.Helper()
		if i := slices.Index(args, flag); i < 0 || args[i+1] != want {
			t.Errorf("%s is not %q in %q", flag, want, args)
		}
	}
	needs := rcNote(rcState{Phase: rcNeedsYou, Why: "it is signed out", Fix: "claude auth login"})
	has(needs, "--message", "it is signed out. Then: claude auth login")
	has(needs, "--level", "timeSensitive")
	has(needs, "--on-click", fmt.Sprintf("open:http://127.0.0.1:%d/", boardPort()))
	// Claude Code's two questions: a click opens a terminal that asks them, where a file can.
	asks := rcNote(rcState{Phase: rcNeedsYou, Why: "it asks", Fix: rcAskFix})
	if file := filepath.Join(rcPrivate(), "answer.command"); runtime.GOOS == "darwin" {
		has(asks, "--on-click", "open:"+file)
		has(asks, "--message", rcAskNote)
		b, _ := os.ReadFile(file)
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o700 || !strings.HasSuffix(string(b), " rc on\n") {
			t.Errorf("the file a click opens: %v %q", err, b)
		}
	} else {
		has(asks, "--on-click", fmt.Sprintf("open:http://127.0.0.1:%d/", boardPort()))
		has(asks, "--message", "it asks. Then: "+rcAskFix)
	}
	on := rcState{Phase: rcOn, Link: rcTestLink}
	updateRC(func(r *rcState) { *r = on })
	again := rcNote(on)
	has(again, "--on-click", "open:"+rcTestLink)
	for _, n := range [][]string{needs, again} {
		has(n, "--id", "swairm-rc")
		has(n, "--thread", "swairm")
	}
}
