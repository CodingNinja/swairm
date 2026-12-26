package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// buildIn starts ticket id in the checkout dir with run, writes files (path, content, ...) in its worktree and has
// it done.
func buildIn(t *testing.T, dir, id string, run func(dir string, args ...string) string, files ...string) {
	t.Helper()
	must(t, "STARTED "+id, run(dir, "start", id), 0)
	wt := filepath.Join(dir, ".worktrees", id)
	for i := 0; i < len(files); i += 2 {
		write(t, filepath.Join(wt, files[i]), files[i+1])
	}
	run(wt, "save", "wrote "+files[0])
	must(t, "LANDED "+id, run(wt, "done", "why "+id+" is so"), 0)
}

// here runs swairm on this machine, as buildIn wants it.
func here(t *testing.T) func(string, ...string) string {
	return func(dir string, args ...string) string {
		t.Helper()
		out, _ := sw(t, dir, "", args...)
		return out
	}
}

func onMachine(t *testing.T, m *otherMachine) func(string, ...string) string {
	return func(dir string, args ...string) string { t.Helper(); return m.run(t, dir, args...) }
}

// sendHereOK is swairm send here, which must bring something home.
func sendHereOK(t *testing.T, d, want string, args ...string) string {
	t.Helper()
	out, c := sw(t, d, "", append([]string{"send", "here"}, args...)...)
	must(t, want, out, c)
	if c != 0 {
		t.Fatalf("send here: exit %d\n%s", c, out)
	}
	return out
}

func eventCount(r *Repo, s string) int { return strings.Count(readFile(r.p("events.log")), s) }

func TestPartComesHomeAndIsMerged(t *testing.T) {
	m := pairedMachine(t, "home-a")
	// Its init fails there, so no agent starts: the test builds what is built.
	d := namedRepo(t, "homemerge", `{"conduct": false, "init": "exit 1"}`)
	commitOn(t, d, "both", "both.txt", abc(0, ""))
	r := mustRepo(t, d)
	newTicket(t, d, "theirs", "--epic", "f", "--scope", "both.txt")
	newTicket(t, d, "ours", "--scope", "both.txt")
	newTicket(t, d, "waits", "--deps", "theirs")
	out, c := sw(t, d, "", "send", "home-a", "epic:f")
	must(t, "SENT part of homemerge to home-a: 1 tickets", out, c)
	there := m.checkout("homemerge")
	buildIn(t, there, "theirs", onMachine(t, m), "both.txt", abc(5, "line"))
	buildIn(t, d, "ours", here(t), "both.txt", abc(5, "base"))
	commit := mustLoad(t, mustRepo(t, there), "theirs").Commit

	out = sendHereOK(t, d, "HOME part of homemerge from home-a: 1 landed there, 0 unfinished; merge-1 merges its line (swairm ticket show merge-1)")
	must(t, "FETCHING part of homemerge from home-a", out, 0)
	for _, ev := range []string{"FETCHING part from home-a", "HOME part of homemerge from home-a: 1 landed there, 0 unfinished; merge-1 merges its line\n"} {
		if eventCount(r, ev) != 1 {
			t.Fatalf("the events say %q %d times", ev, eventCount(r, ev))
		}
	}
	mt := mustLoad(t, r, "merge-1")
	for _, want := range []string{`theirs "ticket theirs": why theirs is so`, `ours "ticket ours": why ours is so`} {
		must(t, want, mt.Brief, 0)
	}
	if mt.Merges != commit || !strings.Contains(mt.Title, "built on home-a: 1 ticket") {
		t.Fatalf("%q merges %s, the line's tip is %s", mt.Title, mt.Merges, commit)
	}
	if x := mustLoad(t, r, "theirs"); x.State != Away || x.There.State != Landed || shown(mustLoad(t, r, "waits"), byID(r.all())) != "waiting" {
		t.Fatalf("until the merge has landed it is away, landed there: %+v", x.Live)
	}
	if p, _ := r.part("home-a"); p.State != partHome || p.Merge != "merge-1" {
		t.Fatalf("its mark: %+v", p)
	}
	out, _ = sw(t, d, "", "send", "here")
	must(t, "merge-1 merges its line", out, 0)

	out, c = sw(t, d, "", "start", "merge-1")
	must(t, "CONFLICTS in 1 file(s)", out, c)
	wt := r.WorktreePath("merge-1")
	write(t, filepath.Join(wt, "both.txt"), abc(5, "line and base"))
	sw(t, wt, "", "save", "both")
	_, calls, seen := heraldStub(t)
	t.Setenv("SWAIRM_NO_NOTIFY", "")
	out, c = sw(t, wt, "", "done", "both sides kept")
	t.Setenv("SWAIRM_NO_NOTIFY", "1")
	must(t, "LANDED merge-1", out, c)

	x := mustLoad(t, r, "theirs")
	if x.State != Landed || x.Commit != commit || x.On != "" || time.Since(x.LandedAt) > time.Minute {
		t.Fatalf("landed with the merge, at the commit it had there (%s): %+v", commit, x.Live)
	}
	if s := shown(mustLoad(t, r, "waits"), byID(r.all())); s != "ready" {
		t.Fatalf("what waited for it is %s", s)
	}
	if g := r.gateState(); !slices.Contains(g.Since, "theirs") || !slices.Contains(g.Since, "merge-1") {
		t.Fatalf("the gate counts them as landings: %v", g.Since)
	}
	if len(r.parts()) != 0 || rev(d, partRef("home-a")) != "" || eventCount(r, "MERGED part of home-a: 1 tickets landed") != 1 {
		t.Fatalf("the part is done with: %+v", r.parts())
	}
	seen("merge-1 · Landed", "the part built on home-a is merged, 1 tickets landed")
	if said := readFile(calls); strings.Count(said, "· Landed") != 1 {
		t.Fatalf("the owner should be told once:\n%s", said)
	}
}

