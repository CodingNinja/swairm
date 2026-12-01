package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// cfgRepo is a made-up repository holding swairm.json cfg, with its own machine home.
func cfgRepo(t *testing.T, cfg string) (string, *Repo) {
	t.Helper()
	return healthRepo(t, cfg)
}

func cfgFindingIDs(fs []Finding) []string {
	ids := []string{}
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	return ids
}

func wantIDs(t *testing.T, fs []Finding, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := cfgFindingIDs(fs); !slices.Equal(got, want) {
		t.Fatalf("findings %v, want %v:\n%+v", got, want, fs)
	}
}

func hasMsg(t *testing.T, fs []Finding, id, part string) {
	t.Helper()
	for _, f := range fs {
		if f.ID == id {
			if !strings.Contains(f.Message+" "+f.Fix, part) {
				t.Fatalf("%s: %q lacks %q", id, f.Message+" "+f.Fix, part)
			}
			return
		}
	}
	t.Fatalf("no finding %s in %+v", id, fs)
}

func TestHealthConfigCommands(t *testing.T) {
	bin := t.TempDir()
	write(t, filepath.Join(bin, "mytool"), "#!/bin/sh\n")
	os.Chmod(filepath.Join(bin, "mytool"), 0o755)
	write(t, filepath.Join(bin, "plain"), "not executable\n")
	t.Setenv("SWAIRM_AGENT_CMD", "mytool")

	// No gate is a finding; the other commands are the defaults and fine.
	_, r := cfgRepo(t, `{"conduct": false, "env": {"PATH": "`+bin+`"}}`)
	fs := checkCommands(r)
	wantIDs(t, fs, "no-gate")
	hasMsg(t, fs, "no-gate", "nothing runs the full tests")

	// A gate in PATH (env applied), then each of the four commands missing.
	_, r = cfgRepo(t, `{"conduct": false, "gate": "cd web && FOO=1 mytool --all | tee x", "env": {"PATH": "`+bin+`"}}`)
	wantIDs(t, checkCommands(r))
	d, r := cfgRepo(t, `{"conduct": false, "gate": "ghost --all", "worktree_reset": "./setup.sh", "know_cmd": "rg-missing -n", "agent": "plain", "env": {"PATH": "`+bin+`"}}`)
	fs = checkCommands(r)
	wantIDs(t, fs, "gate", "worktree_reset", "know_cmd", "agent")
	hasMsg(t, fs, "gate", `"ghost"`)
	hasMsg(t, fs, "worktree_reset", `"./setup.sh"`)
	hasMsg(t, fs, "know_cmd", `"rg-missing"`)
	hasMsg(t, fs, "agent", `"plain"`) // a file in PATH that cannot run is not a command

	// A file in the repository counts, by path; PATH comes from env when set, else the caller's.
	write(t, filepath.Join(d, "setup.sh"), "#!/bin/sh\n")
	wantIDs(t, checkCommands(r), "gate", "know_cmd", "agent")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, r = cfgRepo(t, `{"conduct": false, "gate": "mytool", "know_cmd": "echo hi", "worktree_reset": "$HOME/x"}`)
	wantIDs(t, checkCommands(r))
	_, r = cfgRepo(t, `{"conduct": false, "gate": "mytool", "env": {"PATH": "/nonexistent"}}`)
	wantIDs(t, checkCommands(r), "gate", "agent")
}

