package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// rcFake is a machine with a stand-in for Claude Code: a script that notes how it was started and does what the
// file `says` tells it, a caffeinate that only sleeps, and a clock the test moves.
type rcFake struct {
	t     *testing.T
	dir   string
	clock time.Time
	on    bool
	awake bool
	stale bool
	login string // the login Claude Code works under; "" for none
	told  []rcState
}

func newRCFake(t *testing.T) *rcFake {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for claude is a shell script")
	}
	f := &rcFake{t: t, dir: t.TempDir(), clock: time.Now(), on: true}
	t.Setenv("SWAIRM_HOME", filepath.Join(f.dir, "home"))
	// As the daemon does. Tests started in the background of a shell ignore the interrupt, and so would the stand-in.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	t.Cleanup(func() { signal.Stop(sig) })
	f.script("claude", `if [ "$1" = --version ]; then cat "$D/version"; exit; fi
if [ "$1" = auth ]; then cat "$D/auth"; exit 1; fi
echo "$$" >> "$D/pids"
{ pwd -P; printf '%s\n' "$@"; } > "$D/args"
env > "$D/env"
. "$D/says"`)
	f.script("caffeinate", `echo "$$ $*" >> "$D/awake"; while :; do sleep 0.05; done`)
	f.write("version", "2.1.357 (Claude Code)\n")
	t.Cleanup(func() {
		for _, name := range []string{"pids", "awake"} {
			for _, l := range f.lines(name) {
				var pid int
				if fmt.Sscan(l, &pid); alive(pid) {
					stopPid(pid)
				}
			}
		}
	})
	return f
}

func (f *rcFake) script(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte("#!/bin/sh\nD='"+f.dir+"'\n"+body+"\n"), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *rcFake) write(name, s string) { f.t.Helper(); write(f.t, filepath.Join(f.dir, name), s) }

func (f *rcFake) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(f.dir, name))
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// starts is how often a server was started.
func (f *rcFake) starts() int {
	return len(slices.DeleteFunc(f.lines("pids"), func(l string) bool { return l == "" }))
}

// serves has the next server print text and run on; on an interrupt it does what atInt says.
func (f *rcFake) serves(text, atInt string) {
	f.write("text", text)
	f.write("says", "trap '"+atInt+"' INT\ncat \"$D/text\"\nwhile :; do sleep 0.05; done\n")
}

// ends has the next server print text and exit 1.
func (f *rcFake) ends(text string) {
	f.write("text", text)
	f.write("says", "cat \"$D/text\" >&2\nexit 1\n")
}

func (f *rcFake) server() *rcServer {
	s := newRCServer(func() (string, error) { return filepath.Join(f.dir, "settings-1.json"), nil },
		func(used string) bool {
			if used != filepath.Join(f.dir, "settings-1.json") {
				f.t.Errorf("asked about the settings file %q", used)
			}
			return f.stale
		},
		func(st rcState) { f.told = append(f.told, st) })
	s.command, s.caffeinate = filepath.Join(f.dir, "claude"), filepath.Join(f.dir, "caffeinate")
	s.on, s.awake, s.now = func() bool { return f.on }, func() bool { return f.awake }, func() time.Time { return f.clock }
	s.login = func() string { return f.login }
	return s
}

// until ticks, with the clock standing still, until the state is as wanted.
func (f *rcFake) until(s *rcServer, what string, ok func(rcState) bool) rcState {
	f.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		s.tick()
		if st := readRC(); ok(st) {
			return st
		}
	}
	log, _ := os.ReadFile(rcLog())
	f.t.Fatalf("never %s: %+v, log %q", what, readRC(), log)
	return rcState{}
}

func (f *rcFake) phase(s *rcServer, p string) rcState {
	f.t.Helper()
	return f.until(s, p, func(st rcState) bool { return st.Phase == p })
}

