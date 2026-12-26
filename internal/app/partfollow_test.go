package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// partPair is a project with a part out on a second machine, set up without sending one: the same tickets are on
// both, built there and away here.
type partPair struct {
	t     *testing.T
	m     *otherMachine
	d     string // the project's checkout here
	there string // and on the second machine
	r, rt *Repo  // the same two, opened by the test
	block int
}

// partOn has the machine build the tickets ids of a new project; the tickets of keep are built here.
func partOn(t *testing.T, machine, project string, ids, keep []string) *partPair {
	t.Helper()
	x := &partPair{t: t, m: pairedMachine(t, machine), d: namedRepo(t, project, `{"conduct": false}`)}
	x.there = filepath.Join(x.m.userHome, "swairm-projects", project)
	os.MkdirAll(filepath.Dir(x.there), 0o755)
	if _, err := git(x.d, "clone", "--quiet", x.d, x.there); err != nil {
		t.Fatal(err)
	}
	git(x.there, "config", "user.name", "t")
	git(x.there, "config", "user.email", "t@t")
	x.r = mustRepo(t, x.d)
	var err error
	if x.block, err = x.r.newBlock(); err != nil {
		t.Fatal(err)
	}
	for _, id := range append(slices.Clone(ids), keep...) {
		args := []string{"ticket", "new", "--id", id, "--title", "file " + id, "--scope", id + ".txt", "--accept", "it exists :: test -f " + id + ".txt"}
		out, c := sw(t, x.d, "", args...)
		must(t, "NEW "+id, out, c)
		if slices.Contains(ids, id) {
			must(t, "NEW "+id, x.run("", args...), 0)
		}
	}
	x.rt = mustRepo(t, x.there)
	writeJSON(x.rt.p("guest.json"), guestMark{For: machineName(), Since: time.Now(), Part: true, Block: x.block})
	if err := x.rt.startAt(x.block); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		sendAway(t, x.r, id, machine, nil)
	}
	x.mark(func(p *partMark) {
		*p = partMark{State: partOut, Move: "m1", Since: time.Now(), Tickets: slices.Clone(ids), Fork: rev(x.d, "main"), Block: x.block}
	})
	return x
}

func (x *partPair) mark(fn func(*partMark)) {
	x.t.Helper()
	if err := x.r.setPart(x.m.name, func(p *partMark) error { fn(p); return nil }); err != nil {
		x.t.Fatal(err)
	}
}

// runIn runs a swairm command on the second machine in dir, as who.
func (x *partPair) runIn(dir, who string, args ...string) string {
	c := exec.Command(os.Getenv("SWAIRM_SELF"), args...)
	c.Dir, c.Env = dir, append(slices.Clone(x.m.env), "SWAIRM_AS="+who)
	b, _ := c.CombinedOutput()
	return string(b)
}

func (x *partPair) run(who string, args ...string) string { return x.runIn(x.there, who, args...) }

// follow follows the part once and returns its mark after it.
func (x *partPair) follow() partMark {
	x.t.Helper()
	followParts(&Env{Out: &bytes.Buffer{}}, x.r)
	p, ok := x.r.part(x.m.name)
	if !ok {
		x.t.Fatal("the part's mark is gone")
	}
	return p
}

// followed follows the part once, on a machine that has to answer, and never brings it home.
func (x *partPair) followed() partMark {
	x.t.Helper()
	p, _ := x.r.part(x.m.name)
	if err := x.r.followPart(p); err != nil {
		x.t.Fatalf("following the part: %v", err)
	}
	p, _ = x.r.part(x.m.name)
	return p
}