func TestHealthConfigGateStale(t *testing.T) {
	_, r := cfgRepo(t, `{"conduct": false, "gate": "true", "base": "develop"}`)
	fs := checkGateStale(r)
	wantIDs(t, fs, "base")
	hasMsg(t, fs, "base", `"develop"`)

	_, r = cfgRepo(t, `{"conduct": false, "gate": "true"}`)
	set := func(ran time.Time, since ...string) {
		r.gateUpdate(func(g *GateState) { g.Ran, g.Since = ran, since })
	}
	set(time.Now().Add(-3*24*time.Hour), "a", "b")
	fs = checkGateStale(r)
	wantIDs(t, fs, "stale")
	hasMsg(t, fs, "stale", "3d")
	hasMsg(t, fs, "stale", "2 ticket(s)")
	set(time.Now().Add(-30*time.Hour), "a") // under two days
	wantIDs(t, checkGateStale(r))
	set(time.Now().Add(-3 * 24 * time.Hour)) // nothing landed: nothing to run
	wantIDs(t, checkGateStale(r))

	// Never run: from the oldest landing.
	r.addTicket(&Ticket{ID: "a", Title: "a"}, false)
	r.update("a", func(t *Ticket) error { t.State, t.LandedAt = Landed, time.Now().Add(-4*24*time.Hour); return nil })
	set(time.Time{}, "a")
	wantIDs(t, checkGateStale(r), "stale")

	// By hand, by every N, or no gate at all: the daemon is not meant to run it.
	set(time.Now().Add(-3*24*time.Hour), "a")
	for _, cfg := range []string{`{"conduct": false, "gate": "true", "gate_mode": "manual"}`,
		`{"conduct": false, "gate": "true", "gate_mode": "every", "gate_every": 5}`, `{"conduct": false}`} {
		_, r2 := cfgRepo(t, cfg)
		r2.gateUpdate(func(g *GateState) { g.Ran, g.Since = time.Now().Add(-3*24*time.Hour), []string{"a"} })
		wantIDs(t, checkGateStale(r2))
	}
}

func TestHealthConfigRerun(t *testing.T) {
	_, r := cfgRepo(t, `{"conduct": false, "gate_rerun": {
		"good":  {"run": "runner {tests}", "match": "^FAIL (\\S+)"},
		"two":   {"run": "runner {tests}", "match": "(a)(b)"},
		"none":  {"run": "runner {tests}", "match": "^FAIL \\S+"},
		"norun": {"run": "runner", "match": "^FAIL (\\S+)"},
		"bad":   {"run": "runner {tests}", "match": "(("},
		"plain": "runner x"}}`)
	fs := checkRerun(r)
	wantIDs(t, fs, "rule-bad", "rule-none", "rule-norun", "rule-plain", "rule-two")
	hasMsg(t, fs, "rule-two", "2 groups")
	hasMsg(t, fs, "rule-none", "0 groups")
	hasMsg(t, fs, "rule-norun", "{tests}")
	hasMsg(t, fs, "rule-bad", "does not compile")
	hasMsg(t, fs, "rule-plain", "plain command")

	// The last red log: a rule that matches a line of it is fine, none that does is a finding.
	_, r = cfgRepo(t, `{"conduct": false, "gate_rerun": {"good": {"run": "runner {tests}", "match": "^FAIL (\\S+)"}}}`)
	wantIDs(t, checkRerun(r)) // never red
	r.gateUpdate(func(g *GateState) { g.State = "red" })
	wantIDs(t, checkRerun(r)) // no log
	write(t, r.p("gate.log"), "ok a\nFAIL tests/test_x.py::t1\nFAIL tests/test_y.py::t2\n")
	wantIDs(t, checkRerun(r))
	write(t, r.p("gate.log"), "ok a\nTest tests/test_x failed: boom\n")
	fs = checkRerun(r)
	wantIDs(t, fs, "unmatched")
	hasMsg(t, fs, "unmatched", "Test tests/test_x failed: boom")
	hasMsg(t, fs, "unmatched", "rerun the full gate")
	r.gateUpdate(func(g *GateState) { g.State = "green" })
	wantIDs(t, checkRerun(r))
}