func TestRCServerRuns(t *testing.T) {
	f := newRCFake(t)
	f.awake = true
	secrets := []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
	for _, k := range append(secrets, "SWAIRM_AGENT", "RC_TEST_KEPT") {
		t.Setenv(k, "v-"+k)
	}
	t.Setenv("NO_COLOR", "")
	f.serves("\x1b[1mReady\x1b[0m at \x1b[36mhttps://claude.ai/code/\x1b[1msession_1?a=b\x1b[0m\n", "exit 0")
	s := f.server()
	st := f.phase(s, rcOn)
	if st.Link != "https://claude.ai/code/session_1?a=b" || st.Version != "2.1.357" || st.Swairm != Version || st.Name != rcName() ||
		st.Settings != filepath.Join(f.dir, "settings-1.json") || !st.Started.Equal(f.clock) || fmt.Sprint(st.Pid) != f.lines("pids")[0] {
		t.Fatalf("state %+v", st)
	}
	home, _ := filepath.EvalSymlinks(rcHome())
	want := []string{home, "remote-control", "--name", rcName(), "--spawn", "same-dir", "--permission-mode", "default",
		"--settings", st.Settings, "--no-chrome"}
	if got := f.lines("args"); !slices.Equal(got, want) {
		t.Fatalf("started with %q, want %q", got, want)
	}
	env := f.lines("env")
	if !slices.Contains(env, "NO_COLOR=1") || !slices.Contains(env, "RC_TEST_KEPT=v-RC_TEST_KEPT") {
		t.Errorf("environment %q", env)
	}
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); slices.Contains(secrets, k) || k == "SWAIRM_AGENT" {
			t.Errorf("the server was given %s", k)
		}
	}
	if info, err := os.Stat(rcLog()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("log: %v %v", info, err)
	}

	// One caffeinate for the server, and one server: also when its record is lost.
	awake := func(n int) string {
		t.Helper()
		f.until(s, fmt.Sprint(n, " caffeinate"), func(rcState) bool { return len(f.lines("awake")) == n && f.lines("awake")[0] != "" })
		return f.lines("awake")[n-1]
	}
	if got := awake(1); got != fmt.Sprintf("%d -s -w %d", readRC().Awake, st.Pid) {
		t.Errorf("caffeinate %q", got)
	}
	os.Remove(filepath.Join(rcPrivate(), "state.json"))
	for range 5 {
		s.tick()
	}
	if got := readRC(); got.Pid != st.Pid || got.Link != st.Link || f.starts() != 1 {
		t.Fatalf("%d started, state %+v", f.starts(), got)
	}

	// The next daemon adopts it with its caffeinate; when that has gone, it starts another.
	s = f.server()
	for range 5 {
		s.tick()
	}
	if len(f.lines("awake")) != 1 {
		t.Fatalf("a second caffeinate: %q", f.lines("awake"))
	}
	stopPid(readRC().Awake)
	f.until(s, "without caffeinate", func(st rcState) bool { return !alive(st.Awake) })
	s = f.server()
	awake(2)
	f.awake = false
	last := readRC().Awake
	f.until(s, "allowed to sleep", func(st rcState) bool { return st.Awake == 0 && !alive(last) })
	if got := readRC(); got.Pid != st.Pid || !alive(st.Pid) || f.starts() != 1 {
		t.Fatalf("%d started, state %+v", f.starts(), got)
	}

	// A recorded pid that is another process's now is left alone, and a server is started.
	stopPid(st.Pid)
	other := exec.Command("sh", "-c", "read x", "a task about remote-control")
	in, _ := other.StdinPipe() // it runs until this closes
	defer in.Close()
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { other.Process.Kill(); other.Wait() }()
	updateRC(func(r *rcState) { r.Pid = other.Process.Pid })
	s = f.server()
	f.serves("no address yet https://claude.ai/code/sess", "exit 0")
	f.until(s, "started again", func(rcState) bool { return f.starts() == 2 })
	if !alive(other.Process.Pid) {
		t.Fatal("it stopped a stranger")
	}
	if old, err := os.ReadFile(rcLog() + ".1"); err != nil || !strings.Contains(string(old), "Ready") {
		t.Errorf("the log before: %q %v", old, err)
	}
	// Half an address is not taken; after 20 seconds the server is on all the same.
	f.until(s, "printing", func(rcState) bool { b, _ := os.ReadFile(rcLog()); return strings.Contains(string(b), "sess") })
	if st = readRC(); st.Phase != rcStarting || st.Link != "" {
		t.Fatalf("before 20 seconds: %+v", st)
	}
	f.clock = f.clock.Add(20 * time.Second)
	f.phase(s, rcOn)

	for text, want := range map[string]string{
		"\x1b]8;;https://claude.ai/code/x_1\x1b\\open\x1b]8;;\x1b\\": "https://claude.ai/code/x_1",
		"at https://claude.ai/code.\r\n":                             "https://claude.ai/code",
		"see https://code.claude.com/docs/en/remote-control\n":       "",
	} {
		if got := rcAddress(text, false); got != want {
			t.Errorf("address in %q: %q", text, got)
		}
	}
}

