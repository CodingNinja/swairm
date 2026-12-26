package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// partBoard is this machine's board, asked as its page asks.
type partBoard struct {
	t   *testing.T
	url string
}

func boardOf(t *testing.T) *partBoard {
	srv := httptest.NewServer(boardHandler())
	t.Cleanup(srv.Close)
	return &partBoard{t, srv.URL}
}

func (b *partBoard) call(method, path string, body any) (int, string) {
	b.t.Helper()
	var rd io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, b.url+path, rd)
	req.Header.Set("X-Swairm", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

func (b *partBoard) state(repo string) (boardState, map[string]boardTicket) {
	b.t.Helper()
	_, out := b.call("GET", "/api/state?repo="+url.QueryEscape(repo), nil)
	var st boardState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		b.t.Fatal(err)
	}
	by := map[string]boardTicket{}
	for _, t := range st.Tickets {
		by[t.ID] = t
	}
	return st, by
}

// agentOn records an agent that runs on the second machine, with a transcript there.
func (x *partPair) agentOn(name, ticket, says string) {
	x.t.Helper()
	log := x.rt.p("agents", name+".log")
	line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"id": "m1", "role": "assistant",
		"content": []any{map[string]string{"type": "text", "text": says}}}})
	write(x.t, log, string(line)+"\n")
	writeJSON(x.rt.p("agents", name+".json"), Agent{Name: name, Role: "builder", Ticket: ticket, Pid: os.Getpid(), Started: time.Now(), Context: 4200, Tokens: 9000, Log: log})
}

// landThere builds a ticket on the second machine until it has landed on the line there.
func (x *partPair) landThere(id string) {
	x.t.Helper()
	must(x.t, "STARTED "+id, x.run("", "start", id), 0)
	wt := filepath.Join(x.there, ".worktrees", id)
	write(x.t, filepath.Join(wt, id+".txt"), id+"\n")
	x.runIn(wt, "", "save", "wrote it")
	must(x.t, "LANDED "+id, x.runIn(wt, "", "done", "made it"), 0)
}

