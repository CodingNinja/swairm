package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRCSettings(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	d := t.TempDir()
	m := machineConfig()
	if *m.RC || rcChosen() || m.RCAfter != 2 || m.RCAwake == nil || !*m.RCAwake {
		t.Fatalf("defaults: %+v", m)
	}
	help, c := sw(t, d, "", "help", "config")
	for _, k := range []string{"rc", "rc_after", "rc_awake"} {
		must(t, "\n"+k+" ", help, c)
		if settingHelp()[k] == "" {
			t.Errorf("the Settings window has no help for %s", k)
		}
	}
	shown := map[string]settingView{}
	for _, s := range settingsOf(nil).Settings {
		shown[s.Key] = s
	}
	if s := shown["rc_awake"]; s.Type.Kind != "bool" || string(s.Value) != "true" || s.Raw != nil {
		t.Errorf("rc_awake in Settings: %+v value %s", s.Type, s.Value)
	}

	out, c := sw(t, d, "", "config", "rc=true", "rc_after=-1", "rc_awake=false")
	must(t, "SET rc_awake=false (machine)", out, c)
	if m = machineConfig(); !*m.RC || !rcChosen() || m.RCAfter != -1 || *m.RCAwake {
		t.Fatalf("set: %+v", m)
	}
	out, c = sw(t, d, "", "config", "rc=", "rc_after=", "rc_awake=")
	must(t, "UNSET rc (machine)", out, c)
	if m = machineConfig(); *m.RC || rcChosen() || m.RCAfter != 2 || !*m.RCAwake {
		t.Fatalf("unset: %+v", m)
	}

	t.Setenv("SWAIRM_AGENT", "builder-1")
	for _, a := range []string{"rc=true", "rc_after=5", "rc_awake=false", "rc="} {
		out, c = sw(t, d, "", "config", "heavy_slots=7", a)
		if c == 0 || out != "REFUSED rc settings are the owner's\n" {
			t.Errorf("an agent set %s: exit %d %q", a, c, out)
		}
	}
	if m = machineConfig(); *m.RC || m.HeavySlots == 7 {
		t.Fatalf("a refused call changed settings: %+v", m)
	}
	out, c = sw(t, d, "", "config", "heavy_slots=7")
	must(t, "SET heavy_slots=7", out, c)
}

func TestRCState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SWAIRM_HOME", home)
	if s := readRC(); s.Phase != rcOff {
		t.Fatalf("no record: %+v", s)
	}
	if rcLink() != "https://claude.ai/code" {
		t.Fatalf("link with nothing known: %s", rcLink())
	}
	if rcName() != "swairm "+machineName() {
		t.Fatalf("name %q", rcName())
	}
	for _, d := range []string{rcHome(), rcPrivate(), rcSessionDir()} {
		st, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Errorf("%s is %o", d, st.Mode().Perm())
		}
	}
	if rel, err := filepath.Rel(rcHome(), rcPrivate()); err != nil || !strings.HasPrefix(rel, "..") {
		t.Fatalf("the private folder is inside the sessions' folder: %s", rel)
	}

	start := time.Now().Add(-time.Minute).Round(0)
	want := rcState{Pid: os.Getpid(), Started: start, Version: "1.2.3", Name: "n", Phase: rcNeedsYou,
		Why: "why", Fix: "fix", Retry: start.Add(time.Hour), Told: "told"}
	if err := updateRC(func(s *rcState) { *s = want }); err != nil {
		t.Fatal(err)
	}
	got := readRC()
	if !got.Started.Equal(want.Started) || !got.Retry.Equal(want.Retry) {
		t.Fatalf("times: %+v", got)
	}
	got.Started, got.Retry = want.Started, want.Retry
	if got != want {
		t.Fatalf("read back %+v, want %+v", got, want)
	}

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := updateRC(func(s *rcState) { s.Why += "x" }); err != nil {
				t.Error(err)
			}
			if err := updateRCSession("s_1-A", func(s *rcSession) { s.Bridge += "b" }); err != nil {
				t.Error(err)
			}
			if err := updateRCSession(fmt.Sprint("n", i), func(s *rcSession) { s.At = start.Add(time.Second) }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(readRC().Why); n != 23 {
		t.Fatalf("state lost writes: %d", n)
	}

	for _, id := range []string{"", "../x", "a/b", "a.b", "a b"} {
		if updateRCSession(id, func(*rcSession) {}) == nil {
			t.Errorf("session id %q was taken", id)
		}
	}

	// Only sessions heard from since the server started are listed.
	updateRCSession("old", func(s *rcSession) { s.At, s.Bridge = start.Add(-time.Hour), "gone" })
	updateRCSession("s_1-A", func(s *rcSession) { s.At, s.Busy, s.Watching = start.Add(time.Second), true, true })
	updateRCSession("new", func(s *rcSession) { s.At, s.Bridge = start.Add(time.Minute), "newest" })
	ss := map[string]rcSession{}
	for _, s := range rcSessions() {
		ss[s.ID] = s
	}
	if s := ss["s_1-A"]; len(ss) != 22 || len(s.Bridge) != 20 || !s.Busy || !s.Watching {
		t.Fatalf("sessions: %d, %+v", len(ss), s)
	}
	if rcLink() != "https://claude.ai/code/newest" {
		t.Fatalf("link from a session: %s", rcLink())
	}
	updateRC(func(s *rcState) { s.Link = "https://example.invalid/l" })
	if rcLink() != "https://example.invalid/l" {
		t.Fatalf("the server's link: %s", rcLink())
	}
	updateRC(func(s *rcState) { s.Pid = 0 })
	if len(rcSessions()) != 0 {
		t.Fatal("sessions listed with no server")
	}
}