func TestRCServerStops(t *testing.T) {
	f := newRCFake(t)
	const address = "https://claude.ai/code/a\n"
	f.serves(address, `echo interrupted; exit 0`)
	s := f.server()
	st := f.phase(s, rcOn)
	f.on = false
	if st = f.phase(s, rcOff); st != (rcState{Phase: rcOff}) {
		t.Fatalf("off: %+v", st)
	}
	if b, _ := os.ReadFile(rcLog()); !strings.Contains(string(b), "interrupted") {
		t.Fatalf("it was not interrupted: %q", b)
	}

	// One that does not end on an interrupt is stopped after 10 seconds, not before.
	f.on = true
	f.serves(address, `echo interrupted`)
	st = f.phase(s, rcOn)
	f.on = false
	f.until(s, "interrupted", func(rcState) bool { b, _ := os.ReadFile(rcLog()); return strings.Contains(string(b), "interrupted") })
	f.clock = f.clock.Add(9 * time.Second)
	for range 5 {
		s.tick()
	}
	time.Sleep(50 * time.Millisecond)
	if !alive(st.Pid) {
		t.Fatal("stopped too early")
	}
	f.clock = f.clock.Add(time.Second)
	f.phase(s, rcOff)
	if alive(st.Pid) {
		t.Fatal("off while it runs")
	}

	// New settings: not while a session is busy, not within 5 minutes of the last word from one.
	f.on = true
	f.serves(address, "exit 0")
	first := f.phase(s, rcOn)
	f.stale = true
	hear := func(busy bool) {
		t.Helper()
		if err := updateRCSession("one", func(x *rcSession) { x.At, x.Busy = f.clock, busy }); err != nil {
			t.Fatal(err)
		}
	}
	runs := first.Pid
	stays := func(why string, after time.Duration) {
		t.Helper()
		f.clock = f.clock.Add(after)
		for range 3 {
			s.tick()
		}
		if !s.stopping.IsZero() || readRC().Pid != runs {
			t.Fatalf("restarted %s", why)
		}
	}
	stays("just after its start", 4*time.Minute)
	hear(true)
	stays("while a session is busy", 29*time.Minute)
	hear(false)
	stays("4 minutes after a session's last word", 4*time.Minute)
	f.stale = false
	stays("with nothing new", time.Hour)
	f.stale = true
	f.clock = f.clock.Add(time.Minute)
	next := f.until(s, "restarted", func(st rcState) bool { return st.Phase == rcOn && st.Pid != first.Pid })
	if alive(first.Pid) || next.Tries != 0 || len(f.told) != 0 {
		t.Fatalf("restart: %+v, told %+v", next, f.told)
	}

	// A new swairm restarts it as well.
	f.stale = false
	updateRC(func(r *rcState) { r.Swairm = "older" })
	f.clock = f.clock.Add(6 * time.Minute)
	third := f.until(s, "restarted by a new swairm", func(st rcState) bool {
		return st.Phase == rcOn && st.Pid != next.Pid && st.Swairm == Version
	})

	// A session that ended in the middle of a turn never says it is idle: half an hour after its last word it is
	// in nobody's way, not before.
	runs, f.stale = third.Pid, true
	f.clock = f.clock.Add(6 * time.Minute)
	hear(true)
	stays("29 minutes after the last word of a session that is busy", 29*time.Minute)
	f.clock = f.clock.Add(time.Minute)
	f.until(s, "restarted past a session that ended busy", func(st rcState) bool { return st.Phase == rcOn && st.Pid != third.Pid })
	if f.starts() != 6 {
		t.Fatalf("%d servers were started, want 6", f.starts())
	}
}

