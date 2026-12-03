package app

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The token log has a row for each running agent at each reading of the plan's usage, with the plan's numbers and
// the tickets building, and a last row for a run as it ends; runs that ended before the log began are written when
// it is created; swairm tokens prints it, and with --runs one row per run.
func TestTokenLogHasARowPerRunAtEachReading(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir()) // a machine of its own: only this test's repositories are registered
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "tk", "--title", "the token ticket", "--type", "bug", "--labels", "ui,tests")
	out, c := sw(t, d, "", "start", "tk")
	must(t, "tk", out, c)
	r, _ := openRepo(d)
	os.MkdirAll(r.p("agents"), 0o755)
	save := func(a Agent) { writeJSON(r.p("agents", a.Name+".json"), a) }
	t0 := time.Now().Add(-time.Hour)
	save(Agent{Name: "builder-tk-1", Role: "builder", Ticket: "tk", Started: t0, Ended: t0.Add(20 * time.Minute), Tokens: 150000, Context: 180000, Exit: 143, Stopped: true})
	save(Agent{Name: "reviewer-tk-2", Role: "reviewer", Ticket: "tk", Started: t0.Add(21 * time.Minute), Ended: t0.Add(25 * time.Minute), Tokens: 9000, Cost: 0.25, Result: "bounced"})
	live := Agent{Name: "builder-tk-3", Role: "builder", Ticket: "tk", Model: "m-1", Pid: os.Getpid(), Started: t0.Add(30 * time.Minute), Tokens: 40000, Turns: 12, Context: 60000, Exit: -1}
	save(live)
	plan := func(q *planQuota) {
		quotaMu.Lock()
		quotaNow = q
		quotaMu.Unlock()
	}
	defer plan(nil)

	read := func(args ...string) []map[string]string {
		t.Helper()
		out, c := sw(t, d, "", append([]string{"tokens"}, args...)...)
		recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
		if c != 0 || err != nil || len(recs) == 0 || strings.Join(recs[0], ",") != "repo,"+strings.Join(tokenHeader, ",") {
			t.Fatalf("not a CSV with the header (exit %d, %v):\n%s", c, err, out)
		}
		var rows []map[string]string
		for _, rec := range recs[1:] {
			row := map[string]string{}
			for i, k := range recs[0] {
				row[k] = rec[i]
			}
			rows = append(rows, row)
		}
		return rows
	}
	is := func(row map[string]string, want ...string) {
		t.Helper()
		for i := 0; i < len(want); i += 2 {
			if row[want[i]] != want[i+1] {
				t.Errorf("%s %s: %s is %q, want %q", row["agent"], row["state"], want[i], row[want[i]], want[i+1])
			}
		}
	}

	// The first reading creates the log: the two runs that ended before it, then the running one with the reading.
	plan(&planQuota{Week: &quotaWindow{Used: 41}, Session: &quotaWindow{Used: 12.5}})
	logTokens(time.Now())
	rows := read()
	if len(rows) != 3 {
		t.Fatalf("after the first reading: %d rows, want 3: %v", len(rows), rows)
	}
	is(rows[0], "agent", "builder-tk-1", "state", "ended", "run", "1", "tokens", "150000", "context", "180000", "minutes", "20.0",
		"result", "exit 143, stopped by swairm", "week_pct", "", "agents", "", "title", "the token ticket", "repo", filepath.Base(d))
	is(rows[1], "agent", "reviewer-tk-2", "role", "reviewer", "run", "1", "cost_usd", "0.2500", "note", "bounced", "result", "exit 0")
	is(rows[2], "agent", "builder-tk-3", "state", "running", "run", "2", "model", "m-1", "tokens", "40000", "turns", "12", "result", "",
		"week_pct", "41", "session_pct", "12.5", "agents", "1", "building", "1", "building_ids", "tk",
		"ticket", "tk", "type", "bug", "labels", "ui tests", "ticket_state", "building")

	// A reading the plan could not be read at still has the run, without the plan's numbers.
	live.Tokens, live.Turns = 70000, 20
	save(live)
	plan(&planQuota{Week: &quotaWindow{Used: 41}, Err: "Anthropic could not be reached"})
	logTokens(time.Now())
	if rows = read(); len(rows) != 4 {
		t.Fatalf("after the second reading: %d rows, want 4", len(rows))
	}
	is(rows[3], "agent", "builder-tk-3", "state", "running", "tokens", "70000", "week_pct", "", "session_pct", "", "agents", "1", "building_ids", "tk")

	// The run ends: one last row, with how it ended and no reading.
	live.Ended, live.Exit, live.Result = time.Now(), 0, "LANDED tk"
	save(live)
	r.tokenEnded(&live)
	logTokens(time.Now()) // nothing runs: no row
	if rows = read(); len(rows) != 5 {
		t.Fatalf("after the run ended: %d rows, want 5", len(rows))
	}
	is(rows[4], "agent", "builder-tk-3", "state", "ended", "run", "2", "tokens", "70000", "result", "exit 0", "note", "LANDED tk", "agents", "", "building", "")

	// --runs: each run's last row.
	if rows = read("--runs"); len(rows) != 3 {
		t.Fatalf("--runs: %d rows, want one for each of the 3 runs: %v", len(rows), rows)
	}
	is(rows[0], "agent", "builder-tk-1", "tokens", "150000")
	is(rows[2], "agent", "builder-tk-3", "state", "ended", "tokens", "70000")
	if rows = read("--since", "10m", "--all"); len(rows) != 3 {
		t.Errorf("--since 10m --all: %d rows, want the 3 written now", len(rows))
	}
	out, c = sw(t, d, "", "tokens", "--nope")
	must(t, "usage: swairm tokens", out, c)

	// A log created by a run that ends has that run once.
	d2 := newRepo(t, "")
	r2, _ := openRepo(d2)
	os.MkdirAll(r2.p("agents"), 0o755)
	one := Agent{Name: "coordinator-1", Role: "coordinator", Started: t0, Ended: time.Now(), Tokens: 5}
	writeJSON(r2.p("agents", one.Name+".json"), one)
	r2.tokenEnded(&one)
	b, _ := os.ReadFile(r2.p("tokens.csv"))
	if n := strings.Count(string(b), "coordinator-1"); n != 1 || !strings.HasPrefix(string(b), "time,state,") {
		t.Errorf("a log created by an ended run has it %d times:\n%s", n, b)
	}
	// A repository that never ran an agent gets no log.
	d3 := newRepo(t, "")
	sw(t, d3, "", "ticket", "new", "--id", "x", "--title", "x")
	logTokens(time.Now())
	r3, _ := openRepo(d3)
	if _, err := os.Stat(r3.p("tokens.csv")); err == nil {
		t.Error("a repository with no agents got a token log")
	}
}

// An agent's record has the model its stream names and how many replies its tokens were counted from.
func TestAgentRecordHasModelAndTurns(t *testing.T) {
	log := filepath.Join(t.TempDir(), "a.log")
	msg := func(id string) string {
		return `{"type":"assistant","message":{"id":"` + id + `","usage":{"input_tokens":10,"output_tokens":1}}}` + "\n"
	}
	write(t, log, `{"type":"system","subtype":"hook_started","model":"not-this"}`+"\n"+`{"type":"system","subtype":"init","model":"model-x"}`+"\n"+msg("m1")+msg("m1")+msg("m2"))
	x := &running{a: &Agent{Name: "builder-1", Model: "as-started", Log: log}}
	x.readLog()
	if x.a.Model != "model-x" || x.a.Turns != 2 {
		t.Fatalf("model %q, %d turns; want model-x and 2", x.a.Model, x.a.Turns)
	}
}