func TestHealthConfigHeavy(t *testing.T) {
	_, r := cfgRepo(t, `{"conduct": false, "gate": "make test", "heavy_checks": ["pytest", "webpack", "--heavy"]}`)
	now := time.Now()
	row := func(kind, what, cmd string, ago, dur time.Duration, ticket string) {
		r.activity(span{Start: now.Add(-ago - dur), End: now.Add(-ago), Kind: kind, Ticket: ticket, Who: ticket, What: what, Result: "pass", Note: cmd})
	}
	wantIDs(t, checkHeavy(r))                                                    // nothing ran yet: no evidence
	row("check", "a1", "pytest tests/", time.Hour, 8*time.Minute, "t1")          // heavy by a word, long: fine
	row("check", "a2", "gradle build", time.Hour, 6*time.Minute, "t1")           // long, no word
	row("check", "a3", "cd app && gradle build", time.Hour, 9*time.Minute, "t2") // the same word, longer
	row("check", "a4", "ruff check", time.Hour, time.Minute, "t1")               // quick
	row("check", "a5", "node big.js", 40*24*time.Hour, 20*time.Minute, "t1")     // older than 30 days
	row("check", "a6", "swarm run --heavy -- slowtool", time.Hour, 20*time.Minute, "t1")
	os.MkdirAll(r.p("jobs"), 0o755)
	job := func(name, script, typ string, heavy bool, dur time.Duration) {
		writeJSON(r.jobFile(name), Job{Name: name, Argv: []string{"bash", "-c", script}, Type: typ, Heavy: heavy,
			Started: now.Add(-dur - time.Hour), Ran: now.Add(-dur - time.Hour), Ended: now.Add(-time.Hour)})
	}
	job("j1", "make all", "", false, 7*time.Minute)
	job("j2", "devserver", jobDaemon, false, 3*time.Hour)
	job("j3", "bundle", "", true, 30*time.Minute)
	job("j4", "make test", "", false, time.Minute)

	fs := checkHeavy(r)
	wantIDs(t, fs, "unused-webpack", "slow-gradle", "slow-make")
	for _, f := range fs {
		if f.Severity != "info" {
			t.Fatalf("%s is %s, want info", f.ID, f.Severity)
		}
	}
	hasMsg(t, fs, "slow-gradle", "check a3 of t2 ran 9m")
	hasMsg(t, fs, "slow-gradle", "heavy_checks=pytest,webpack,--heavy,gradle")
	hasMsg(t, fs, "slow-make", "job j1")
	hasMsg(t, fs, "unused-webpack", `"webpack"`)
}

func TestHealthConfigAreas(t *testing.T) {
	d, r := cfgRepo(t, `{"conduct": false, "areas": {"ui": ["web/**", "nothing/**"], "docs": ["*.md"], "gone": ["old/"]}}`)
	write(t, filepath.Join(d, "web", "app.js"), "x")
	write(t, filepath.Join(d, "README.md"), "x")
	git(d, "add", "web", "README.md")
	git(d, "commit", "-q", "-m", "files")
	fs := checkAreas(r)
	wantIDs(t, fs, "gone:old/", "ui:nothing/**")
	hasMsg(t, fs, "ui:nothing/**", "matches no tracked file")
	_, r = cfgRepo(t, `{"conduct": false}`)
	wantIDs(t, checkAreas(r))
}

func TestHealthConfigEnv(t *testing.T) {
	_, r := cfgRepo(t, `{"conduct": false, "worktree_reset": "true"}`)
	reset := func(res string) {
		r.activity(span{Kind: "reset", Ticket: "t1", Who: "t1", What: "worktree_reset", Result: res})
	}
	reset("exit 1")
	reset("exit 1")
	wantIDs(t, checkEnvPath(r)) // two is not three
	reset("exit 2")
	fs := checkEnvPath(r)
	wantIDs(t, fs, "reset-failed")
	hasMsg(t, fs, "reset-failed", "last 3 runs")
	hasMsg(t, fs, "reset-failed", filepath.Join("runs", "t1", "reset.log"))
	reset("exit 0")
	wantIDs(t, checkEnvPath(r))
	reset("exit 1")
	reset("exit 1")
	wantIDs(t, checkEnvPath(r)) // a pass among the last three

	// command not found in the gate log, or in a failed check, when env sets no PATH.
	write(t, r.p("gate.log"), "running\nbash: line 1: pytest: command not found\n")
	fs = checkEnvPath(r)
	wantIDs(t, fs, "path")
	hasMsg(t, fs, "path", `"pytest"`)
	hasMsg(t, fs, "path", "the gate log")
	hasMsg(t, fs, "path", "swairm config env.PATH=")
	os.Remove(r.p("gate.log"))
	wantIDs(t, checkEnvPath(r))
	r.addTicket(&Ticket{ID: "t1", Title: "t1"}, false)
	r.update("t1", func(t *Ticket) error {
		t.CheckFails = []CheckRun{{At: time.Now(), Failed: []Result{{ID: "a1", Exit: 127, Tail: "bash: eslint: command not found"}}}}
		return nil
	})
	fs = checkEnvPath(r)
	wantIDs(t, fs, "path")
	hasMsg(t, fs, "path", "a failed check of t1")

	// With a PATH in env the same logs are not this check's business.
	_, r2 := cfgRepo(t, `{"conduct": false, "env": {"PATH": "/usr/bin:/bin"}}`)
	write(t, r2.p("gate.log"), "bash: pytest: command not found\n")
	wantIDs(t, checkEnvPath(r2))
}