// The server is the login's it was started under: Claude Code pauses its sessions when another is signed in, and
// that one's claude.ai shows nothing of it. So it is restarted, and one that could not start is tried again.
func TestRCServerFollowsTheLogin(t *testing.T) {
	f := newRCFake(t)
	const address = "https://claude.ai/code/a\n"
	f.login = "one/org"
	f.serves(address, "exit 0")
	s := f.server()
	first := f.phase(s, rcOn)
	if first.Account != "one/org" {
		t.Fatalf("started under %q", first.Account)
	}
	look := func() { // the login is looked up every ten seconds
		t.Helper()
		f.clock = f.clock.Add(10 * time.Second)
		for range 3 {
			s.tick()
		}
	}
	runs := first.Pid
	stays := func(why string) {
		t.Helper()
		if !s.stopping.IsZero() || readRC().Pid != runs {
			t.Fatalf("restarted %s", why)
		}
	}
	look()
	look()
	stays("under the login it was started with")
	f.login = ""
	look()
	look()
	stays("with nobody signed in, or a login that cannot be read")

	// Another login: not when it is first seen, as it may be half made. At the next look, whoever uses the server.
	if err := updateRCSession("one", func(x *rcSession) { x.At, x.Busy = f.clock, true }); err != nil {
		t.Fatal(err)
	}
	f.login = "two/org"
	look()
	stays("when another login was first seen")
	f.clock = f.clock.Add(10 * time.Second)
	second := f.until(s, "restarted under the other login", func(st rcState) bool { return st.Phase == rcOn && st.Pid != first.Pid })
	if alive(first.Pid) || second.Account != "two/org" || second.Tries != 0 || len(f.told) != 0 || f.starts() != 2 {
		t.Fatalf("restart: %+v, told %+v, %d starts", second, f.told, f.starts())
	}
	// The same account in another organisation is another login.
	f.login = "two/other"
	look()
	f.clock = f.clock.Add(10 * time.Second)
	third := f.until(s, "restarted for the other organisation", func(st rcState) bool { return st.Phase == rcOn && st.Pid != second.Pid })
	if third.Account != "two/other" {
		t.Fatalf("other organisation: %+v", third)
	}

	// One whose login is not known, as one an older swairm started, takes the login that is there.
	runs = third.Pid
	if err := updateRC(func(r *rcState) { r.Account = "" }); err != nil {
		t.Fatal(err)
	}
	look()
	look()
	if stays("to learn its login"); readRC().Account != "two/other" {
		t.Fatalf("its login was not taken: %+v", readRC())
	}

	// One that needs the owner is tried again as soon as another login is there, not for the same one.
	f.ends("You must be logged in")
	stopPid(third.Pid)
	st := f.phase(s, rcNeedsYou)
	if st.Account != "two/other" || st.Retry.Sub(f.clock) != 15*time.Minute || len(f.told) != 1 {
		t.Fatalf("needs-you: %+v, told %+v", st, f.told)
	}
	n := f.starts()
	untried := func(why string) {
		t.Helper()
		if got := readRC(); got.Phase != rcNeedsYou || f.starts() != n || s.version != nil {
			t.Fatalf("tried again %s: %+v", why, got)
		}
	}
	look()
	look()
	untried("under the same login")
	f.login = ""
	look()
	look()
	if untried("with nobody signed in"); readRC().Account != "" {
		t.Fatalf("that nobody is signed in was not noted: %+v", readRC())
	}
	// Signed in again, as the same: that is another login than none.
	f.serves(address, "exit 0")
	f.login = "two/other"
	look()
	untried("when the login was first seen")
	f.clock = f.clock.Add(10 * time.Second)
	st = f.phase(s, rcOn)
	if st.Account != "two/other" || f.starts() != n+1 || len(f.told) != 2 || f.told[1].Phase != rcOn {
		t.Fatalf("on again: %+v, %d starts, told %+v", st, f.starts(), f.told)
	}

	// One that needs the owner for another reason is tried again once under a new login, and a start that fails as
	// the last did is not told twice.
	f.ends("Workspace not trusted")
	stopPid(st.Pid)
	st = f.phase(s, rcNeedsYou)
	told := len(f.told)
	f.login = "three/org"
	look()
	f.clock = f.clock.Add(10 * time.Second)
	st = f.until(s, "tried under the third login", func(st rcState) bool {
		return st.Phase == rcNeedsYou && st.Account == "three/org" && f.starts() == n+3
	})
	look()
	look()
	if got := readRC(); f.starts() != n+3 || len(f.told) != told || !got.Retry.Equal(st.Retry) {
		t.Fatalf("after the third login: %+v, %d starts, told %+v", got, f.starts(), f.told)
	}
}

