package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// rcDoc is a machine with Remote Control on and nothing wrong: stand-ins answer for claude and pmset.
type rcDoc struct {
	t                    *testing.T
	version, auth, power string
	missing, fails       bool
	ran                  []string
	found                []string // what was reported as found, or fixed
}

const rcDocAuth = `{"loggedIn":%t,"authMethod":%q,"email":"SECRET@example.org","orgName":"SECRET org","loginExpiresAt":%s}`

func newRCDoc(t *testing.T) *rcDoc {
	t.Helper()
	d := &rcDoc{t: t, version: "2.1.357 (Claude Code)", auth: fmt.Sprintf(rcDocAuth, true, "claude.ai", "null"),
		power: "Now drawing from 'AC Power'"}
	t.Setenv("SWAIRM_HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, k := range rcRefused {
		t.Setenv(k, "")
	}
	look, run, mac := rcDoctorLook, rcDoctorRun, rcDoctorMac
	t.Cleanup(func() { rcDoctorLook, rcDoctorRun, rcDoctorMac = look, run, mac })
	rcDoctorMac = true
	rcDoctorLook = func(name string) (string, error) {
		d.ran = append(d.ran, "look "+name)
		if d.missing {
			return "", errors.New("none")
		}
		return name, nil
	}
	rcDoctorRun = func(name string, args ...string) (string, error) {
		d.ran = append(d.ran, name+" "+strings.Join(args, " "))
		if d.fails {
			return "", errors.New("failed")
		}
		switch args[0] {
		case "--version":
			return d.version, nil
		case "auth":
			return d.auth, errors.New("exit status 1") // as when signed out: what it printed still counts
		}
		return d.power, nil
	}
	d.file(machineConfigFile(), `{"rc":true}`)
	return d
}

func (d *rcDoc) file(path, text string) {
	d.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		d.t.Fatal(err)
	}
	write(d.t, path, text)
}

func (d *rcDoc) state(s rcState) {
	d.t.Helper()
	if err := updateRC(func(r *rcState) { *r = s }); err != nil {
		d.t.Fatal(err)
	}
}