func TestPartComesHomeWhenItIsBuilt(t *testing.T) {
	x := partOn(t, "home-b", "homeidle", []string{"a", "b"}, []string{"kept"})
	run := func(dir string, args ...string) string { return x.runIn(dir, "", args...) }
	buildIn(t, x.there, "a", run, "a.txt", "a\n")
	commitFile(t, x.d, "base.txt", "b") // the base goes its own way
	followParts(&Env{Out: &bytes.Buffer{}}, x.r)
	followParts(&Env{Out: &bytes.Buffer{}}, x.r)
	if p, _ := x.r.part("home-b"); p.State != partOut || !p.Idle.IsZero() {
		t.Fatalf("b is still to be built there: %+v", p)
	}
	buildIn(t, x.there, "b", run, "b.txt", "b\n")
	followParts(&Env{Out: &bytes.Buffer{}}, x.r)
	if p, _ := x.r.part("home-b"); p.State != partOut || p.Idle.IsZero() {
		t.Fatalf("idle once is not idle yet: %+v", p)
	}
	var said bytes.Buffer
	followParts(&Env{Out: &said}, x.r)
	must(t, "HOME part of homeidle from home-b: 2 landed there, 0 unfinished; merge-1 merges its line", said.String(), 0)

	sw(t, x.d, "", "ticket", "set", "kept", "state=hold", "reason=later")
	out, c := sw(t, x.d, "", "conduct", "--here", "--until-idle", "--for", "1")
	must(t, "LANDING merge-1", out, c)
	for _, id := range []string{"a", "b", "merge-1"} {
		if tk := mustLoad(t, x.r, id); tk.State != Landed {
			t.Fatalf("%s is %s\n%s", id, tk.State, out)
		}
	}
	if as := listJSON(x.r.p("agents")); len(as) > 0 {
		t.Fatalf("an agent was started for a clean merge: %v", as)
	}
	for _, f := range []string{"a.txt", "b.txt", "base.txt"} {
		if !fileExists(filepath.Join(x.d, f)) {
			t.Fatalf("%s is not on the base", f)
		}
	}
	if len(x.r.parts()) != 0 {
		t.Fatalf("%+v", x.r.parts())
	}
}

