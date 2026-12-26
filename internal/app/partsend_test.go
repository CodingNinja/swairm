package app

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// checkout is where a project that is sent to the machine lands.
func (m *otherMachine) checkout(name string) string {
	return filepath.Join(m.userHome, "swairm-projects", name)
}

// run is one swairm command on the other machine, in dir.
func (m *otherMachine) run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(os.Getenv("SWAIRM_SELF"), args...)
	c.Dir, c.Env = dir, m.env
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v there: %v\n%s", args, err, out)
	}
	return string(out)
}

func newTicket(t *testing.T, d, id string, more ...string) {
	t.Helper()
	if i := slices.Index(more, "--epic"); i >= 0 {
		sw(t, d, "", "epic", "new", more[i+1], "--brief", "what "+more[i+1]+" is") // refused when it is there already
	}
	out, c := sw(t, d, "", append([]string{"ticket", "new", "--id", id, "--title", "ticket " + id}, more...)...)
	must(t, "NEW "+id, out, c)
}

func TestPartIsSent(t *testing.T) {
	m := pairedMachine(t, "part-a")
	// Its init fails there, so no agent starts: what is sent is looked at as it arrived.
	d := namedRepo(t, "partproj", `{"conduct": false, "lanes": 3, "init": "echo NEEDS YOU; exit 1"}`)
	r := mustRepo(t, d)
	r.conductOn(3)
	out, c := sw(t, d, "", "epic", "new", "f", "--title", "The feature", "--brief", "What it is")
	must(t, "f", out, c)
	newTicket(t, d, "done")
	r.update("done", func(t *Ticket) error { t.State, t.Commit = Landed, rev(d, "main"); return nil })
	newTicket(t, d, "older")
	r.update("older", func(t *Ticket) error { t.State = Landed; return nil })
	newTicket(t, d, "dep")
	newTicket(t, d, "a", "--epic", "f", "--deps", "done")
	newTicket(t, d, "b", "--epic", "f", "--deps", "dep")
	newTicket(t, d, "h", "--epic", "f")
	sw(t, d, "", "ticket", "set", "h", "state=hold", "reason=needs a key")
	newTicket(t, d, "other", "--deps", "b")
	newTicket(t, d, "free")
	sw(t, d, "a", "ask", "human", "Which colour?")
	sw(t, d, "free", "ask", "human", "Which size?")
	sw(t, d, "main", "msg", "a", "read already")
	sw(t, d, "a", "inbox")
	sw(t, d, "main", "msg", "a", "not read yet")
	sw(t, d, "main", "msg", "free", "stays here")
	git(d, "worktree", "add", "--quiet", "-b", "swarm/b", r.WorktreePath("b"), "main")
	if busy := r.claimFiles("b", []string{"b.txt"}); len(busy) > 0 {
		t.Fatal(busy)
	}
	fork := rev(d, "main")

	out, _ = sw(t, d, "", "send", "part-a", "epic:f")
	must(t, "SENT part of partproj to part-a: 4 tickets (epic:f); it builds them on a line of its own with 3 lanes. Back: swairm send here", out, 0)
	must(t, "INIT FAILED on part-a", out, 0)

	// Here its tickets are away and nothing else is.
	for _, id := range []string{"a", "b", "dep", "h"} {
		if x := mustLoad(t, r, id); x.State != Away || x.On != "part-a" {
			t.Fatalf("%s should be away on part-a: %+v", id, x.Live)
		}
	}
	p, ok := r.part("part-a")
	if !ok || p.State != partOut || p.Fork != fork || p.Block != 10000 || !slices.Equal(p.Tickets, []string{"a", "b", "dep", "h"}) || p.Was["h"] != Hold {
		t.Fatalf("its record: %+v", p)
	}
	if fileExists(r.WorktreePath("b")) || rev(d, "swarm/b") == "" || r.owner("b.txt", "x") != "" {
		t.Fatal("its worktree should be retired and its locks dropped, its branch kept")
	}
	if _, away := r.away(); away || r.paused() {
		t.Fatal("the rest of the project is built here")
	}
	if !strings.Contains(readFile(r.p("events.log")), "SENT part to part-a: 4 tickets (epic:f)") {
		t.Fatal("no event says it went")
	}
	out, c = sw(t, d, "", "start", "free")
	must(t, "STARTED free", out, c)
	out, c = sw(t, d, "", "start", "other")
	must(t, "WAITING other needs b", out, c)

	// There they are as they were, with what their builders need to know and nothing else.
	there := m.checkout("partproj")
	rr := mustRepo(t, there)
	if got := rev(there, "main"); got != fork {
		t.Fatalf("its base is %s, sent was %s", got, fork)
	}
	states := map[string]string{}
	for _, x := range rr.all() {
		states[x.ID] = x.State
		if x.On != "" || x.There != nil {
			t.Errorf("%s: away is home's word for it: %+v", x.ID, x.Live)
		}
	}
	if want := (map[string]string{"a": Open, "b": Open, "dep": Open, "h": Hold, "done": Landed}); !mapsEqual(states, want) {
		t.Fatalf("there: %v, want %v", states, want)
	}
	if h := mustLoad(t, rr, "h"); h.HoldReason != "needs a key" || slices.ContainsFunc(h.Dates, func(x Dated) bool { return x.What == Away }) {
		t.Fatalf("on hold as here: %+v", h.Live)
	}
	if es := rr.epicRecords(); len(es) != 1 || es[0].Title != "The feature" {
		t.Fatalf("features: %+v", es)
	}
	ms, qs := rr.msgsAfter(0), rr.questions()
	if ms = slices.DeleteFunc(ms, func(m Msg) bool { return m.N > 10000 }); len(ms) != 1 || ms[0].Text != "not read yet" {
		t.Fatalf("messages: %+v", ms)
	}
	if qs = slices.DeleteFunc(qs, func(q Question) bool { return q.N > 10000 }); len(qs) != 1 || qs[0].Text != "Which colour?" {
		t.Fatalf("questions: %+v", qs)
	}
	if g, ok := rr.partGuest(); !ok || g.For != machineName() || g.Block != 10000 {
		t.Fatalf("it is a guest there: %+v", g)
	}
	if f, on := rr.conductFlag(); !on || f.Lanes != 3 || !rr.initWaits() {
		t.Fatalf("its agents are on, held by its init alone: %+v %v", f, on)
	}
	if out := m.run(t, there, "ticket", "new", "--title", "made there"); !strings.Contains(out, "NEW t-10001") {
		t.Fatalf("a ticket filed there is numbered from its block:\n%s", out)
	}
	out, c = sw(t, d, "", "ticket", "new", "--title", "made here")
	must(t, "NEW t-1", out, c)
}

