package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A rule's pattern picks the failed tests from a made-up log: the group, once each, in order; rules by name.
func TestFailedTestsByRule(t *testing.T) {
	log := "case a ok\n" +
		"BROKEN alpha/one - boom\n" +
		"BROKEN alpha/two\n" +
		"BROKEN alpha/one - again\n" +
		" \x1b[31mWRONG\x1b[39m  files/x.spec\n" +
		"some BROKEN line in the middle\n"
	rules := map[string]RerunRule{
		"b": {Match: `^\s*WRONG\s+(\S+)$`, Run: "chk {tests}"},
		"a": {Match: `^BROKEN (\S+)`, Run: "chk {tests}"},
		"c": {Match: `^NOPE (\S+)`, Run: "chk {tests}"},
		"d": {Run: "chk {tests}"},
		"e": {Match: `^BROKEN \S+`, Run: "chk {tests}"},
	}
	got := failedTestsByRule(rules, log)
	if len(got) != 2 || got[0].Rule != "a" || strings.Join(got[0].Tests, ",") != "alpha/one,alpha/two" ||
		got[1].Rule != "b" || strings.Join(got[1].Tests, ",") != "files/x.spec" {
		t.Fatalf("rules found %+v", got)
	}
}

// A red gate's fix ticket checks only the tests that failed, and no ticket may check with the gate itself.
func TestFixTicketRerunsOnlyFailures(t *testing.T) {
	d := newRepo(t, `{"gate": "echo 'BROKEN t/a - boom'; test ! -f bad.txt", "gate_at": "03:00",
	 "gate_rerun": {"mine": {"match": "^BROKEN (\\S+)", "run": "echo {tests}"}, "old": "echo {tests}"}}`)
	out, _ := sw(t, d, "", "status")
	must(t, `gate_rerun.old needs "match": a pattern with one group for a failed test in the gate log, e.g. "old": {"run": "<command with {tests}>", "match": "^FAILED (\\S+)"}`, out, 0)
	if strings.Contains(out, "gate_rerun.mine") {
		t.Fatalf("a usable rule was reported: %q", out)
	}
	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	write(t, filepath.Join(d, ".worktrees", "bad", "bad.txt"), "x\n")
	out, _ = sw(t, filepath.Join(d, ".worktrees", "bad"), "", "done")
	must(t, "LANDED bad", out, 0)
	out, c := sw(t, d, "", "gate")
	must(t, "fix-1", out, c)
	out, _ = sw(t, d, "", "ticket", "show", "fix-1")
	must(t, `"run": "echo 't/a'"`, out, 0)
	must(t, "rule mine", out, 0)
	gate := `echo 'BROKEN t/a - boom'; test ! -f bad.txt`
	if out, c := sw(t, d, "", "ticket", "new", "--id", "g", "--title", "g", "--accept", "all :: "+gate); c == 0 || !strings.Contains(out, "the whole suite") {
		t.Fatalf("a check that is the gate must be refused, got %d %q", c, out)
	}
	if out, c := sw(t, d, "", "ticket", "set", "fix-1", "accept.a1.run="+gate); c == 0 || !strings.Contains(out, "the whole suite") {
		t.Fatalf("setting a check to the gate must be refused, got %d %q", c, out)
	}
}

// No rule matching anything leaves the fix ticket the full gate; a plain-string rule is ignored.
func TestFixTicketNoRuleMatchIsFullGate(t *testing.T) {
	d := newRepo(t, `{"gate": "echo 'BROKEN t/a'; test ! -f bad.txt",
	 "gate_rerun": {"mine": {"match": "^NOPE (\\S+)", "run": "echo {tests}"}, "old": "echo {tests}"}}`)
	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	write(t, filepath.Join(d, ".worktrees", "bad", "bad.txt"), "x\n")
	sw(t, filepath.Join(d, ".worktrees", "bad"), "", "done")
	out, c := sw(t, d, "", "gate")
	must(t, "fix-1", out, c)
	out, _ = sw(t, d, "", "ticket", "show", "fix-1")
	must(t, "the full gate passes", out, 0)
}