func TestBoardShowsPart(t *testing.T) {
	x := partOn(t, "mini-s", "showproj", []string{"a", "b", "c", "d"}, []string{"kept"})
	x.r.register()
	b := boardOf(t)

	// Before the machine was seen: away, and nothing is made up.
	st, by := b.state("showproj")
	if a := by["a"]; a.State != Away || a.On != "mini-s" || a.There != "" {
		t.Fatalf("not seen yet: %+v", a)
	}
	if len(st.Parts) != 1 || !st.Parts[0].Seen.IsZero() || st.Parts[0].Count[Away] != 4 {
		t.Fatalf("not seen yet: %+v", st.Parts)
	}

	x.landThere("a")
	must(t, "STARTED b", x.run("", "start", "b"), 0)
	must(t, "SET", x.run("", "ticket", "set", "c", "state=hold", "reason=later"), 0)
	x.agentOn("builder-b-1", "b", "on it")
	git(x.d, "commit", "-q", "--allow-empty", "-m", "here meanwhile")
	git(x.d, "commit", "-q", "--allow-empty", "-m", "and again")
	mark := x.followed()
	forget(x.r)

	st, by = b.state("showproj")
	for id, there := range map[string]string{"a": Landed, "b": Building, "c": Hold, "d": "ready"} {
		if got := by[id]; got.State != Away || got.On != "mini-s" || got.There != there || !got.LandedAt.IsZero() {
			t.Fatalf("%s should be %s there: %+v", id, there, got)
		}
	}
	if k := by["kept"]; k.State != "ready" || k.On != "" || k.There != "" {
		t.Fatalf("built here: %+v", k)
	}
	if got := by["b"]; got.Agent != "builder-b-1@mini-s" || got.Context != 4200 || got.Tokens != 9000 || got.Heard == "" || got.Stale ||
		len(got.Runs) != 1 || got.Runs[0].How != "live" || !slices.Equal(got.Agents, []string{"builder-b-1@mini-s"}) {
		t.Fatalf("its builder there: %+v", got)
	}
	if len(st.Agents) != 1 || st.Agents[0].Name != "builder-b-1@mini-s" || st.Agents[0].On != "mini-s" || st.Agents[0].Ticket != "b" || st.Agents[0].Log != "" {
		t.Fatalf("the agents there: %+v", st.Agents)
	}
	if len(st.Parts) != 1 {
		t.Fatalf("one part: %+v", st.Parts)
	}
	p := st.Parts[0]
	if p.On != "mini-s" || p.State != partOut || p.N != 4 || p.Count[Landed] != 1 || p.Count[Building] != 1 || p.Count[Hold] != 1 || p.Count["ready"] != 1 {
		t.Fatalf("the part: %+v", p)
	}
	if p.Line == nil || *p.Line != 1 || p.Base == nil || *p.Base != 2 {
		t.Fatalf("one commit on its line, two on the base: %v %v", p.Line, p.Base)
	}
	if !p.Seen.Equal(mark.Seen) || p.Err != "" {
		t.Fatalf("when it last answered: %+v", p)
	}
	i := slices.IndexFunc(st.Machines, func(m boardMachine) bool { return m.Name == "mini-s" })
	if i < 0 || len(st.Machines[i].Parts) != 1 || st.Machines[i].Parts[0].Project != "showproj" || st.Machines[i].Parts[0].N != 4 {
		t.Fatalf("the header's machines: %+v", st.Machines)
	}

	// The machine is off: the last state stays, with since when, and its builder is not called stuck for it.
	x.stop()
	x.follow()
	forget(x.r)
	st, by = b.state("showproj")
	if p = st.Parts[0]; p.Err == "" || !p.Seen.Equal(mark.Seen) || p.Count[Building] != 1 || by["a"].There != Landed || by["b"].Stale || len(st.Agents) != 1 {
		t.Fatalf("while it is off: %+v %+v", p, by["b"])
	}

	// It is home: it waits for its merge ticket, and its agents are gone.
	x.mark(func(p *partMark) { p.State, p.Merge = partHome, "kept" })
	forget(x.r)
	if st, _ = b.state("showproj"); st.Parts[0].State != partHome || st.Parts[0].Merge != "kept" || len(st.Agents) != 0 {
		t.Fatalf("home: %+v %+v", st.Parts, st.Agents)
	}
}