// stop ends the second machine's daemon: it answers nothing from then on.
func (x *partPair) stop() {
	x.t.Helper()
	var info daemonInfo
	if readJSON(filepath.Join(x.m.home, "daemon.json"), &info) != nil || info.Pid <= 1 {
		x.t.Fatal("the second machine has no daemon")
	}
	p, _ := os.FindProcess(info.Pid)
	p.Kill()
	for _, a := range peers()[x.m.name].Addrs {
		if !reached(func() bool { return !peers()[x.m.name].hello(a) }) {
			x.t.Fatal("the second machine still answers")
		}
	}
	peerAt.Delete(x.m.name)
}

func TestPartIsFollowed(t *testing.T) {
	x := partOn(t, "mini-f", "partproj", []string{"a", "b"}, []string{"kept"})
	must(t, "SET", x.run("", "ticket", "set", "b", "deps=a"), 0)
	must(t, "STARTED a", x.run("", "start", "a"), 0)

	// The daemon's own pass follows it. A builder at work there is one here, on that machine.
	left := mustLoad(t, x.r, "a").Dates
	followAway(&Env{Out: &bytes.Buffer{}})
	p := x.followed()
	a, b := mustLoad(t, x.r, "a"), mustLoad(t, x.r, "b")
	if a.State != Away || a.On != "mini-f" || a.There == nil || a.There.State != Building || time.Since(a.There.Heard) > time.Minute || a.There.At.IsZero() {
		t.Fatalf("a: %+v %+v", a.Live, a.There)
	}
	if b.State != Away || b.There == nil || b.There.Shown != "waiting" || !slices.Equal(b.Deps, []string{"a"}) {
		t.Fatalf("b, changed there, should be here as it is there: %+v %+v", b, b.There)
	}
	went := left[len(left)-1]
	if went.What != Away || !slices.ContainsFunc(a.Dates, func(d Dated) bool { return d.What == Away && d.At.Equal(went.At) }) ||
		!slices.ContainsFunc(a.Dates, func(d Dated) bool { return d.What == "started" || d.What == Building }) {
		t.Fatalf("its dates should be the ones there and when it went away: %+v", a.Dates)
	}
	if p.Seen.IsZero() || !p.Idle.IsZero() || p.Tip != rev(x.there, "main") {
		t.Fatalf("the mark: %+v", p)
	}

	// It lands there, on the line: here it is still away, the base has not moved, and the line's commit is kept.
	main := rev(x.d, "main")
	wt := filepath.Join(x.there, ".worktrees", "a")
	write(t, filepath.Join(wt, "a.txt"), "a\n")
	x.runIn(wt, "", "save", "wrote a")
	must(t, "LANDED a", x.runIn(wt, "", "done", "made a"), 0)
	must(t, "NEW t-10001", x.run("", "ticket", "new", "--title", "found on the way"), 0)
	p = x.followed()
	a, b = mustLoad(t, x.r, "a"), mustLoad(t, x.r, "b")
	if a.State != Away || a.There.State != Landed || a.Commit == "" || a.Commit != mustLoad(t, x.rt, "a").Commit {
		t.Fatalf("a landed there: %+v %+v", a.Live, a.There)
	}
	if b.There.Shown != "ready" {
		t.Fatalf("b can start there now, though its record did not change: %+v", b.There)
	}
	if n := mustLoad(t, x.r, "t-10001"); n.State != Away || n.On != "mini-f" || n.Title != "found on the way" || n.There.Shown != "ready" {
		t.Fatalf("a ticket filed there: %+v", n)
	}
	if !slices.Equal(p.Tickets, []string{"a", "b", "t-10001"}) {
		t.Fatalf("it joins the part: %v", p.Tickets)
	}
	tip := rev(x.there, "main")
	if p.Tip != tip || rev(x.d, partRef("mini-f")) != tip || tip == main || rev(x.d, "main") != main {
		t.Fatalf("the line's tip %s should be in the part's ref (%s, mark %s) and the base stay at %s: %s", tip, rev(x.d, partRef("mini-f")), p.Tip, main, rev(x.d, "main"))
	}
	if got, err := git(x.d, "show", partRef("mini-f")+":a.txt"); err != nil || got != "a" {
		t.Fatalf("the line's commit is not here: %q %v", got, err)
	}
	if k := mustLoad(t, x.r, "kept"); k.State != Open || k.There != nil {
		t.Fatalf("a ticket built here was changed: %+v", k.Live)
	}

	// Nothing left to do there: idle from the first time it says so.
	for _, id := range []string{"b", "t-10001"} {
		must(t, "SET", x.run("", "ticket", "set", id, "state=hold", "reason=later"), 0)
	}
	since := x.followed().Idle
	if since.IsZero() {
		t.Fatal("with every ticket landed or on hold it is idle")
	}
	if again := x.followed().Idle; !again.Equal(since) {
		t.Fatalf("idle since %v, then since %v", since, again)
	}
	must(t, "SET", x.run("", "ticket", "set", "b", "state=open"), 0)
	if p = x.followed(); !p.Idle.IsZero() {
		t.Fatal("a ready ticket: not idle")
	}
	must(t, "SET", x.run("", "ticket", "set", "b", "state=hold", "reason=later"), 0)
	writeJSON(x.rt.p("init.json"), initRec{Due: true})
	if p = x.followed(); !p.Idle.IsZero() {
		t.Fatal("its init has not passed: not idle")
	}
	os.Remove(x.rt.p("init.json"))
	os.MkdirAll(x.rt.p("agents"), 0o755)
	agent := x.rt.p("agents", "builder-b-1.json")
	writeJSON(agent, Agent{Name: "builder-b-1", Role: "builder", Ticket: "b", Pid: os.Getpid(), Started: time.Now()})
	p = x.followed()
	var as []Agent
	if readJSON(x.r.partAgents("mini-f"), &as); !p.Idle.IsZero() || len(as) != 1 || as[0].Name != "builder-b-1" {
		t.Fatalf("an agent runs there: idle %v, agents %+v", p.Idle, as)
	}
	os.Remove(agent)
	p = x.followed()
	as = nil
	if err := readJSON(x.r.partAgents("mini-f"), &as); p.Idle.IsZero() || err != nil || len(as) != 0 {
		t.Fatalf("the agent ended: idle %v, agents %+v %v", p.Idle, as, err)
	}

	// Another ticket of the same id here is not written over, and the owner is told once.
	must(t, "NEW kept", x.run("", "ticket", "new", "--id", "kept", "--title", "another one"), 0)
	x.followed()
	p = x.followed()
	if k := mustLoad(t, x.r, "kept"); k.State != Open || k.Title != "file kept" || slices.Contains(p.Tickets, "kept") {
		t.Fatalf("written over: %+v, part %v", k, p.Tickets)
	}
	if n := strings.Count(readFile(x.r.p("events.log")), "ALERT mini-f filed a ticket kept"); n != 1 {
		t.Fatalf("told %d times", n)
	}

	// A part that came home while its machine was asked is left as it is.
	out := p
	x.mark(func(p *partMark) { p.State = partHome })
	x.run("", "ticket", "set", "b", "title=too late")
	if err := x.r.followPart(out); !errors.Is(err, errPartGone) {
		t.Fatal(err)
	}
	seen := x.follow().Seen
	if b = mustLoad(t, x.r, "b"); b.Title != "file b" || !seen.Equal(out.Seen) {
		t.Fatalf("a part that is home was followed: %q, seen %v", b.Title, seen)
	}
	x.mark(func(p *partMark) { p.State = partOut })

	// A machine that has the project but builds no part of it is not believed.
	writeJSON(x.rt.p("guest.json"), guestMark{For: machineName(), Since: time.Now()})
	if p = x.follow(); !strings.Contains(p.Err, "does not build a part of partproj") || !p.Seen.Equal(out.Seen) {
		t.Fatalf("%+v", p)
	}
}