// The default mode, schedule: a landing never starts the gate; it is due once after gate_at when landings are
// untested.
func TestGateDaily(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2030, 5, 10, h, m, 0, 0, time.Local) }
	gateDue := func(g GateState, gateAt string, now time.Time) bool {
		return gateDue(g, GateMode{Mode: "schedule", At: gateAt}, now, loadAvg{}, false)
	}
	landed := GateState{Since: []string{"a"}}
	if gateDue(GateState{}, "03:00", at(12, 0)) {
		t.Fatal("nothing landed: not due")
	}
	if gateDue(landed, "03:00", at(2, 59)) != true { // never ran: the previous day's 03:00 has passed
		t.Fatal("never run, landings untested: due")
	}
	ran := landed
	ran.Ran = at(3, 5)
	if gateDue(ran, "03:00", at(23, 0)) {
		t.Fatal("already ran after today's gate_at: not due again the same day")
	}
	if gateDue(ran, "03:00", at(3, 0).AddDate(0, 0, 1).Add(-time.Minute)) {
		t.Fatal("before tomorrow's gate_at: not due")
	}
	if !gateDue(ran, "03:00", at(3, 0).AddDate(0, 0, 1)) {
		t.Fatal("after tomorrow's gate_at: due")
	}
	off := landed
	off.Ran = at(3, 5).AddDate(0, 0, -3) // the machine was off for days
	if !gateDue(off, "03:00", at(9, 0)) {
		t.Fatal("a machine that was off at gate_at runs it at the next tick")
	}
	if gateDue(GateState{Ran: at(3, 5).AddDate(0, 0, -3)}, "03:00", at(9, 0)) {
		t.Fatal("nothing landed since the last run: not due")
	}
	if !gateDue(GateState{Since: []string{"a"}, Ran: at(1, 0)}, "bogus", at(9, 0)) {
		t.Fatal("a malformed gate_at falls back to the default")
	}

	// Landings, also the fix ticket's, never start the gate.
	d := newRepo(t, `{"gate": "test ! -f bad.txt", "gate_at": "03:00"}`)
	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	wt := filepath.Join(d, ".worktrees", "bad")
	write(t, filepath.Join(wt, "bad.txt"), "x\n")
	out, _ := sw(t, wt, "", "done")
	must(t, "LANDED bad", out, 0)
	if out, _ := sw(t, d, "", "jobs"); strings.Contains(out, "gate") {
		t.Fatalf("a landing started the gate: %q", out)
	}
	out, _ = sw(t, d, "", "status")
	must(t, "1 landed since last gate (gate daily at 03:00, or swairm gate)", out, 0)
}

// The other modes. idle: the machine is quiet and the last run is over an hour old, or it is over a day old on a
// machine that is never quiet or whose load cannot be read. every: that many landings. manual: never. None runs
// without landings since the last run.
func TestGateModesDue(t *testing.T) {
	now := time.Date(2030, 5, 10, 12, 0, 0, 0, time.Local)
	quiet, busy := loadAvg{L1: 4.9, Cores: 10}, loadAvg{L1: 5, Cores: 10}
	landed := func(n int, ran time.Duration) GateState {
		return GateState{Since: make([]string, n), Ran: now.Add(-ran)}
	}
	idle := GateMode{Mode: "idle", Load: 50}
	for _, c := range []struct {
		why  string
		g    GateState
		m    GateMode
		load loadAvg
		ok   bool
		want bool
	}{
		{"idle: quiet, last run two hours ago", landed(1, 2*time.Hour), idle, quiet, true, true},
		{"idle: quiet, but it ran ten minutes ago", landed(1, 10*time.Minute), idle, quiet, true, false},
		{"idle: load at the limit is not under it", landed(1, 2*time.Hour), idle, busy, true, false},
		{"idle: never quiet, a day since the last run", landed(1, 25*time.Hour), idle, busy, true, true},
		{"idle: load unreadable, two hours", landed(1, 2*time.Hour), idle, loadAvg{}, false, false},
		{"idle: load unreadable, a day", landed(1, 25*time.Hour), idle, loadAvg{}, false, true},
		{"idle: nothing landed", landed(0, 48*time.Hour), idle, quiet, true, false},
		{"every 3: two landed", landed(2, 48*time.Hour), GateMode{Mode: "every", Every: 3}, quiet, true, false},
		{"every 3: three landed", landed(3, time.Minute), GateMode{Mode: "every", Every: 3}, busy, true, true},
		{"manual: never by itself", landed(9, 48*time.Hour), GateMode{Mode: "manual"}, quiet, true, false},
	} {
		if got := gateDue(c.g, c.m, now, c.load, c.ok); got != c.want {
			t.Errorf("%s: due %v, want %v", c.why, got, c.want)
		}
	}
}