func mapsEqual(a, b map[string]string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestPartTakesWorkInProgress(t *testing.T) {
	m := pairedMachine(t, "part-b")
	d := namedRepo(t, "partwip", `{"agent": "`+sleeper(t)+`", "conduct": false, "init": "exit 1"}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f")
	newTicket(t, d, "o")
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	s.fill()
	pid := map[string]int{}
	for _, x := range s.agents {
		pid[x.a.Ticket] = x.a.Pid
		t.Cleanup(func() { stopPid(x.a.Pid) })
	}
	if pid["a"] == 0 || pid["o"] == 0 {
		t.Fatalf("both should be built: %v", pid)
	}
	newTicket(t, d, "left", "--epic", "f") // ready, with what an earlier builder left in its worktree
	git(d, "worktree", "add", "--quiet", "-b", "swarm/left", r.WorktreePath("left"), "main")
	for _, id := range []string{"a", "o", "left"} {
		write(t, filepath.Join(r.WorktreePath(id), id+".txt"), "not committed yet\n")
	}
	for _, id := range []string{"a", "o"} {
		out, c := sw(t, r.WorktreePath(id), id, "run", "--bg", "--name", "job-"+id, "--", "sleep 60")
		must(t, "job:job-"+id, out, c)
	}
	lock, ok := tryLock(r.p("conduct.lock")) // the supervisor's: a part does not wait for it
	if !ok {
		t.Fatal("conduct.lock is held")
	}
	defer lock.Close()

	out, _ := sw(t, d, "", "send", "part-b", "epic:f")
	must(t, "SENT part of partwip to part-b: 2 tickets (epic:f)", out, 0)

	there := m.checkout("partwip")
	for _, id := range []string{"a", "left"} {
		if got, err := git(there, "show", "swarm/"+id+":"+id+".txt"); err != nil || got != "not committed yet" {
			t.Fatalf("%s: its uncommitted work should be on its branch there: %q %v", id, got, err)
		}
		if fileExists(r.WorktreePath(id)) {
			t.Fatalf("%s: its worktree should be retired here", id)
		}
	}
	if x := mustLoad(t, mustRepo(t, there), "a"); x.State != Open || x.HandedOver.IsZero() {
		t.Fatalf("it is ready there, as one handed over: %+v", x.Live)
	}
	if ja, _ := r.job("job-a"); ja.running() || !reached(func() bool { return !alive(pid["a"]) }) {
		t.Fatal("its builder and the job it started should be stopped")
	}
	if jo, _ := r.job("job-o"); !jo.running() || !alive(pid["o"]) {
		t.Fatal("another ticket's builder and its job should run on")
	}
	if x := mustLoad(t, r, "o"); x.State != Building || !fileExists(filepath.Join(r.WorktreePath("o"), "o.txt")) || rev(d, "swarm/o") != rev(d, "main") {
		t.Fatalf("another ticket is left as it is: %+v", x.Live)
	}
	s.reap() // the stopped agent's end is recorded, and its ticket stays away
	if x := mustLoad(t, r, "a"); x.State != Away {
		t.Fatalf("the supervisor made it %s", x.State)
	}
	sw(t, d, "", "run", "--stop", "job-o")
}

// partState is all that a send that is refused must leave alone.
func partState(r *Repo) string {
	var b strings.Builder
	for _, dir := range []string{"tickets", "seq"} {
		es, _ := os.ReadDir(r.p(dir))
		for _, e := range es {
			b.WriteString(e.Name() + readFile(r.p(dir, e.Name())))
		}
	}
	for _, f := range []string{"parts.json", "moving.json", "away.json", "events.log"} {
		b.WriteString(f + readFile(r.p(f)))
	}
	return b.String()
}

func TestPartSendRefused(t *testing.T) {
	refused := func(d, want string, args ...string) {
		t.Helper()
		r := mustRepo(t, d)
		before := partState(r)
		out, c := sw(t, d, "", append([]string{"send"}, args...)...)
		if c == 0 || !strings.Contains(out, want) {
			t.Fatalf("send %v: exit %d, want %q:\n%s", args, c, want, out)
		}
		if after := partState(r); after != before {
			t.Fatalf("send %v was refused and changed something:\n%s\nwas\n%s", args, after, before)
		}
	}
	bare := namedRepo(t, "partbare", `{"conduct": false}`)
	newTicket(t, bare, "a", "--epic", "f")
	refused(bare, "REFUSED partbare has no init in swairm.json", "anywhere", "epic:f")

	m := pairedMachine(t, "part-c")
	cfg := `{"conduct": false, "init": "exit 1"}`
	d := namedRepo(t, "partno", cfg)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f")
	newTicket(t, d, "g", "--epic", "g")
	newTicket(t, d, "rev")
	newTicket(t, d, "w", "--epic", "w", "--deps", "rev")
	r.update("rev", func(t *Ticket) error { t.State = InReview; return nil })
	refused(d, "in review here, and what lands here after the part left does not reach it: w waits for rev", "part-c", "epic:w")
	refused(d, "NONE no ticket", "part-c", "id:rev")
	refused(d, "REFUSED no ticket has epic:nope", "part-c", "epic:nope")
	refused(d, `NOT SENT no paired machine "nowhere"`, "nowhere", "epic:f")
	refused(d, "usage: swairm send", "here", "epic:f")
	refused(d, "usage: swairm send", "part-c", "epic:f", "--lost")
	t.Setenv("SWAIRM_AGENT", "builder-1")
	refused(d, "REFUSED only the owner", "part-c", "epic:f")
	os.Setenv("SWAIRM_AGENT", "")

	writeJSON(r.p("moving.json"), movingMark{Move: "x", To: "part-c", At: time.Now()})
	refused(d, "MOVING partno", "part-c", "epic:f")
	if _, err := r.sendPart(&Env{Out: &bytes.Buffer{}}, "part-c", partPick{terms: []string{"epic:f"}}); err == nil || !strings.HasPrefix(err.Error(), "MOVING partno is on its way to part-c") {
		t.Fatal(err)
	}
	os.Remove(r.p("moving.json"))
	writeJSON(r.p("away.json"), awayMark{On: "part-c", Since: time.Now()})
	refused(d, "AWAY partno is built on part-c", "part-c", "epic:f")
	os.Remove(r.p("away.json"))
	writeJSON(r.p("guest.json"), guestMark{For: "desk", Part: true, Block: 10000})
	refused(d, "builds a part of partno for desk", "part-c", "epic:f")
	refused(d, "builds a part of partno for desk", "part-c")
	writeJSON(r.p("guest.json"), guestMark{For: "part-c"})
	refused(d, "REFUSED partno is built here for part-c: swairm send here in its folder on part-c", "part-c", "epic:f")
	os.Remove(r.p("guest.json"))

	// A machine whose hello says nothing of parts: a release from before them.
	id, err := machineIdentity()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{id.cert}, MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatal(err)
	}
	old := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"name": "old-one", "version": "0.1", "proto": peerProto})
	})}
	go old.Serve(ln)
	defer old.Close()
	changePeers(func(ps map[string]Peer) {
		ps["old-one"] = Peer{Name: "old-one", FP: fingerprint(id.cert.Certificate[0]), Addrs: []string{ln.Addr().String()}}
	})
	defer func() {
		changePeers(func(ps map[string]Peer) { delete(ps, "old-one") })
		peerAt.Delete("old-one")
	}()
	refused(d, "REFUSED old-one runs swairm 0.1, which builds no part of a project: update it", "old-one", "epic:f")

	// What the other machine says of its own copy: it follows the project on a third machine, or builds it itself.
	there := m.checkout("partno")
	if _, err := git(m.userHome, "clone", "--quiet", d, there); err != nil {
		t.Fatal(err)
	}
	rr := mustRepo(t, there)
	writeJSON(rr.p("away.json"), awayMark{On: "attic", Since: time.Now()})
	refused(d, "REFUSED part-c follows partno, which is built on attic: send the part from there. If attic does not build it any more: swairm send here --lost", "part-c", "epic:f")
	os.Remove(rr.p("away.json"))
	putTicket(t, rr, Ticket{ID: "mine", Title: "mine"})
	refused(d, "REFUSED partno is built on part-c already (1 unfinished tickets there)", "part-c", "epic:f")
	os.Remove(rr.ticketFile("mine"))

	// With a part there: no second one, and not the whole project either.
	out, _ := sw(t, d, "", "send", "part-c", "epic:f")
	must(t, "SENT part of partno to part-c: 1 tickets", out, 0)
	refused(d, "REFUSED a part of partno is on part-c already (epic:f)", "part-c", "epic:g")
	refused(d, "REFUSED a part of partno is on part-c: swairm send here first", "part-c")
	if _, _, err := r.pack("part-c", true, nil); err == nil || fileExists(r.p("moving.json")) {
		t.Fatalf("the whole project was packed with a part of it out: %v", err)
	}
	for _, st := range []string{partSending, partHome} {
		r.setPart("part-c", func(p *partMark) error { p.State = st; return nil })
		refused(d, "REFUSED a part of partno is on part-c: swairm send here first", "part-c")
		refused(d, map[string]string{partSending: "is on its way to part-c already", partHome: "its merge has not landed yet"}[st], "part-c", "epic:g")
	}
}

func TestPartSendCutOff(t *testing.T) {
	m := pairedMachine(t, "part-d")
	cfg := `{"conduct": false, "init": "exit 1"}`
	// staged sends epic:f as far as the other machine holding it, as if the send had been killed then.
	staged := func(name string) (*Repo, moveMeta) {
		t.Helper()
		d := namedRepo(t, name, cfg)
		r := mustRepo(t, d)
		newTicket(t, d, "a", "--epic", "f")
		newTicket(t, d, "h", "--epic", "f")
		newTicket(t, d, "b", "--epic", "f")
		sw(t, d, "", "ticket", "set", "h", "state=hold", "reason=later")
		out, c := sw(t, d, "", "start", "b")
		must(t, "STARTED b", out, c)
		write(t, filepath.Join(r.WorktreePath("b"), "b.txt"), "x\n")
		if busy := r.claimFiles("b", []string{"b.txt"}); len(busy) > 0 {
			t.Fatal(busy)
		}
		p, terms, have, err := r.mayPart("part-d", []string{"f"})
		if err != nil {
			t.Fatal(err)
		}
		meta, file, err := r.packPart(p.Name, partPick{terms: terms, on: true}, have)
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(file)
		if err := p.importPack(file); err != nil {
			t.Fatal(err)
		}
		if n := len(mustRepo(t, m.checkout(name)).all()); n != 0 || r.partMoved(meta.Move) != "moving" {
			t.Fatalf("staged, it is not live there: %d tickets, %s", n, r.partMoved(meta.Move))
		}
		return r, meta
	}
	incomingOf := func(meta moveMeta) string { return filepath.Join(m.home, "machines", "incoming", meta.Move+".json") }

	// Cut off before release: nobody released it, so after moveFor it is given up.
	r1, m1 := staged("partcut")
	settleParts(&Env{Out: &bytes.Buffer{}})
	if x := mustLoad(t, r1, "a"); x.State != Away {
		t.Fatal("given up at once: the send may still be at work")
	}
	r1.setPart("part-d", func(p *partMark) error { p.Since = p.Since.Add(-moveFor - time.Minute); return nil })
	if err := r1.releasePart("part-d", m1); err == nil {
		t.Fatal("released after its time")
	}
	settleParts(&Env{Out: &bytes.Buffer{}})
	a, b, h := mustLoad(t, r1, "a"), mustLoad(t, r1, "b"), mustLoad(t, r1, "h")
	if a.State != Open || b.State != Open || b.HandedOver.IsZero() || h.State != Hold || h.HoldReason != "later" || a.On+b.On+h.On != "" {
		t.Fatalf("each ticket should have its state back:\n%+v\n%+v\n%+v", a.Live, b.Live, h.Live)
	}
	if len(r1.parts()) != 0 || r1.partMoved(m1.Move) != "" || r1.releasePart("part-d", m1) == nil || len(r1.parts()) != 0 {
		t.Fatalf("given up, it is forgotten and cannot be released: %+v", r1.parts())
	}
	if got, _ := git(r1.Main, "show", "swarm/b:b.txt"); got != "x" || !fileExists(r1.WorktreePath("b")) || r1.owner("b.txt", "x") != "b" {
		t.Fatal("its work, its worktree and its files are kept")
	}

	// Cut off right after release: the other machine finishes it, and this one clears up.
	r2, m2 := staged("partfin")
	if err := r2.releasePart("part-d", m2); err != nil {
		t.Fatal(err)
	}
	r2.givePartUp(m2.Move)
	if p, _ := r2.part("part-d"); p.State != partOut || mustLoad(t, r2, "a").State != Away {
		t.Fatalf("released, it cannot be given up: %+v", p)
	}
	settleParts(&Env{Out: &bytes.Buffer{}})
	if fileExists(r2.WorktreePath("b")) || r2.owner("b.txt", "x") != "" {
		t.Fatal("what it left here should be cleared up")
	}

	// The other machine asks about a move it has held for 45 seconds.
	for _, x := range []moveMeta{m1, m2} {
		var rec incoming
		if err := readJSON(incomingOf(x), &rec); err != nil {
			t.Fatal(err)
		}
		rec.At = rec.At.Add(-time.Minute)
		writeJSON(incomingOf(x), rec)
	}
	for deadline := time.Now().Add(40 * time.Second); fileExists(incomingOf(m1)) || fileExists(incomingOf(m2)); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not settled there:\n%s", readFile(filepath.Join(m.home, "test-daemon.log")))
		}
	}
	there1, there2 := mustRepo(t, m.checkout("partcut")), mustRepo(t, m.checkout("partfin"))
	if len(there1.all()) != 0 || fileExists(there1.p("incoming")) {
		t.Fatal("what it staged of the one given up should be dropped")
	}
	if !reached(func() bool { _, on := there2.conductFlag(); return on }) || len(there2.all()) != 3 {
		t.Fatalf("the released one should be built there: %d tickets", len(there2.all()))
	}
	if x := mustLoad(t, there2, "h"); x.State != Hold || rev(there2.Main, "swarm/b") != rev(r2.Main, "swarm/b") {
		t.Fatalf("as it was here: %+v", x.Live)
	}
	// Given up, it can go again.
	out, _ := sw(t, r1.Main, "", "send", "part-d", "epic:f")
	must(t, "SENT part of partcut to part-d: 3 tickets", out, 0)
}