func TestPartCommandsRunThere(t *testing.T) {
	x := partOn(t, "mini-g", "cmdproj", []string{"a", "rev"}, []string{"home"})
	do := func(who, want string, args ...string) {
		t.Helper()
		out, c := sw(t, x.d, who, args...)
		must(t, want, out, c)
	}
	x.run("", "ticket", "set", "a", "title=as it is there")
	do("", `"title": "as it is there"`, "ticket", "show", "a")
	do("", "a", "ticket", "set", "a", "priority=1")
	if there, here := mustLoad(t, x.rt, "a"), mustLoad(t, x.r, "a"); there.Priority != 1 || here.Priority == 1 {
		t.Fatalf("set there: %d, here: %d", there.Priority, here.Priority)
	}
	if out, c := sw(t, x.d, "", "ticket", "set", "a", "state=landed", "nonsense"); c == 0 {
		t.Fatalf("a command that failed there fails here: %s", out)
	}

	do("conductor", "SENT 10001 to a", "msg", "a", "look at the edge case")
	if ms, _ := x.rt.unread("a"); len(ms) != 1 || ms[0].From != "conductor" || ms[0].Text != "look at the edge case" {
		t.Fatalf("the message should wait for its builder there: %+v", ms)
	}
	if ms, _ := x.r.unread("a"); len(ms) != 0 {
		t.Fatalf("and not here: %+v", ms)
	}
	if fileExists(x.rt.p("conductor.seen")) || !fileExists(x.r.p("conductor.seen")) {
		t.Fatal("a conductor here is not one there")
	}

	if _, err := x.rt.update("rev", func(t *Ticket) error { t.State = InReview; return nil }); err != nil {
		t.Fatal(err)
	}
	do("", "REVIEW rev: file rev", "review", "rev")
	do("", "rev", "review", "rev", "bounce", "the check is missing")
	if b := mustLoad(t, x.rt, "rev"); b.State != Open {
		t.Fatalf("bounced there: %+v", b.Live)
	}
	if out, c := sw(t, x.d, "", "start", "a"); c != 1 || !strings.Contains(out, "AWAY a is built on mini-g") {
		t.Fatalf("%d %s", c, out)
	}

	// A ticket built here is this machine's, whatever is out.
	do("", `"title": "file home"`, "ticket", "show", "home")
	do("", "home", "ticket", "set", "home", "priority=1")
	do("conductor", "SENT 1 to home", "msg", "home", "hello")
	do("", "REFUSED home is open, not in review", "review", "home")
	do("", "STARTED home", "start", "home")
	if h := mustLoad(t, x.r, "home"); h.Priority != 1 || h.State != Building || fileExists(x.rt.ticketFile("home")) {
		t.Fatalf("%+v", h)
	}

	// The machine is off: a command about its ticket says so, one about a ticket here runs, and the part is as it
	// was last seen.
	before := x.followed()
	was := mustRead(t, x.r.ticketFile("a"))
	x.stop()
	for id, cmds := range map[string][][]string{
		"a":   {{"ticket", "show", "a"}, {"ticket", "set", "a", "priority=3"}, {"msg", "a", "hello"}},
		"rev": {{"review", "rev"}},
	} {
		for _, args := range cmds {
			if out, c := sw(t, x.d, "", args...); c == 0 || !strings.Contains(out, "UNREACHABLE "+id+" is built on mini-g: ") {
				t.Fatalf("%v: %d %s", args, c, out)
			}
		}
	}
	do("", `"title": "file home"`, "ticket", "show", "home")
	after := x.follow()
	if after.Err == "" {
		t.Fatal("a machine that does not answer is in the mark")
	}
	after.Err = ""
	if fmt.Sprintf("%+v", after) != fmt.Sprintf("%+v", before) || !bytes.Equal(was, mustRead(t, x.r.ticketFile("a"))) {
		t.Fatalf("only Err changes:\n%+v\n%+v", before, after)
	}
	if es, _ := os.ReadDir(x.r.p("alerts")); len(es) != 0 {
		t.Fatalf("nobody is alerted of it: %v", es)
	}
}

