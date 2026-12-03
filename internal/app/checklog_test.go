package app

import (
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestBoardCheckTranscriptUpdatesAndFilters(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	page, script := string(boardHTML), ""
	for _, name := range []string{"withMsgs", "buildEntries", "txModel", "txFlat", "CheckStep"} {
		fn := regexp.MustCompile(`(?s)function ` + name + `\(.*?\n}\n`).FindString(page)
		if fn == "" {
			t.Fatalf("missing %s", name)
		}
		script += fn
	}
	script += `
const assert=require('node:assert/strict');
const TX={items:[],data:{checks:[{ts:2,log_run:'attempt-1',failed:[]}]},filter:'command',q:'',checkClosed:new Set(),name:'agent'};
const st={repo:'project'},esc=s=>String(s).replaceAll('<','&lt;'),fmtDur=n=>String(n);
TX.data.check_logs=[{id:'attempt-1',ts:1,commit:'abc',checks:[{id:'a1',text:'checks <text>',run:'echo <command>',log:'1.log',state:'running',output:'first'}]}];
let m=txModel();assert.equal(m.entries.length,1);assert.equal(txFlat(m).length,1);
assert.ok(CheckStep(m.entries[0]).includes('Running'));assert.ok(CheckStep(m.entries[0]).includes('&lt;command>'));
TX.q='second';assert.equal(txFlat(m).length,0);
TX.data.check_logs[0].checks[0].output='second';m=txModel();assert.equal(txFlat(m).length,1);
TX.filter='errors';assert.equal(txFlat(m).length,0);
TX.data.check_logs[0].checks[0].state='failed';TX.data.check_logs[0].checks[0].exit=3;
m=txModel();assert.equal(txFlat(m).length,1);assert.ok(CheckStep(m.entries[0]).includes('exit 3'));
TX.filter='messages';assert.equal(txFlat(m).length,0);
TX.data.checks.push({ts:0,failed:[{id:'old'}]});assert.equal(withMsgs([],[],TX.data.checks,TX.data.check_logs).length,2);
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("board checks: %v\n%s", err, out)
	}
}

func TestCheckTranscriptStreamsAndKeepsAttempts(t *testing.T) {
	d := newRepo(t, "")
	release := filepath.Join(t.TempDir(), "release")
	command := "echo first-output; echo stderr-output >&2; while [ ! -f " + shellQuote(release) + " ]; do sleep 0.05; done; echo last-output"
	sw(t, d, "", "ticket", "new", "--id", "c", "--title", "checks", "--accept", "streams :: "+command, "--accept", "fails :: echo failure-output >&2; exit 3", "--accept", "review by hand")
	sw(t, d, "", "start", "c")
	r, _ := openRepo(d)
	r.register()
	if err := os.MkdirAll(r.p("agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := Agent{Name: "builder-c-1", Ticket: "c", Role: "builder", Started: time.Now().Add(-time.Second)}
	if err := writeJSON(r.p("agents", a.Name+".json"), a); err != nil {
		t.Fatal(err)
	}
	head := rev(r.WorktreePath("c"), "HEAD")
	finished := make(chan int, 1)
	go func() { finished <- cmdChecks(&Env{Out: io.Discard}, r, []string{"c", head}) }()
	t.Cleanup(func() { os.WriteFile(release, nil, 0o644); <-finished })
	var live transcript
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		live, _ = r.transcript(a.Name, 999, "") // independent of the session's incremental cursor
		if len(live.CheckLogs) == 1 && strings.Contains(live.CheckLogs[0].Checks[0].Output, "stderr-output") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no live check output")
		}
	}
	checks := live.CheckLogs[0].Checks
	if checks[0].State != "running" || checks[0].Run != command || checks[1].State != "pending" || checks[2].State != "manual" {
		t.Fatalf("live checks: %+v", checks)
	}
	write(t, release, "")
	code := <-finished
	finished <- code // cleanup also waits, including on early failure
	if code != 0 {
		t.Fatalf("checks: exit %d", code)
	}
	before := r.agentCheckLogs(a)[0]
	if before.Checks[0].State != "passed" || before.Checks[1].State != "failed" || before.Checks[1].Exit != 3 {
		t.Fatalf("completed checks: %+v", before)
	}
	if !strings.Contains(before.Checks[0].Output, "last-output") || before.Checks[0].Ended < before.Checks[0].Started {
		t.Fatal("missing output or timing")
	}
	sw(t, d, "", "ticket", "set", "c", "accept.a1.run=echo replacement", "accept.a2.run=true")
	if cmdChecks(&Env{Out: io.Discard}, r, []string{"c", head}) != 0 {
		t.Fatal("retry failed")
	}
	runs := r.agentCheckLogs(a)
	if len(runs) != 2 || runs[0].ID != before.ID || runs[0].Checks[0].Output != before.Checks[0].Output || !strings.Contains(runs[1].Checks[0].Output, "replacement") {
		t.Fatalf("retry lost history: %+v", runs)
	}
	other := a
	other.Started = time.Now().Add(time.Second)
	if len(r.agentCheckLogs(other)) != 0 {
		t.Fatal("checks leaked into a later agent")
	}
	large := "start-of-full-log\n" + strings.Repeat("x", 70000) + "\nend-of-full-log"
	write(t, r.p("runs", "c", before.ID, before.Checks[0].Log), large)
	if c := r.agentCheckLogs(a)[0].Checks[0]; !c.Truncated || strings.Contains(c.Output, "start-of-full-log") || !strings.Contains(c.Output, "end-of-full-log") {
		t.Fatal("large log tail is not bounded")
	}
	h := boardHandler()
	query := url.Values{"repo": {r.Name()}, "name": {a.Name}, "run": {before.ID}, "check": {"0"}}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/agent/check-log?"+query.Encode(), nil))
	if w.Code != 200 || w.Body.String() != large {
		t.Fatalf("full log: %d, %d bytes", w.Code, w.Body.Len())
	}
	for _, invalid := range []string{"../", "unknown"} {
		query.Set("run", invalid)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/agent/check-log?"+query.Encode(), nil))
		if w.Code != 404 {
			t.Fatalf("invalid attempt %q: %d", invalid, w.Code)
		}
	}
}