func TestRCServerEnds(t *testing.T) {
	const secret = "sk-ant-secret"
	private := "\nmail me@example.com token=" + secret + " https://proxy.example/x\n"
	needs := []struct{ text, why, fix string }{
		{"Error: Workspace not trusted. Please run `claude` in x first", "two questions", "swairm rc on"},
		{`Remote Control did not start: "Enable Remote Control?" got no answer`, "two questions", "swairm rc on"},
		{"Error: You must be logged in to use Remote Control.", "not signed in", "claude auth login"},
		{"Remote Control requires a claude.ai subscription. Run /login", "not signed in", "claude auth login"},
		{"Claude.ai login expired", "not signed in", "claude auth login"},
		{"Your login was rejected", "not signed in", "claude auth login"},
		{"Signed out of Claude", "not signed in", "claude auth login"},
		{"OAuth token unavailable — run /login to restore", "not signed in", "claude auth login"},
		{"requires a full-scope login token. Tokens from CLAUDE_CODE_OAUTH_TOKEN are limited", "not signed in", "claude auth login"},
		{"Remote Control requires claude.ai subscription auth. ANTHROPIC_API_KEY=" + secret + " is set", "ANTHROPIC_API_KEY is set", "take ANTHROPIC_API_KEY out"},
		{"only available when using Claude via api.anthropic.com. ANTHROPIC_BASE_URL is https://proxy.example/x; unset it", "ANTHROPIC_BASE_URL is set", "take ANTHROPIC_BASE_URL out"},
		{"Remote Control isn’t enabled for this account. Run `claude auth logout` then `claude auth login`", "not enabled for the account", "claude auth logout, then claude auth login"},
		{"Remote Control is disabled by your organization's policy. Contact your admin", "organisation's policy", "claude.ai/admin-settings/claude-code"},
		{"Remote Control was turned off by your organization's policy.", "organisation's policy", "claude.ai/admin-settings/claude-code"},
		{"disabled by your organization's policy (managed setting `disableRemoteControl`).", "disableRemoteControl in Claude Code's settings", "take disableRemoteControl out"},
		{"error: unknown option '--settings'", "too old", "claude update"},
		{"requires feature-flag evaluation, which is disabled because DISABLE_TELEMETRY is set", "DISABLE_TELEMETRY is set", "take DISABLE_TELEMETRY out"},
	}
	for _, c := range needs {
		why, fix := rcReason("Starting\n\x1b[31m" + c.text + "\x1b[0m" + private)
		if !strings.Contains(why, c.why) || !strings.Contains(fix, c.fix) {
			t.Errorf("%q: %q, fix %q", c.text, why, fix)
		}
		for _, bad := range []string{secret, "@", "://", "proxy", "\n", "VAR ", "\x1b"} {
			if strings.Contains(why+fix, bad) {
				t.Errorf("%q: %q in %q, fix %q", c.text, bad, why, fix)
			}
		}
	}
	for _, text := range []string{"", "getaddrinfo ENOTFOUND api.anthropic.com UND_ERR_SOCKET", "the feature-flag service was unreachable (offline or blocked). Retry"} {
		if why, _ := rcReason(text + private); why != "" {
			t.Errorf("%q needs the owner: %s", text, why)
		}
	}

	// Waiting: at once, then after 1, 2, 4, 8 and 15 minutes.
	f := newRCFake(t)
	f.ends("connect ETIMEDOUT" + private)
	s := f.server()
	tries := func(n int) rcState {
		t.Helper()
		return f.until(s, fmt.Sprint("ended ", n, " times"), func(st rcState) bool { return st.Phase == rcWaiting && st.Tries == n })
	}
	if st := tries(1); !st.Retry.Equal(f.clock) || st.Pid != 0 || strings.Contains(st.Why, secret) || strings.Contains(st.Why, "@") ||
		strings.Contains(st.Why, "://") || !strings.Contains(st.Why, "network") {
		t.Fatalf("waiting: %+v", st)
	}
	for i, m := range []time.Duration{1, 2, 4, 8, 15, 15} {
		st := tries(i + 2)
		if got := st.Retry.Sub(f.clock); got != m*time.Minute {
			t.Fatalf("try %d waits %s, want %dm", i+2, got, m)
		}
		n := f.starts()
		f.clock = st.Retry.Add(-time.Second)
		for range 3 {
			s.tick()
		}
		if f.starts() != n || s.version != nil {
			t.Fatal("tried too early")
		}
		f.clock = st.Retry
	}
	tries(8)
	// One that ran 10 minutes starts the count again.
	f.serves("https://claude.ai/code/a\n", "exit 0")
	rcRetry()
	st := f.phase(s, rcOn)
	f.clock = f.clock.Add(10 * time.Minute)
	f.ends("connect ETIMEDOUT")
	stopPid(st.Pid)
	if st = tries(1); !st.Retry.Equal(f.clock) {
		t.Fatalf("after 10 minutes: %+v", st)
	}
	if len(f.told) != 0 {
		t.Fatalf("told of a wait: %+v", f.told)
	}

	// The owner is told once for each reason, and once when it is on again.
	f.ends("Workspace not trusted")
	rcRetry()
	st = f.phase(s, rcNeedsYou)
	if st.Fix != "swairm rc on" || st.Retry.Sub(f.clock) != 15*time.Minute || len(f.told) != 1 || f.told[0].Why != st.Why {
		t.Fatalf("needs-you: %+v, told %+v", st, f.told)
	}
	n := f.starts()
	s.tick()
	if f.starts() != n || s.version != nil {
		t.Fatal("tried again before 15 minutes")
	}
	f.clock = st.Retry
	again := func(why string, n int) rcState {
		t.Helper()
		st := f.until(s, "tried again "+why, func(st rcState) bool {
			return st.Phase == rcNeedsYou && st.Retry.Equal(f.clock.Add(15*time.Minute).Round(0)) && strings.Contains(st.Why, why)
		})
		if len(f.told) != n {
			t.Fatalf("%s: told %d times, want %d: %+v", why, len(f.told), n, f.told)
		}
		return st
	}
	again("two questions", 1)
	f.ends("You must be logged in")
	f.clock = f.clock.Add(time.Second)
	rcRetry()
	if readRC().Phase != rcStarting {
		t.Fatal("asked for, but not tried")
	}
	again("not signed in", 2)
	f.serves("https://claude.ai/code/a\n", "exit 0")
	rcRetry()
	st = f.phase(s, rcOn)
	s.tick()
	if len(f.told) != 3 || f.told[2].Phase != rcOn || f.told[2].Link != st.Link || st.Told != "" || st.Why != "" {
		t.Fatalf("on again: %+v, told %+v", st, f.told)
	}
	f.on = false
	f.phase(s, rcOff)

	// What is found before a start.
	f.on = true
	n = f.starts()
	f.write("version", "2.1.320 (Claude Code)\n")
	if st = f.phase(s, rcNeedsYou); !strings.Contains(st.Why, "2.1.320") || st.Fix != "claude update" {
		t.Fatalf("too old: %+v", st)
	}
	s.command = filepath.Join(f.dir, "none")
	rcRetry()
	if st = f.phase(s, rcNeedsYou); !strings.Contains(st.Why, "claude command") || st.Fix == "" {
		t.Fatalf("missing: %+v", st)
	}
	f.on = false
	f.phase(s, rcOff)
	f.on, s = true, f.server()
	f.write("version", "2.1.321\n")
	s.settings = func() (string, error) { return "", errors.New("disk full") }
	if st = f.phase(s, rcWaiting); !strings.Contains(st.Why, "disk full") || f.starts() != n {
		t.Fatalf("no settings: %+v", st)
	}
}
