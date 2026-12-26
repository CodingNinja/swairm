package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// rcProj is a registered made-up project with its questions as given: number, text, default.
func rcProj(t *testing.T) *Repo {
	t.Helper()
	r, err := openRepo(newRepo(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	r.register()
	return r
}

func rcAsk(t *testing.T, r *Repo, n int, text, def string) {
	t.Helper()
	q := Question{N: n, At: time.Now(), From: "t1", To: "human", Text: text, Default: def}
	if err := writeJSON(r.questionFile(n), q); err != nil {
		t.Fatal(err)
	}
	rcTell(rcEvent{Project: r.Name(), Kind: "question", N: n, Who: "t1", Text: text})
}

func rcSet(t *testing.T, kv ...string) {
	t.Helper()
	if out, c := sw(t, t.TempDir(), "", append([]string{"config"}, kv...)...); c != 0 {
		t.Fatal(out)
	}
}

func rcQueue() []rcEvent {
	var out []rcEvent
	for _, f := range listJSON(rcEventDir()) {
		var ev rcEvent
		_ = readJSON(f, &ev)
		out = append(out, ev)
	}
	return out
}

func TestRCWake(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	real := claudeAccount
	claudeAccount = func() string { return "acct" }
	defer func() { claudeAccount = real }()
	r := rcProj(t)
	p := r.Name()

	// watch runs a watcher on a clock that its sleeps move, from now, until it ends or its session does after ticks.
	watch := func(ticks int) (int, string) {
		var b bytes.Buffer
		w, at, parent := newRCWatch("s1"), time.Now(), 100
		w.err, w.now, w.parent = &b, func() time.Time { return at }, func() int { return parent }
		w.sleep = func(d time.Duration) {
			at = at.Add(d)
			if ticks--; ticks <= 0 {
				parent = 1
			}
		}
		return w.run(), b.String()
	}
	quiet := func(why string, ticks int) {
		t.Helper()
		if c, out := watch(ticks); c != 0 || out != "" {
			t.Fatalf("%s: exit %d %q", why, c, out)
		}
	}

	// Off, or never: nothing is queued, and what is there already is not said.
	rcAsk(t, r, 1, "Off?", "")
	rcSet(t, "rc=true", "rc_after=-1")
	rcAsk(t, r, 2, "Never?", "")
	if q := rcQueue(); len(q) != 0 {
		t.Fatalf("queued while off: %+v", q)
	}
	rcSet(t, "rc_after=2")
	rcAsk(t, r, 3, "Which\ncolour\x1b[31m?", "red")
	rcSet(t, "rc_after=-1")
	quiet("rc_after is -1", 200)
	rcSet(t, "rc_after=2", "rc=false")
	quiet("rc is off", 200)
	rcSet(t, "rc=true")

	// Only after rc_after, and not while the plan's limit is reached.
	quiet("before rc_after", 50)
	setLimit("acct", func(l *usageLimit) bool { l.Until = time.Now().Add(time.Hour); return true })
	quiet("at the usage limit", 200)
	if len(rcQueue()) != 1 {
		t.Fatal("the limit lost the question")
	}
	setLimit("acct", func(l *usageLimit) bool { l.Until = time.Time{}; return true })
	want := rcWakeHead + "\n" + p + " Q3 from t1: Which colour[31m? (default: red)\n"
	if c, out := watch(200); c != 2 || out != want {
		t.Fatalf("exit %d %q, want %q", c, out, want)
	}
	quiet("said already", 200)

	// One answered meanwhile is dropped without a word, and so is what a project that is gone said.
	rcAsk(t, r, 4, "Answered?", "")
	if _, err := r.answer(4, "human", "yes", false); err != nil {
		t.Fatal(err)
	}
	rcTell(rcEvent{Project: "gone", Kind: "message", Who: "x", Text: "hello"})
	quiet("answered, and a project gone", 200)
	if q := rcQueue(); len(q) != 0 {
		t.Fatalf("not dropped: %+v", q)
	}

	// An alert about a question changes its event and does not put it off.
	rcAsk(t, r, 5, "Go on?", "")
	at := rcQueue()[0].At
	rcTell(rcEvent{Project: p, Kind: "alert", N: 5, Who: "t1", Text: "t1 waits an hour", At: at.Add(time.Hour)})
	rcTell(rcEvent{Project: p, Kind: "message", Who: "t2", Text: strings.Repeat("é", 700)})
	if q := rcQueue(); len(q) != 2 || q[0].Kind != "alert" || !q[0].At.Equal(at) {
		t.Fatalf("one event a question: %+v", q)
	}
	want = rcWakeHead + "\n" + p + " Q5 from t1: t1 waits an hour: Go on?\n" +
		p + " message from t2: " + strings.Repeat("é", 599) + "…\n"
	if c, out := watch(200); c != 2 || out != want {
		t.Fatalf("exit %d %q, want %q", c, out, want)
	}

	// Many: the queue keeps the newest 100, and ten are shown.
	for i := range 103 {
		rcTell(rcEvent{Project: p, Kind: "message", Who: "t1", Text: fmt.Sprint("m", i)})
	}
	if q := rcQueue(); len(q) != 100 || q[0].Text != "m3" || q[99].Text != "m102" {
		t.Fatalf("kept %d, from %+v", len(q), q[0])
	}
	c, out := watch(200)
	if l := strings.Split(strings.TrimSpace(out), "\n"); c != 2 || len(l) != 12 || !strings.HasSuffix(l[1], ": m3") || l[11] != "and 90 more: status shows them" {
		t.Fatalf("exit %d\n%s", c, out)
	}
	if len(rcQueue()) != 0 {
		t.Fatal("said, and still queued")
	}
}

func TestRCWakeOneSpeaks(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	r := rcProj(t)
	rcSet(t, "rc=true")

	type watcher struct {
		parent atomic.Int64
		ahead  atomic.Int64 // how far its clock is ahead
		out    bytes.Buffer
		code   chan int
	}
	start := func(id string) *watcher {
		x := &watcher{code: make(chan int, 1)}
		x.parent.Store(100)
		w := newRCWatch(id)
		w.err = &x.out
		w.parent = func() int { return int(x.parent.Load()) }
		w.now = func() time.Time { return time.Now().Add(time.Duration(x.ahead.Load())) }
		w.sleep = func(time.Duration) { time.Sleep(time.Millisecond) }
		w.after = func() (int, bool) { return 0, *machineConfig().RC }
		go func() { x.code <- w.run() }()
		return x
	}
	ends := func(x *watcher, want int) {
		t.Helper()
		select {
		case c := <-x.code:
			if c != want {
				t.Fatalf("exit %d, want %d: %s", c, want, &x.out)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the watcher did not end")
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never: " + what)
			}
		}
	}
	watching := func(id string) bool {
		var s rcSession
		return readJSON(filepath.Join(rcSessionDir(), id+".json"), &s) == nil && s.Watching
	}
	spoken := func() bool { // somebody holds the machine's lock
		f, ok := tryLock(filepath.Join(rcPrivate(), "wake.lock"))
		if ok {
			f.Close()
		}
		return !ok
	}
	tell := func(s string) { rcTell(rcEvent{Project: r.Name(), Kind: "message", Who: "t1", Text: s}) }

	a := start("a")
	until("a speaks", spoken)
	b := start("b")
	until("b watches", func() bool { return watching("b") })
	again := start("a")
	ends(again, 0)
	if !watching("a") {
		t.Fatal("the second watcher of a took its mark away")
	}

	tell("one")
	ends(a, 2)
	must(t, "message from t1: one\n", a.out.String(), 2)
	if watching("a") {
		t.Fatal("a still counts as watching")
	}
	until("b takes over", spoken)
	tell("two")
	ends(b, 2)
	if s := b.out.String(); !strings.Contains(s, ": two\n") || strings.Contains(s, ": one") {
		t.Fatalf("b said %q", s)
	}

	// The one that speaks ends with its session, without a word, and the next takes over.
	a = start("a")
	until("a speaks", spoken)
	b = start("b")
	until("b watches", func() bool { return watching("b") })
	a.parent.Store(1)
	ends(a, 0)
	tell("three")
	ends(b, 2)

	c := start("c")
	until("c watches", func() bool { return watching("c") })
	rcForget("c")
	ends(c, 0)
	if fileExists(filepath.Join(rcSessionDir(), "c.json")) {
		t.Fatal("the watcher brought back the record of a session that ended")
	}
	d := start("d")
	until("d watches", func() bool { return watching("d") })
	d.ahead.Store(int64(rcWakeFor))
	ends(d, 0)
	d = start("d")
	until("d watches", func() bool { return watching("d") })
	rcSet(t, "rc=false")
	ends(d, 0)
}

func TestRCHooks(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	// Nothing may reach the session: neither what the hook writes to its command's output nor to stdout and stderr.
	quiet, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer quiet.Close()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = quiet, quiet
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()
	hook := func(in string, args ...string) {
		t.Helper()
		var b bytes.Buffer
		c := cmdRCHook(&Env{Out: &b, In: strings.NewReader(in), Cwd: t.TempDir()}, args)
		if st, _ := quiet.Stat(); c != 0 || b.Len() > 0 || st.Size() > 0 {
			t.Fatalf("%v on %.80q: exit %d, printed %q and %d bytes", args, in, c, &b, st.Size())
		}
	}
	rec := func() (s rcSession) {
		_ = decodeFile(filepath.Join(rcSessionDir(), "s-1.json"), &s)
		return s
	}
	const in = `{"session_id":"s-1","hook_event_name":"X"}`

	t.Setenv("CLAUDE_CODE_BRIDGE_SESSION_ID", "session_01Ab")
	hook(in, "start")
	if s := rec(); s.ID != "s-1" || s.Bridge != "session_01Ab" || s.Busy || time.Since(s.At) > time.Minute {
		t.Fatalf("start: %+v", s)
	}
	t.Setenv("CLAUDE_CODE_BRIDGE_SESSION_ID", "") // not connected just now: the id is kept
	hook(`{"session_id":"s-1","prompt":"`+strings.Repeat("x", 2<<20)+`"}`, "busy")
	if s := rec(); !s.Busy || s.Bridge != "session_01Ab" {
		t.Fatalf("busy: %+v", s)
	}
	hook(`{"session_id":"s-1","source":"compact"}`, "start")
	if !rec().Busy {
		t.Fatal("compacting in mid-turn made it idle")
	}
	t.Setenv("CLAUDE_CODE_BRIDGE_SESSION_ID", "../../evil?x")
	hook(in, "idle")
	if s := rec(); s.Busy || s.Bridge != "session_01Ab" {
		t.Fatalf("idle: %+v", s)
	}

	for _, bad := range []string{"", "{", "[]", "null", `{"session_id":7}`, `{"session_id":"../x"}`, `{}`} {
		for _, what := range []string{"start", "busy", "idle", "end", "wake"} {
			hook(bad, what)
		}
	}
	hook(in)
	hook(in, "nonsense")
	hook(in, "wake") // rc is off
	if fs := listJSON(rcSessionDir()); len(fs) != 1 {
		t.Fatalf("records: %v", fs)
	}
	hook(in, "end")
	hook(in, "end")
	if fs := listJSON(rcSessionDir()); len(fs) != 0 {
		t.Fatalf("an ended session is still listed: %v", fs)
	}

	// A folder it cannot write, and a panic, are no reason to disturb the session either.
	t.Setenv("SWAIRM_HOME", filepath.Join(quiet.Name(), "no"))
	for _, what := range []string{"start", "busy", "idle", "end", "wake"} {
		hook(in, what)
	}
	if c := cmdRCHook(nil, []string{"start"}); c != 0 {
		t.Fatalf("a panic: exit %d", c)
	}
}