// swairm.json picks the mode and its value; a wrong mode is the default. The supervisor's pass starts the gate
// when the mode says, and status and a refused whole-suite check say when it runs.
func TestGateModeFromConfig(t *testing.T) {
	r := mustRepo(t, newRepo(t, `{"gate": "true", "gate_mode": "sometimes"}`))
	if m := r.gateMode(); m != (GateMode{Mode: "schedule", At: "03:00", Load: 50, Every: 5}) {
		t.Fatalf("defaults: %+v", m)
	}
	d := newRepo(t, `{"conduct": false, "gate": "true", "gate_mode": "every", "gate_every": 2}`)
	r = mustRepo(t, d)
	r.afterLanding("a")
	out, _ := sw(t, d, "", "status")
	must(t, "1 landed since last gate (gate every 2 landings, or swairm gate)", out, 0)
	r.gateByMode()
	if _, err := r.job("gate"); err == nil {
		t.Fatal("every 2: the gate started after one landing")
	}
	r.afterLanding("b")
	r.gateByMode()
	if _, err := r.job("gate"); err != nil {
		t.Fatalf("every 2: no gate job after two landings: %v", err)
	}
	if out, c := sw(t, d, "", "ticket", "new", "--id", "g", "--title", "g", "--accept", "all :: true"); c == 0 || !strings.Contains(out, "every 2 landings, or swairm gate") {
		t.Fatalf("a refused whole-suite check says when the gate runs, got %d %q", c, out)
	}

	d = newRepo(t, `{"conduct": false, "gate": "true", "gate_mode": "manual"}`)
	r = mustRepo(t, d)
	r.afterLanding("a")
	r.gateByMode()
	if _, err := r.job("gate"); err == nil {
		t.Fatal("manual: the gate started by itself")
	}
	out, _ = sw(t, d, "", "status")
	must(t, "(gate on request only: swairm gate)", out, 0)

	d = newRepo(t, `{"conduct": false, "gate": "true", "gate_mode": "idle", "gate_load": 30}`)
	r = mustRepo(t, d)
	r.afterLanding("a")
	t.Setenv("SWAIRM_LOAD", "999 999")
	r.gateUpdate(func(g *GateState) { g.Ran = time.Now().Add(-2 * time.Hour) })
	r.gateByMode()
	if _, err := r.job("gate"); err == nil {
		t.Fatal("idle: the gate started on a busy machine")
	}
	t.Setenv("SWAIRM_LOAD", "0 0")
	r.gateByMode()
	if _, err := r.job("gate"); err != nil {
		t.Fatalf("idle: no gate job on a quiet machine: %v", err)
	}
}

// A mode picked on the board is kept in the repository's state and holds until swairm.json's gate keys change:
// whichever was changed last is in force.
func TestGateModePickedHoldsUntilFileChanges(t *testing.T) {
	d := newRepo(t, `{"conduct": false, "gate": "true", "gate_at": "04:30"}`)
	r := mustRepo(t, d)
	if _, err := r.pickGateMode("often", "", 0, 0); err == nil {
		t.Fatal("an unknown mode was taken")
	}
	if _, err := r.pickGateMode("schedule", "25:00", 0, 0); err == nil {
		t.Fatal("a wrong time was taken")
	}
	m, err := r.pickGateMode("idle", "", 40, 0)
	if err != nil || m != (GateMode{Mode: "idle", At: "04:30", Load: 40, Every: 5}) {
		t.Fatalf("picked %+v %v", m, err)
	}
	if got := mustRepo(t, d).gateMode(); got != m {
		t.Fatalf("the pick is not in force after reopening: %+v", got)
	}
	r.afterLanding("a") // the gate's state is rewritten: the pick stays
	out, _ := sw(t, d, "", "status")
	must(t, "(gate when load is under 40%, or swairm gate)", out, 0)

	write(t, filepath.Join(d, "swairm.json"), `{"conduct": false, "gate": "true", "gate_at": "04:30", "gate_mode": "every"}`)
	if got := mustRepo(t, d).gateMode(); got.Mode != "every" {
		t.Fatalf("swairm.json changed after the pick, so it is in force: got %+v", got)
	}
	r = mustRepo(t, d)
	if m, _ := r.pickGateMode("every", "", 0, 0); m != r.cfgGateMode() || r.gateState().Picked != nil {
		t.Fatalf("picking what the file says keeps no pick: %+v %+v", m, r.gateState().Picked)
	}

	// swairm config says a pick is in force, and a gate setting written there drops it, even one that writes the
	// value already in effect.
	d = newRepo(t, `{"conduct": false, "gate": "true"}`)
	mustRepo(t, d).pickGateMode("manual", "", 0, 0)
	out, _ = sw(t, d, "", "config")
	must(t, "NOTE the gate runs on request only: picked on the board", out, 0)
	out, c := sw(t, d, "", "config", "gate_mode=schedule")
	must(t, "SET gate_mode", out, c)
	if got := mustRepo(t, d).gateMode(); got.Mode != "schedule" {
		t.Fatalf("after swairm config gate_mode=schedule: %+v", got)
	}
	if out, _ := sw(t, d, "", "config", "gate_mode"); strings.Contains(out, "NOTE the gate runs") {
		t.Fatalf("the pick is gone, yet the listing names it: %s", out)
	}
}