func (d *rcDoc) check(fix bool) []string {
	d.t.Helper()
	var out bytes.Buffer
	d.found = nil
	rcChecks(&Env{Out: &out}, fix, func(f string, a ...any) { d.found = append(d.found, fmt.Sprintf(f, a...)) })
	if strings.Contains(out.String(), "SECRET") || strings.Contains(strings.Join(d.found, " "), "SECRET") {
		d.t.Fatalf("a value or a private field is printed:\n%s", out.String())
	}
	if out.Len() == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

func TestRCDoctor(t *testing.T) {
	running := rcState{Pid: os.Getpid(), Phase: rcOn, Started: time.Now().Add(-time.Hour), Link: "https://claude.ai/code/x"}
	watched := func(d *rcDoc) {
		d.state(running)
		if err := updateRCSession("s1", func(s *rcSession) { s.At, s.Watching = time.Now(), true }); err != nil {
			t.Fatal(err)
		}
	}
	soon := time.Now().Add(3 * 24 * time.Hour)
	ends := func(d *rcDoc, at time.Time) {
		d.auth = fmt.Sprintf(rcDocAuth, true, "claude.ai", `"`+at.UTC().Format("2006-01-02T15:04:05.000Z")+`"`)
	}
	settings := func(d *rcDoc, text string) { d.file(claudeSettings(), text) }

	type problem struct {
		name string
		set  func(*rcDoc)
		want []string // each in the one line; none: no line
	}
	cases := []problem{
		{"nothing wrong", func(d *rcDoc) {}, nil},
		{"watched", watched, nil},
		{"a sign-in that lasts", func(d *rcDoc) { ends(d, time.Now().Add(30*24*time.Hour)) }, nil},
		{"commands that fail", func(d *rcDoc) { d.fails = true }, nil},
		{"claude's own host", func(d *rcDoc) { d.t.Setenv("ANTHROPIC_BASE_URL", "https://api.anthropic.com/") }, nil},
		{"settings that allow it", func(d *rcDoc) { settings(d, `{"disableRemoteControl":false,"env":{"OTHER":"SECRET"}}`) }, nil},
		{"no claude", func(d *rcDoc) { d.missing = true }, []string{rcNoClaude, "install"}},
		{"old claude", func(d *rcDoc) { d.version = "2.1.320 (Claude Code)" }, []string{"2.1.320", "claude update"}},
		{"signed out", func(d *rcDoc) { d.auth = fmt.Sprintf(rcDocAuth, false, "none", "null") }, []string{"not signed in", "claude auth login"}},
		{"an API key", func(d *rcDoc) { d.auth = fmt.Sprintf(rcDocAuth, true, "api_key", "null") }, []string{"cannot be used", "claude auth login"}},
		{"a sign-in about to end", func(d *rcDoc) { ends(d, soon) },
			[]string{"your Claude sign-in ends on " + soon.Local().Format("Mon 2 Jan 2006") + ": claude auth login renews it before you go"}},
		{"another host", func(d *rcDoc) { d.t.Setenv("ANTHROPIC_BASE_URL", "https://SECRET.example.org") },
			[]string{"ANTHROPIC_BASE_URL names another host", "your environment"}},
		{"both places", func(d *rcDoc) {
			d.t.Setenv("DISABLE_GROWTHBOOK", "SECRET")
			settings(d, `{"env":{"DISABLE_GROWTHBOOK":"SECRET"}}`)
		}, []string{"DISABLE_GROWTHBOOK", "settings.json and in your environment"}},
		{"a key helper", func(d *rcDoc) { settings(d, `{"apiKeyHelper":"SECRET"}`) }, []string{"apiKeyHelper"}},
		{"turned off", func(d *rcDoc) { settings(d, `{"disableRemoteControl":true}`) }, []string{"disableRemoteControl"}},
		{"needs you", func(d *rcDoc) { d.state(rcState{Phase: rcNeedsYou, Why: "a reason", Fix: "a fix"}) }, []string{"needs you: a reason. Then: a fix"}},
		{"waiting", func(d *rcDoc) { d.state(rcState{Phase: rcWaiting, Why: "no network"}) },
			[]string{"waiting since " + time.Now().Format("Mon 2 Jan"), "no network"}},
		{"nobody watches", func(d *rcDoc) { d.state(running) }, []string{"open https://claude.ai/code/x once"}},
		{"may sleep", func(d *rcDoc) { d.file(machineConfigFile(), `{"rc":true,"rc_awake":false}`) },
			[]string{"rc_awake is off", "it sleeps on battery, and Remote Control stops while it sleeps"}},
		{"on battery", func(d *rcDoc) { d.power = "Now drawing from 'Battery Power'" },
			[]string{"it sleeps on battery, and Remote Control stops while it sleeps"}},
		{"not a Mac", func(d *rcDoc) { rcDoctorMac, d.power = false, "Now drawing from 'Battery Power'" }, nil},
	}
	for _, name := range rcRefused {
		if name != "ANTHROPIC_BASE_URL" {
			cases = append(cases,
				problem{name + " in settings", func(d *rcDoc) { settings(d, `{"env":{"`+name+`":"SECRET"}}`) }, []string{name, "settings.json"}},
				problem{name + " in the environment", func(d *rcDoc) { d.t.Setenv(name, "SECRET") }, []string{name, "your environment"}})
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newRCDoc(t)
			c.set(d)
			got := d.check(false)
			if c.want == nil {
				if len(got) != 0 {
					t.Fatalf("want no line, got %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.HasPrefix(got[0], "WARN ") || len(d.found) != 0 {
				t.Fatalf("want one WARN line, got %q and %q", got, d.found)
			}
			for _, w := range c.want {
				if !strings.Contains(got[0], w) {
					t.Errorf("want %q in %q", w, got[0])
				}
			}
		})
	}

	t.Run("off", func(t *testing.T) {
		d := newRCDoc(t)
		d.file(machineConfigFile(), `{}`)
		t.Setenv("ANTHROPIC_API_KEY", "SECRET")
		if got := d.check(true); got != nil || d.ran != nil || d.found != nil {
			t.Fatalf("with rc off nothing is printed or run: %q, ran %q, found %q", got, d.ran, d.found)
		}
		if fileExists(filepath.Join(machineHome(), "rc-state")) {
			t.Fatal("with rc off no folder is made")
		}
	})
	t.Run("on by default", func(t *testing.T) {
		d := newRCDoc(t)
		rcByDefault(t)
		d.file(machineConfigFile(), `{}`)
		d.version = "2.1.320 (Claude Code)"
		if got := d.check(false); got != nil || d.ran != nil {
			t.Fatalf("on only by default and not running, nothing is checked: %q, ran %q", got, d.ran)
		}
		d.state(rcState{Pid: os.Getpid(), Phase: rcOn, Started: time.Now()})
		if got := d.check(false); len(got) == 0 {
			t.Fatal("it runs, and its old Claude Code is not warned of")
		}
	})
}

func TestRCDoctorFix(t *testing.T) {
	d := newRCDoc(t)
	private := filepath.Join(machineHome(), "rc-state")
	d.state(rcState{Phase: rcNeedsYou, Why: "a reason", Fix: "a fix"})
	open := func() {
		t.Helper()
		if err := os.Chmod(private, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mode := func() os.FileMode {
		t.Helper()
		info, err := os.Stat(private)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	if runtime.GOOS != "windows" {
		open()
		got := strings.Join(d.check(false), "\n")
		if !strings.Contains(got, "readable by others") || !strings.Contains(got, "--fix") || mode() != 0o755 {
			t.Fatalf("without --fix it only warns: mode %o, %q", mode(), got)
		}
		if readRC().Phase != rcNeedsYou {
			t.Fatal("without --fix no retry is asked for")
		}
		open()
	}
	for _, phase := range []string{rcNeedsYou, rcWaiting} {
		d.check(true)
		found := strings.Join(d.found, "\n")
		if st := readRC(); st.Phase != rcStarting || !strings.Contains(found, "try again") {
			t.Fatalf("%s: no retry: %+v, %q", phase, st, found)
		}
		if runtime.GOOS != "windows" && phase == rcNeedsYou && (mode() != 0o700 || !strings.Contains(found, "made 0700")) {
			t.Fatalf("the folder is not closed: %o, %q", mode(), found)
		}
		d.state(rcState{Phase: rcWaiting, Why: "no network"})
	}
}