func TestPartQuestionIsAnsweredAtHome(t *testing.T) {
	x := partOn(t, "mini-h", "askproj", []string{"a", "b"}, []string{"home"})
	hdir, calls, seen := heraldStub(t)
	reply := func(s string) { t.Helper(); write(t, filepath.Join(hdir, "reply"), s) }
	question := func(r *Repo, n int) Question {
		t.Helper()
		q, ok := r.question(n)
		if !ok {
			t.Fatalf("no Q%d", n)
		}
		return q
	}
	told := func(who, want string) {
		t.Helper()
		if ms, _ := x.rt.unread(who); !slices.ContainsFunc(ms, func(m Msg) bool { return strings.Contains(m.Text, want) }) {
			t.Fatalf("%s should have %q there: %+v", who, want, ms)
		}
	}

	// Told here, answered in the notification, and the answer is its asker's there.
	reply(`{"activationType":"replied","userText":"blue"}`)
	must(t, "ASKED Q10001", x.run("a", "ask", "human", "Which colour?"), 0)
	x.followed()
	seen("Swarm question from a", "Which colour?")
	told("a", "ANSWER Q10001: blue")
	if q, h := question(x.rt, 10001), question(x.r, 10001); q.Answer != "blue" || q.By != "human" || q.On != "" || h.Answer != "blue" || h.On != "mini-h" {
		t.Fatalf("there %+v\nhere %+v", q, h)
	}
	x.followed()
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "--message Which colour?") != 1 {
		t.Fatalf("told once:\n%s", b)
	}

	// Left open in the notification, it is answered by a command here. It is the owner's, not this conductor's.
	reply(`{"activationType":"dismissed"}`)
	must(t, "ASKED Q10002", x.run("a", "ask", "human", "Which size?"), 0)
	x.followed()
	open := func(who string) []int {
		var ns []int
		for _, q := range x.r.openQuestions(who) {
			ns = append(ns, q.N)
		}
		return ns
	}
	if c, h := open("conductor"), open("human"); len(c) != 0 || !slices.Equal(h, []int{10002}) {
		t.Fatalf("open for the conductor %v, for the owner %v", c, h)
	}
	out, c := sw(t, x.d, "human", "answer", "10002", "large")
	must(t, "ANSWERED Q10002", out, c)
	told("a", "ANSWER Q10002: large")
	if q := question(x.r, 10002); q.Answer != "large" || q.By != "human" || len(open("human")) != 0 {
		t.Fatalf("answered here too: %+v", q)
	}
	if out, c = sw(t, x.d, "human", "answer", "10002", "small"); c == 0 || !strings.Contains(out, "already answered by human: large") {
		t.Fatalf("%d %s", c, out)
	}
	out, c = sw(t, x.d, "human", "answer", "Q10002", "--replace", "small")
	must(t, "ANSWERED Q10002", out, c)
	told("a", "small")
	out, c = sw(t, x.d, "a", "confirm", "10002")
	must(t, "CONFIRMED Q10002", out, c)
	if q := question(x.rt, 10002); q.Answer != "small" || q.Confirmed.IsZero() {
		t.Fatalf("confirmed there: %+v", q)
	}

	// A follow-up opens it again there, and here once that machine has been asked.
	out, c = sw(t, x.d, "a", "followup", "10002", "In which unit?")
	must(t, "ASKED Q10002 again", out, c)
	x.followed()
	if q := question(x.r, 10002); q.Answer != "" || q.On != "mini-h" || !strings.Contains(q.Text, "In which unit?") || !slices.Equal(open("human"), []int{10002}) {
		t.Fatalf("open again here: %+v", q)
	}
	out, c = sw(t, x.d, "human", "answer", "10002", "in metres")
	must(t, "ANSWERED Q10002", out, c)
	told("a", "in metres")

	// A question its ticket asked before it went away: no machine is on it, its ticket says where it is.
	out, c = sw(t, x.d, "b", "ask", "human", "Which shape?")
	must(t, "ASKED Q1", out, c)
	write(t, x.rt.questionFile(1), string(mustRead(t, x.r.questionFile(1))))
	if q := question(x.r, 1); q.On != "" {
		t.Fatalf("%+v", q)
	}
	if err := x.r.answerOwner(1, "round"); err != nil {
		t.Fatal(err)
	}
	told("b", "ANSWER Q1: round")

	// One asked here is answered here.
	out, c = sw(t, x.d, "home", "ask", "human", "Which name?")
	must(t, "ASKED Q2", out, c)
	out, c = sw(t, x.d, "human", "answer", "2", "short")
	must(t, "ANSWERED Q2", out, c)
	if ms, _ := x.r.unread("home"); len(ms) != 1 || !strings.Contains(ms[0].Text, "ANSWER Q2: short") {
		t.Fatalf("%+v", ms)
	}
	if fileExists(x.rt.questionFile(2)) {
		t.Fatal("a question of this machine went to the other one")
	}
}