func TestHealthConfigFlaky(t *testing.T) {
	_, r := cfgRepo(t, `{"conduct": false, "gate_rerun": {"good": {"run": "runner {tests}", "match": "^FAIL (\\S+)"}}}`)
	now := time.Now()
	gate := func(ago time.Duration, sha, res string) {
		r.activity(span{Start: now.Add(-ago - time.Minute), End: now.Add(-ago), Kind: "gate", Who: "gate", What: sha, Result: res})
	}
	r.addTicket(&Ticket{ID: "fix-1", Title: "Base is red", Brief: "The gate fails.\nLast lines:\nok a\nFAIL tests/test_x::t1\nFAIL tests/test_y::t2",
		Accept: Checks{{ID: "a1", Run: "runner 'tests/test_x::t1'"}}}, false)
	r.addTicket(&Ticket{ID: "fix-2", Title: "Base is red", Brief: "no names here",
		Accept: Checks{{ID: "a1", Run: "runner 'tests/test_z::it'\\''s' 'tests/b'"}}}, false)

	// red then green on the same code, nothing landed: flaky, naming the tests.
	gate(5*time.Hour, "aaa1111", "red, fix fix-1")
	gate(4*time.Hour, "aaa1111", "green")
	// red, a ticket landed, then green: a fix, not flaky.
	gate(3*time.Hour, "bbb2222", "red, fix fix-9")
	r.addTicket(&Ticket{ID: "land", Title: "land"}, false)
	r.update("land", func(t *Ticket) error { t.State, t.LandedAt = Landed, now.Add(-150*time.Minute); return nil })
	gate(2*time.Hour, "ccc3333", "green")
	// green then red is nothing; red twice then green names the fix ticket's checks.
	gate(100*time.Minute, "ddd4444", "red, fix fix-2")
	gate(90*time.Minute, "ddd4444", "green")

	fs := checkFlaky(r)
	wantIDs(t, fs, "aaa1111", "ddd4444")
	for _, f := range fs {
		if f.Severity != "info" {
			t.Fatalf("%s is %s, want info", f.ID, f.Severity)
		}
	}
	hasMsg(t, fs, "aaa1111", "failed: tests/test_x::t1, tests/test_y::t2")
	hasMsg(t, fs, "aaa1111", "no ticket landed between")
	hasMsg(t, fs, "ddd4444", "tests/test_z::it's, tests/b")

	// Without the red run's fix ticket the tests are not known; the finding stays.
	_, r = cfgRepo(t, `{"conduct": false}`)
	r.activity(span{Start: now.Add(-3 * time.Hour), End: now.Add(-2 * time.Hour), Kind: "gate", What: "eee5555", Result: "red, fix fix-7"})
	r.activity(span{Start: now.Add(-time.Hour), End: now.Add(-30 * time.Minute), Kind: "gate", What: "eee5555", Result: "green"})
	fs = checkFlaky(r)
	wantIDs(t, fs, "eee5555")
	hasMsg(t, fs, "eee5555", "not recorded")
}