func TestBoardActsOnAnAwayTicketThere(t *testing.T) {
	x := partOn(t, "mini-t", "actproj", []string{"a", "b"}, []string{"home"})
	x.r.register()
	x.agentOn("builder-a-1", "a", "hello from there")
	x.followed()
	b := boardOf(t)
	post := func(want int, path string, body any) string {
		t.Helper()
		c, out := b.call("POST", path, body)
		if c != want {
			t.Fatalf("%s %v: %d %s", path, body, c, out)
		}
		return out
	}
	act := func(repo, id, act, text string) string {
		t.Helper()
		return post(200, "/api/ticket/act", map[string]string{"repo": repo, "id": id, "act": act, "text": text})
	}
	sheet := func(repo, id string) string {
		t.Helper()
		c, out := b.call("GET", "/api/ticket?repo="+url.QueryEscape(repo)+"&id="+url.QueryEscape(id), nil)
		if c != 200 {
			t.Fatalf("sheet of %s: %d %s", id, c, out)
		}
		return out
	}

	// Hold and release, from the project's own view and from All projects: done there, shown here at once.
	act("actproj", "a", "hold", "wait for the design")
	if h := mustLoad(t, x.rt, "a"); h.State != Hold || h.HoldReason != "wait for the design" {
		t.Fatalf("held there: %+v", h.Live)
	}
	if _, by := b.state("actproj"); by["a"].State != Away || by["a"].There != Hold {
		t.Fatalf("and shown here: %+v", by["a"])
	}
	act(allRepos, "actproj/a", "release", "")
	if h := mustLoad(t, x.rt, "a"); h.State == Hold { // its builder still runs: it builds on
		t.Fatalf("released there: %+v", h.Live)
	}
	if h := mustLoad(t, x.r, "a"); h.State != Away || h.On != "mini-t" {
		t.Fatalf("still away here: %+v", h.Live)
	}

	// Another site's page cannot post through this board: it cannot send the header.
	resp, err := http.Post(b.url+"/api/ticket/act", "text/plain", strings.NewReader(`{"repo":"actproj","id":"a","act":"hold","text":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || mustLoad(t, x.rt, "a").State == Hold {
		t.Fatalf("without the header: %d", resp.StatusCode)
	}

	// An edit and a message.
	post(200, "/api/ticket/edit", map[string]any{"repo": "actproj", "id": "b", "set": map[string]string{"title": "edited", "brief": "the brief there"}})
	if there, here := mustLoad(t, x.rt, "b"), mustLoad(t, x.r, "b"); there.Title != "edited" || here.Title != "edited" || here.State != Away {
		t.Fatalf("edited there %q, here %q", there.Title, here.Title)
	}
	act("actproj", "b", "msg", "look at the edge case")
	if ms, _ := x.rt.unread("b"); len(ms) != 1 || ms[0].Text != "look at the edge case" {
		t.Fatalf("the message is there: %+v", ms)
	}
	if ms, _ := x.r.unread("b"); len(ms) != 0 {
		t.Fatalf("and not here: %+v", ms)
	}
	if c, out := b.call("POST", "/api/ticket/act", map[string]string{"repo": "actproj", "id": "a", "act": "priority", "text": "9"}); c != 409 || !strings.Contains(out, "priority is 1, 2 or 3") {
		t.Fatalf("its refusal is passed on: %d %s", c, out)
	}

	// The sheet and the transcript are the ones there.
	x.rt.update("b", func(t *Ticket) error { t.Brief = "only there"; return nil })
	if out := sheet("actproj", "b"); !strings.Contains(out, "only there") {
		t.Fatalf("the sheet: %s", out)
	}
	if out := sheet(allRepos, "actproj/b"); !strings.Contains(out, "only there") {
		t.Fatalf("the sheet under All: %s", out)
	}
	for _, q := range []string{"repo=actproj&name=builder-a-1@mini-t", "repo=*&name=actproj/builder-a-1@mini-t"} {
		for _, p := range []string{"/api/agent?", "/api/agent/log?"} {
			if c, out := b.call("GET", p+q, nil); c != 200 || !strings.Contains(out, "hello from there") {
				t.Fatalf("%s%s: %d %s", p, q, c, out)
			}
		}
	}

	// A ticket and an agent here are this machine's.
	act("actproj", "home", "hold", "not now")
	if h := mustLoad(t, x.r, "home"); h.State != Hold || fileExists(x.rt.ticketFile("home")) {
		t.Fatalf("held here: %+v", h.Live)
	}
	x.r.update("home", func(t *Ticket) error { t.Brief = "only here"; return nil })
	if out := sheet("actproj", "home"); !strings.Contains(out, "only here") {
		t.Fatalf("the sheet: %s", out)
	}
	log := x.r.p("agents", "builder-a-1.log") // the name one there has too
	write(t, log, "a log here\n")
	writeJSON(x.r.p("agents", "builder-a-1.json"), Agent{Name: "builder-a-1", Role: "builder", Ticket: "home", Started: time.Now(), Ended: time.Now(), Log: log})
	if c, out := b.call("GET", "/api/agent/log?repo=actproj&name=builder-a-1", nil); c != 200 || out != "a log here\n" {
		t.Fatalf("the agent here: %d %s", c, out)
	}

	// Bring home runs swairm send here as the owner and says what it printed.
	stub := filepath.Join(t.TempDir(), "stub")
	write(t, stub, "#!/bin/sh\necho \"RAN $* as $SWAIRM_AS\"\ntest ! -f \"$0.fail\"\n")
	os.Chmod(stub, 0o755)
	self := os.Getenv("SWAIRM_SELF")
	os.Setenv("SWAIRM_SELF", stub)
	defer os.Setenv("SWAIRM_SELF", self)
	home := map[string]string{"repo": "actproj", "machine": "mini-t"}
	if out := post(200, "/api/machine/home", home); !strings.Contains(out, "RAN send here mini-t as human") {
		t.Fatalf("bring home: %s", out)
	}
	write(t, stub+".fail", "")
	if out := post(409, "/api/machine/home", home); !strings.Contains(out, "RAN send here mini-t") {
		t.Fatalf("a refusal is shown: %s", out)
	}
	post(409, "/api/machine/home", map[string]string{"repo": "actproj", "machine": "another"})
	os.Setenv("SWAIRM_SELF", self)

	// The machine is off: an action says so and changes nothing, the sheet is the copy here.
	x.followed()
	was := mustRead(t, x.r.ticketFile("a"))
	x.stop()
	if out := post(502, "/api/ticket/act", map[string]string{"repo": "actproj", "id": "a", "act": "hold", "text": "x"}); !strings.Contains(out, "mini-t, which has a, does not answer") {
		t.Fatalf("while it is off: %s", out)
	}
	if !bytes.Equal(was, mustRead(t, x.r.ticketFile("a"))) {
		t.Fatal("the ticket here was changed")
	}
	if c, _ := b.call("GET", "/api/agent?repo=actproj&name=builder-a-1@mini-t", nil); c != 502 {
		t.Fatalf("a transcript there: %d", c)
	}
	if out := sheet("actproj", "b"); !strings.Contains(out, "only there") {
		t.Fatalf("the copy here, as last seen: %s", out)
	}
	act("actproj", "home", "release", "")
}

func TestBoardCountsAPartRight(t *testing.T) {
	x := partOn(t, "mini-u", "countproj", []string{"a", "b", "c"}, []string{"kept", "done"})
	x.r.register()
	for _, r := range []*Repo{x.r, x.rt} {
		for _, id := range []string{"a", "b", "c", "kept", "done"} {
			r.update(id, func(t *Ticket) error { t.Epic = "web"; return nil })
		}
	}
	x.r.update("done", func(t *Ticket) error { t.State, t.LandedAt = Landed, time.Now(); return nil })
	x.landThere("a")
	must(t, "STARTED b", x.run("", "start", "b"), 0)
	x.agentOn("builder-b-1", "b", "on it")
	x.followed()
	x.mark(func(p *partMark) { p.Merge = "kept" })
	b := boardOf(t)

	one, by := b.state("countproj")
	all, byAll := b.state(allRepos)
	landed := func(ts map[string]boardTicket) (n, there int) {
		for _, t := range ts {
			if !strings.HasSuffix(t.Epic, "web") {
				continue
			}
			if t.State == Landed || !t.LandedAt.IsZero() {
				n++
			}
			if t.There == Landed {
				there++
			}
		}
		return n, there
	}
	for name, ts := range map[string]map[string]boardTicket{"the project": by, "All": byAll} {
		if n, there := landed(ts); n != 1 || there != 1 {
			t.Fatalf("%s: the feature has 1 landed and 1 landed there, got %d and %d", name, n, there)
		}
	}
	for id, bt := range by {
		if a := byAll["countproj/"+id]; a.State != bt.State || a.On != bt.On || a.There != bt.There {
			t.Fatalf("%s under All: %+v, in its project: %+v", id, a, bt)
		}
	}
	if a := byAll["countproj/b"]; a.Agent != "countproj/builder-b-1@mini-u" || len(all.Agents) != 1 || all.Agents[0].On != "mini-u" || all.Agents[0].Name != a.Agent {
		t.Fatalf("its builder under All: %+v %+v", a, all.Agents)
	}
	if len(all.Parts) != 1 || all.Parts[0].Repo != "countproj" || all.Parts[0].Merge != "countproj/kept" {
		t.Fatalf("the parts under All: %+v", all.Parts)
	}
	p, q := one.Parts[0], all.Parts[0]
	q.Repo, q.Merge = "", p.Merge
	pj, _ := json.Marshal(p)
	qj, _ := json.Marshal(q)
	if string(pj) != string(qj) || p.Count[Landed] != 1 {
		t.Fatalf("under All it is the same part:\n%s\n%s", pj, qj)
	}

	_, out := b.call("GET", "/api/projects", nil)
	var ps []project
	json.Unmarshal([]byte(out), &ps)
	i := slices.IndexFunc(ps, func(p project) bool { return p.Name == "countproj" })
	if i < 0 || ps[i].Landed != 1 || ps[i].Building != 1 || ps[i].Ready != 2 || ps[i].Total != 5 || !slices.Equal(ps[i].Parts, []string{"mini-u"}) {
		t.Fatalf("the project menu: %s", out)
	}
}