// A long red spell names its landings in one short line: the fix ticket's title and the status line stay readable.
func TestFewIDs(t *testing.T) {
	for want, ids := range map[string][]string{
		"an unknown landing": nil,
		"a":                  {"a"},
		"a,b,c,d":            {"a", "b", "c", "d"},
		"a,b,c and 397 more": append([]string{"a", "b", "c"}, make([]string, 397)...),
	} {
		if got := fewIDs(ids); got != want {
			t.Errorf("fewIDs(%d ids) = %q, want %q", len(ids), got, want)
		}
	}
}

// A numbered ticket never takes an id an imported plan holds: the gate's fix ticket skips the plan's fix-1 and
// fix-2, ticket new skips its t-1. Only a ticket carrying the gate run's mark is the base's fix, never an old
// ticket a gate.json names. A fix ticket that could not be filed is never called filed.
func TestGateFixTicketNeverReusesAnID(t *testing.T) {
	d := newRepo(t, `{"gate": "test ! -f bad.txt", "gate_at": "03:00"}`)
	r, _ := openRepo(d)
	plan := filepath.Join(t.TempDir(), "plan.json")
	write(t, plan, `{"tasks":[{"id":"fix-1","title":"an old plan ticket","state":"landed"},{"id":"fix-2","title":"another","state":"hold","hold_reason":"later"},{"id":"t-1","title":"plan t-1","state":"hold","hold_reason":"later"}]}`)
	out, c := sw(t, d, "", "ticket", "import", plan)
	must(t, "IMPORTED 3", out, c)
	out, c = sw(t, d, "", "ticket", "new", "--title", "no id given")
	must(t, "NEW t-2", out, c)

	// A gate.json written before fix_filed, naming the plan's landed fix-1: the red base is not handled.
	writeJSON(r.p("gate.json"), GateState{State: "red", FixTicket: "fix-1", Suspects: []string{"x"}})
	out, _ = sw(t, d, "", "status")
	must(t, "RED since x (no fix ticket: the next gate run files one)", out, 0)

	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	wt := filepath.Join(d, ".worktrees", "bad")
	write(t, filepath.Join(wt, "bad.txt"), "x\n")
	out, c = sw(t, wt, "", "done")
	must(t, "LANDED bad", out, c)
	out, c = sw(t, d, "", "gate")
	must(t, "Fix ticket fix-3.", out, c)
	out, _ = sw(t, d, "", "ticket", "show", "fix-1")
	must(t, "an old plan ticket", out, 0)
	out, _ = sw(t, d, "", "status")
	must(t, "RED since bad (fix ticket fix-3)", out, 0)

	// A definition imported over it keeps it the fix only if it keeps the gate's mark; its title says nothing.
	fx, _ := r.load("fix-3")
	if fx.GateRun == "" {
		t.Fatal("the gate's fix ticket has no gate_run")
	}
	write(t, plan, fmt.Sprintf(`{"id":"fix-3","title":"a narrower fix","gate_run":%q}`, fx.GateRun))
	sw(t, d, "", "ticket", "import", "--replace", plan)
	out, _ = sw(t, d, "", "status")
	must(t, "(fix ticket fix-3)", out, 0)
	write(t, plan, `{"id":"fix-3","title":"Base is red: other work"}`)
	sw(t, d, "", "ticket", "import", "--replace", plan)
	out, _ = sw(t, d, "", "status")
	must(t, "(no fix ticket: the next gate run files one)", out, 0)

	// So the next red run files another, and that filing fails: the gate says so, to everyone, and names no
	// ticket; the run after files one.
	tickets := r.p("tickets")
	os.Chmod(tickets, 0o555)
	t.Cleanup(func() { os.Chmod(tickets, 0o755) })
	out, c = sw(t, d, "", "gate")
	must(t, "NO FIX TICKET: filing it failed", out, c)
	if strings.Contains(out, "Fix ticket fix-") {
		t.Fatalf("a fix ticket that was not filed is named:\n%s", out)
	}
	var sent strings.Builder
	for _, f := range listJSON(r.p("msgs")) {
		sent.WriteString(readFile(f))
	}
	must(t, "Its fix ticket could not be filed", sent.String(), 0)
	if strings.Contains(sent.String(), "fix-4 is filed") {
		t.Fatalf("a fix ticket that was not filed was announced:\n%s", sent.String())
	}
	out, _ = sw(t, d, "", "status")
	must(t, "(no fix ticket: the next gate run files one)", out, 0)
	os.Chmod(tickets, 0o755)
	out, c = sw(t, d, "", "gate")
	must(t, "Fix ticket fix-5.", out, c)
}