func TestUnfinishedTicketsComeHome(t *testing.T) {
	x := partOn(t, "home-c", "homeleft", []string{"built", "wip", "held", "rev"}, []string{"kept"})
	run := func(dir string, args ...string) string { return x.runIn(dir, "", args...) }
	buildIn(t, x.there, "built", run, "built.txt", "1\n")
	x.run("", "ticket", "set", "held", "state=hold", "reason=needs a key")
	for _, id := range []string{"wip", "rev"} {
		must(t, "STARTED "+id, x.run("", "start", id), 0)
		write(t, filepath.Join(x.there, ".worktrees", id, id+".txt"), id+"\n")
	}
	x.runIn(filepath.Join(x.there, ".worktrees", "rev"), "", "save", "for review")
	x.rt.update("rev", func(t *Ticket) error { t.State = InReview; return nil })
	must(t, "NEW t-10001", x.run("", "ticket", "new", "--title", "found there", "--deps", "wip"), 0)
	must(t, "NEW kept", x.run("", "ticket", "new", "--id", "kept", "--title", "another one", "--deps", "wip"), 0)
	x.run("wip", "ask", "human", "Which colour?")
	x.run("main", "msg", "wip", "use blue")
	x.run("", "epic", "new", "made", "--brief", "a feature made there")

	sendHereOK(t, x.d, "HOME part of homeleft from home-c: 1 landed there, 5 unfinished; merge-1 merges its line", "home-c")
	st := func(id string) *Ticket { t.Helper(); return mustLoad(t, x.r, id) }
	for id, want := range map[string]string{"built": Away, "wip": Open, "held": Hold, "rev": InReview, "t-10001": Open, "kept-home-c": Open} {
		tk := st(id)
		if tk.State != want || (tk.On != "") != (want == Away) || slices.Contains(tk.Deps, "merge-1") == (want == Away) {
			t.Errorf("%s came home %s (on %q), waiting for %v; want %s", id, tk.State, tk.On, tk.Deps, want)
		}
	}
	if k := st("kept"); k.Title != "file kept" || st("kept-home-c").Title != "another one" {
		t.Fatalf("a ticket of its own was written over: %q", k.Title)
	}
	if tk := st("wip"); tk.HandedOver.IsZero() || !slices.Contains(st("t-10001").Deps, "wip") {
		t.Fatalf("its builder was stopped: it is handed over: %+v", tk.Live)
	}
	if tk := st("held"); tk.HoldReason != "needs a key" {
		t.Fatalf("on hold as there: %+v", tk.Live)
	}
	for id := range map[string]int{"wip": 0, "rev": 0} { // the first was not committed there
		if got, err := git(x.d, "show", "swarm/"+id+":"+id+".txt"); err != nil || got != id {
			t.Fatalf("%s: its work should be on its branch: %q %v", id, got, err)
		}
	}
	q, ok := x.r.question(10001)
	if !ok || q.Text != "Which colour?" || q.On != "" || q.From != "wip" {
		t.Fatalf("its question: %+v", q)
	}
	out, _ := sw(t, x.d, "wip", "inbox")
	must(t, "use blue", out, 0)
	if !fileExists(x.r.p("epics", "made.json")) {
		t.Fatal("the feature made there is not here")
	}
	out, c := sw(t, x.d, "", "review", "rev", "accept")
	if must(t, "WAITING rev was built on a line that merge-1 merges", out, c); c == 0 || st("rev").State != InReview {
		t.Fatal("its branch holds the line: it lands after the merge")
	}

	out, c = sw(t, x.d, "", "start", "merge-1")
	must(t, "STARTED merge-1", out, c)
	out, c = sw(t, x.r.WorktreePath("merge-1"), "", "done", "clean")
	must(t, "LANDED merge-1", out, c)
	if s := shown(st("wip"), byID(x.r.all())); s != "ready" || st("held").State != Hold || st("built").State != Landed {
		t.Fatalf("after the merge wip is %s, held %s, built %s", s, st("held").State, st("built").State)
	}
	out, c = sw(t, x.d, "", "review", "rev", "accept")
	must(t, "LANDED rev", out, c)
	if got := mustGit(x.d, "show", "--name-only", "--format=", "main"); got != "rev.txt" {
		t.Fatalf("it lands its own work alone: %q", got)
	}
}