func TestStatusShowsPart(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	r := mustRepo(t, d)
	for i, th := range []There{{State: Building, Shown: Building}, {State: Open, Shown: "ready"}, {State: Open, Shown: "ready"},
		{State: Open, Shown: "waiting"}, {State: Landed, Shown: Landed}, {State: Building, Shown: Building}} {
		id := fmt.Sprintf("p%d", i)
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
		sendAway(t, r, id, map[bool]string{true: "attic", false: "desk"}[i == 5], &th)
	}
	// The line has two commits of its own, the base one.
	fork := rev(d, "main")
	git(d, "checkout", "-q", "-b", "line")
	commitFile(t, d, "one.txt", "1")
	commitFile(t, d, "two.txt", "2")
	tip := rev(d, "line")
	git(d, "checkout", "-q", "main")
	commitFile(t, d, "base.txt", "b")
	set := func(on string, p partMark) {
		t.Helper()
		if err := r.setPart(on, func(x *partMark) error { *x = p; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Now().Add(-2 * time.Hour)
	set("desk", partMark{State: partOut, Move: "m1", Since: since, Fork: fork, Tip: tip, Seen: time.Now().Add(-9 * time.Second)})
	set("attic", partMark{State: partHome, Merge: "merge-1"})
	set("cellar", partMark{State: partSending})

	out, c := sw(t, d, "", "status")
	counts := "PART on desk since " + since.Local().Format("Jan 2 15:04") + ": 5 tickets (1 building, 2 ready, 1 waiting, 1 landed there), 2 commit(s) on its line, the base is 1 ahead; "
	must(t, counts, out, c)
	if !regexp.MustCompile(`; seen (9|[1-5]\d)s ago`).MatchString(out) {
		t.Fatalf("when it last answered:\n%s", out)
	}
	must(t, "PART from attic is home: waits for merge-1", out, c)
	must(t, "PART on its way to cellar", out, c)

	// It does not answer: the last counts stay, with since when and why.
	seen, _ := r.part("desk")
	followParts(&Env{Out: &bytes.Buffer{}}, r)
	out, c = sw(t, d, "", "status")
	must(t, counts+"not reachable since "+seen.Seen.Local().Format("Jan 2 15:04")+": desk is not paired with this machine any more", out, c)
	if strings.Contains(out, "s ago") && strings.Contains(out, "; seen ") {
		t.Fatalf("it is not seen now:\n%s", out)
	}
	set("desk", partMark{State: partOut, Move: "m1", Since: since, Fork: fork})
	out, c = sw(t, d, "", "status")
	must(t, "0 commit(s) on its line, the base is 1 ahead; not seen yet", out, c)
}