func TestPartCanBeSentAgainAfterItsMerge(t *testing.T) {
	m := pairedMachine(t, "home-d")
	d := namedRepo(t, "homeagain", `{"conduct": false, "lanes": 3, "init": "exit 1"}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f")
	newTicket(t, d, "h", "--epic", "f")
	newTicket(t, d, "b", "--epic", "g")
	out, c := sw(t, d, "", "send", "home-d", "epic:f")
	must(t, "SENT part of homeagain to home-d: 2 tickets", out, c)
	there := m.checkout("homeagain")
	m.run(t, there, "conduct", "on", "--lanes", "2")
	buildIn(t, there, "a", onMachine(t, m), "a.txt", "a\n")
	line := rev(there, "main")
	sendHereOK(t, d, "HOME part of homeagain from home-d: 1 landed there, 1 unfinished")

	rr := mustRepo(t, there)
	_, on := rr.conductFlag()
	_, guest := rr.partGuest()
	if n := len(rr.all()); n != 0 || on || guest || rr.paused() || rr.initWaits() || fileExists(rr.p("outbox")) || len(listJSON(rr.p("questions"))) != 0 {
		t.Fatalf("the other machine still has %d tickets of it, agents on %v, guest %v", n, on, guest)
	}
	if rev(there, "main") != line || rev(there, "swarm/h") != "" {
		t.Fatal("its base stays where it is, and no ticket's branch stays")
	}
	out, _ = sw(t, d, "", "send", "home-d", "epic:g")
	must(t, "its merge has not landed yet", out, 1)

	sw(t, d, "", "start", "merge-1")
	out, c = sw(t, r.WorktreePath("merge-1"), "", "done", "clean")
	must(t, "LANDED merge-1", out, c)
	commitFile(t, d, "more.txt", "more")
	r.conductOn(3)
	out, c = sw(t, d, "", "send", "home-d", "epic:g")
	must(t, "SENT part of homeagain to home-d: 1 tickets (epic:g); it builds them on a line of its own with 2 lanes", out, c)
	if rev(there, "main") != rev(d, "main") || len(rr.all()) != 1 || mustLoad(t, rr, "b").State != Open {
		t.Fatalf("its base moves to the project's as it is now: %s, %s", rev(there, "main"), rev(d, "main"))
	}

	// Nothing was built of this one: there is nothing to merge, and its ticket is home's at once.
	sendHereOK(t, d, "HOME part of homeagain from home-d: 0 landed there, 1 unfinished; nothing to merge")
	if b := mustLoad(t, r, "b"); b.State != Open || len(b.Deps) != 0 || len(r.parts()) != 0 {
		t.Fatalf("%+v, parts %+v", b, r.parts())
	}
}

func TestPartLost(t *testing.T) {
	x := partOn(t, "home-e", "homelost", []string{"a", "b", "wip", "held", "next"}, nil)
	run := func(dir string, args ...string) string { return x.runIn(dir, "", args...) }
	buildIn(t, x.there, "a", run, "a.txt", "a\n")
	x.run("", "ticket", "set", "held", "state=hold", "reason=later")
	must(t, "STARTED wip", x.run("", "start", "wip"), 0)
	x.followed()
	tip := rev(x.d, partRef("home-e"))
	buildIn(t, x.there, "b", run, "b.txt", "b\n")
	x.followed()
	git(x.d, "update-ref", partRef("home-e"), tip) // it is seen landed there, and its commit did not come any more
	x.stop()

	refused := func(want string, args ...string) {
		t.Helper()
		out, c := sw(t, x.d, "", append([]string{"send", "here"}, args...)...)
		if must(t, want, out, c); c == 0 || mustLoad(t, x.r, "a").State != Away {
			t.Fatalf("exit %d:\n%s", c, out)
		}
	}
	refused("REFUSED name the machine", "--lost")
	refused("NONE no part of homelost is on \"attic\"; parts are on: home-e", "attic", "--lost")
	refused("NOT FETCHED part of homelost from home-e")
	out := sendHereOK(t, x.d, "HOME part of homelost from home-e: 1 landed there, 4 unfinished; merge-1 merges its line", "home-e", "--lost")
	must(t, "LOST what home-e did after ", out, 0)
	must(t, "built again from the branch it was sent with: b, wip", out, 0)

	if mt := mustLoad(t, x.r, "merge-1"); mt.Merges != tip {
		t.Fatalf("it merges %s, fetched was %s", mt.Merges, tip)
	}
	for id, want := range map[string]string{"a": Away, "b": Open, "wip": Open, "held": Hold, "next": Open} {
		if tk := mustLoad(t, x.r, id); tk.State != want || want == Open && (tk.Commit != "" || !tk.LandedAt.IsZero()) {
			t.Errorf("%s is %s, want %s: %+v", id, tk.State, want, tk.Live)
		}
	}
	out, _ = sw(t, x.d, "wip", "inbox")
	must(t, "What was built of this on home-e is lost", out, 0)
	sw(t, x.d, "", "start", "merge-1")
	out, c := sw(t, x.r.WorktreePath("merge-1"), "", "done", "clean")
	must(t, "LANDED merge-1", out, c)
	if a, b := mustLoad(t, x.r, "a"), mustLoad(t, x.r, "b"); a.State != Landed || b.State != Open || fileExists(filepath.Join(x.d, "b.txt")) {
		t.Fatalf("a is %s, b %s", a.State, b.State)
	}
}

// settled runs the daemon's look at what is staged here, as if it had been for a while.
func settled(t *testing.T, move string) string {
	t.Helper()
	f := filepath.Join(incomingDir(), move+".json")
	var rec incoming
	if err := readJSON(f, &rec); err != nil {
		t.Fatal(err)
	}
	rec.At = rec.At.Add(-time.Minute)
	writeJSON(f, rec)
	var said bytes.Buffer
	settleIncoming(&Env{Out: &said})
	return said.String()
}

func TestPartReturnCutOff(t *testing.T) {
	x := partOn(t, "home-f", "homecut", []string{"a", "b"}, nil)
	buildIn(t, x.there, "a", func(dir string, args ...string) string { return x.runIn(dir, "", args...) }, "a.txt", "a\n")
	x.run("main", "msg", "b", "use blue")
	x.followed()
	p := peers()["home-f"]
	mark := func() partMark { m, _ := x.r.part("home-f"); return m }
	live := func(when string) {
		t.Helper()
		_, guest := x.rt.partGuest()
		if mark().State != partOut || mustLoad(t, x.r, "b").State != Away || !guest || len(x.rt.all()) != 2 || len(x.r.msgsAfter(10000)) != 0 {
			t.Fatalf("%s, the part should be there: %+v", when, mark())
		}
	}

	// Staged here, and not released there: it stays there, whoever asks.
	move, err := x.r.stageReturn(p, mark())
	if err != nil {
		t.Fatal(err)
	}
	settled(t, move)
	live("staged only")
	if x.r.stagedReturn(mark()) != move {
		t.Fatal("while the machine waits for its release, what is staged is kept")
	}
	if _, err := x.r.stageReturn(p, mark()); err == nil || !strings.Contains(err.Error(), "is on its way to") {
		t.Fatalf("packed twice: %v", err)
	}
	p.abort("homecut", move) // as that machine does by itself after moveFor
	must(t, "dropped: it gave the move up", settled(t, move), 0)
	live("given up")
	if err := x.rt.release(move); err == nil || x.rt.paused() || fileExists(x.r.p("incoming")) {
		t.Fatal("given up, it cannot be released, and nothing of it is kept here")
	}

	// The line moved between pack and release: the return is given up.
	if move, err = x.r.stageReturn(p, mark()); err != nil {
		t.Fatal(err)
	}
	commitFile(t, x.there, "late.txt", "late")
	if err := x.r.releaseReturn(p, move); err == nil || !strings.Contains(err.Error(), "moved on home-f since the part was packed") {
		t.Fatalf("%v", err)
	}
	live("not released")

	// Released there and cut off here, in the middle of the clearing too: the daemon on each side finishes its own.
	if move, err = x.r.stageReturn(p, mark()); err != nil {
		t.Fatal(err)
	}
	if got, err := p.moved("homecut", move); err != nil || got != "moving" {
		t.Fatal(got, err)
	}
	writeJSON(x.rt.p("part-ended.json"), partEnded{Move: move, To: machineName(), At: time.Now()})
	if got, err := p.moved("homecut", move); err != nil || got != "released" {
		t.Fatalf("it says %q %v once the part has ended", got, err)
	}
	x.rt.resume(move) // what settleEnded does; the time a move is given up after finds the same
	if len(x.rt.all()) != 0 || x.rt.paused() || x.rt.guestOf() != "" {
		t.Fatal("the part ended there: it is not built there again")
	}
	if mustLoad(t, x.r, "b").State != Away {
		t.Fatal("not in place here yet")
	}
	// Cut off here as well, right after a message was put in place.
	msgs := listJSON(x.r.p("incoming", move, "state", "msgs"))
	if len(msgs) != 1 {
		t.Fatalf("staged messages: %v", msgs)
	}
	n, _ := x.r.next("msg")
	os.Rename(msgs[0], filepath.Join(filepath.Dir(msgs[0]), fmt.Sprintf("as-%d-%s", n, filepath.Base(msgs[0]))))
	writeJSON(x.r.p("msgs", fmt.Sprintf("%08d.json", n)), Msg{N: n, From: "main", To: "b", Text: "use blue"})
	must(t, "finished", settled(t, move), 0)
	if mark().State != partHome || mustLoad(t, x.r, "b").State != Open || !slices.Contains(mustLoad(t, x.r, "b").Deps, "merge-1") {
		t.Fatalf("%+v", mark())
	}
	out, _ := sw(t, x.d, "b", "inbox")
	if strings.Count(out, "use blue") != 1 || fileExists(x.r.p("incoming")) {
		t.Fatalf("its message once, and nothing staged is left:\n%s", out)
	}

	// The merge landed and what follows it was cut off: the next pass lands the part's tickets, once.
	x.r.update("merge-1", func(t *Ticket) error { t.State = Landed; return nil })
	for range 2 {
		followParts(&Env{Out: &bytes.Buffer{}}, x.r)
	}
	if mustLoad(t, x.r, "a").State != Landed || len(x.r.parts()) != 0 || eventCount(x.r, "MERGED part of home-f: 1 tickets landed") != 1 {
		t.Fatalf("a is %s, parts %+v", mustLoad(t, x.r, "a").State, x.r.parts())
	}
}

func TestPartMessagesComeHome(t *testing.T) {
	low, high := pairedMachine(t, "home-g"), pairedMachine(t, "home-h")
	d := namedRepo(t, "homemsgs", `{"conduct": false, "init": "exit 1"}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f")
	newTicket(t, d, "b", "--epic", "g")
	sw(t, d, "main", "msg", "a", "one from home")
	for _, to := range [][]string{{"home-g", "epic:f"}, {"home-h", "epic:g"}} {
		out, c := sw(t, d, "", append([]string{"send"}, to...)...)
		must(t, "SENT part", out, c)
	}
	low.run(t, low.checkout("homemsgs"), "inbox", "--as", "a") // it is read there, and not again here
	sw(t, d, "main", "msg", "a", "two from there")
	sw(t, d, "main", "msg", "b", "three from there")
	if ms := mustRepo(t, high.checkout("homemsgs")).msgsAfter(20000); len(ms) != 1 {
		t.Fatalf("a message to b goes where b is built: %+v", ms)
	}
	sendHereOK(t, d, "HOME part of homemsgs from home-h", "home-h") // the higher block first
	sw(t, d, "main", "msg", "all", "four from home")
	sendHereOK(t, d, "HOME part of homemsgs from home-g", "home-g")

	shows := func(who string, want ...string) {
		t.Helper()
		out, _ := sw(t, d, who, "inbox")
		var got []string
		for _, l := range lines(out) {
			for _, s := range []string{"one from home", "two from there", "three from there", "four from home", "five", "six"} {
				if strings.Contains(l, s) {
					got = append(got, s)
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s is shown %q, want %q:\n%s", who, got, want, out)
		}
	}
	shows("b", "three from there", "four from home")
	shows("b")
	shows("a", "four from home", "two from there")
	shows("a")
	sw(t, d, "main", "msg", "a", "five")
	sw(t, d, "main", "msg", "b", "six")
	shows("a", "five")
	shows("b", "six")
	for _, m := range r.msgsAfter(0) {
		if b, _ := json.Marshal(m); m.N >= blockSize {
			t.Fatalf("a message keeps a number of a part's block: %s", b)
		}
	}
}
