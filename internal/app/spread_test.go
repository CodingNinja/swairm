package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// pretendPaired records a machine as paired, and as one that answered the daemon's last look or did not.
func pretendPaired(t *testing.T, name string, up bool) {
	t.Helper()
	if err := changePeers(func(ps map[string]Peer) { ps[name] = Peer{Name: name} }); err != nil {
		t.Fatal(err)
	}
	seen := peerSeen{addr: "127.0.0.1:1", at: time.Now()}
	if !up {
		seen = peerSeen{err: fmt.Errorf("off"), at: time.Now()}
	}
	peerAt.Store(name, seen)
	t.Cleanup(func() { peerAt.Delete(name) })
}

func TestSpreadPicksTheLargestFeature(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	d := newRepo(t, `{"conduct": false, "init": "true", "spread": {"ma": 2, "mb": 4}, "spread_min": 3}`)
	r := mustRepo(t, d)
	put := func(epic, state string, deps List, ids ...string) {
		t.Helper()
		for _, id := range ids {
			putTicket(t, r, Ticket{ID: id, Title: id, Epic: epic, Deps: deps, Live: Live{State: state}})
		}
	}
	want := func(what, machine string, ids ...string) {
		t.Helper()
		m, got, why := r.spreadNow(r.all())
		if m != machine || !slices.Equal(got, ids) || (why == "") != (machine != "") {
			t.Fatalf("%s: %q %v (%s), want %q %v", what, m, got, why, machine, ids)
		}
	}
	none := func(what, say string) {
		t.Helper()
		if m, got, why := r.spreadNow(r.all()); m != "" || got != nil || !strings.Contains(why, say) {
			t.Fatalf("%s: %q %v, why %q, want none and %q", what, m, got, why, say)
		}
	}
	pretendPaired(t, "ma", true)
	pretendPaired(t, "mb", true)

	// The most tickets, none with a feature: nothing goes. Two of a feature are fewer than spread_min.
	put("", Open, nil, "n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8")
	put("few", Open, nil, "w1", "w2")
	none("no feature is large enough", "no feature has 3 tickets that can go (the most: 2)")

	// Of big's tickets, three can go: a chain on a landed ticket goes whole; a ticket on hold, one being built, one in
	// review and one away stay, and so does what waits for them or for a ticket outside, however far down.
	put("big", Landed, nil, "b0")
	put("big", Open, List{"b0"}, "b1")
	put("big", Open, List{"b1"}, "b2")
	put("Big", Open, List{"b2", "b1"}, "b3")
	put("big", Hold, nil, "bh")
	put("big", Building, nil, "bb")
	put("big", InReview, nil, "br")
	put("big", Away, nil, "ba")
	put("big", Open, List{"n1"}, "x1")
	put("big", Open, List{"x1"}, "x2")
	put("big", Open, List{"b1", "x2"}, "x3")
	put("big", Open, List{"bh"}, "x4")
	put("big", Open, List{"br"}, "x5")
	put("big", Open, List{"gone"}, "x6")
	put("mid", Open, nil, "m1", "m2", "m3")
	want("a tie goes to the feature's id", "ma", "b1", "b2", "b3")
	put("mid", Open, List{"m1"}, "m4")
	want("the largest set", "ma", "m1", "m2", "m3", "m4")
	put("big", Open, nil, "b4", "b5")
	want("the largest set, as it is now", "ma", "b1", "b2", "b3", "b4", "b5")

	// Someone waits for b2: it stays with what it needs (b1), and so does b3, which waits for it.
	done := make(chan bool)
	go func() { sw(t, d, "", "wait", "--for", "0.05", "ticket:b2"); done <- true }()
	if !reached(func() bool { return r.awaitedSet(r.all())["b2"] }) {
		t.Fatal("the wait is not recorded")
	}
	want("awaited tickets stay", "ma", "m1", "m2", "m3", "m4")
	<-done
	for _, f := range listJSON(r.p("waits")) {
		os.Remove(f)
	}
	r.Cfg.SpreadMin = 6
	none("fewer than spread_min", "no feature has 6 tickets that can go (the most: 5)")
	r.Cfg.SpreadMin = 5

	// The machine: the first by name that is paired, answers, has no part and has not just refused one.
	all := []string{"b1", "b2", "b3", "b4", "b5"}
	r.setPart("ma", func(p *partMark) error { p.State = partHome; return nil })
	want("a machine with a part, here one that waits for its merge", "mb", all...)
	pretendPaired(t, "mb", false)
	none("the other does not answer", "ma has a part already, mb does not answer")
	peerAt.Store("mb", peerSeen{addr: "127.0.0.1:1", at: time.Now().Add(-time.Hour)})
	none("it answered long ago", "mb does not answer")
	pretendPaired(t, "mb", true)
	writeJSON(r.p("spread.json"), map[string]spreadWait{"mb": {Why: "no", At: time.Now()}})
	none("it has just refused", "mb was asked less than")
	os.Remove(r.p("spread.json"))
	changePeers(func(ps map[string]Peer) { delete(ps, "mb") })
	none("it is not paired", "mb is not paired")
	r.dropPart("ma")
	want("the first is free again", "ma", all...)

	// The project: never one that is away, moving or a guest, nor one without spread.
	for f, v := range map[string]any{"away.json": awayMark{On: "mb", Since: time.Now()}, "moving.json": movingMark{Move: "x", To: "mb", At: time.Now()},
		"guest.json": guestMark{For: "desk"}} {
		writeJSON(r.p(f), v)
		none(f, "the project is built")
		os.Remove(r.p(f))
	}
	r.Cfg.Spread = nil
	none("no spread", "names no machine")
}

// spreadPass is a pass of the supervisor, and the send it started, if any, up to its end. No agent starts.
func spreadPass(t *testing.T, s *supervisor) {
	t.Helper()
	s.pauseUntil = time.Now().Add(time.Hour)
	s.tick(false)
	s.spreadEnded(true)
}

// spreadRepo is a project of a feature f with three tickets and one ticket of no feature, spread to the machine,
// with its supervisor. told is the file its notices to the owner are written to, a line each.
func spreadRepo(t *testing.T, m *otherMachine, name string) (r *Repo, s *supervisor, told string) {
	t.Helper()
	t.Setenv("SWAIRM_NO_NOTIFY", "")
	told = filepath.Join(t.TempDir(), "told")
	d := namedRepo(t, name, `{"conduct": false, "lanes": 2, "init": "exit 1", "spread": {"`+m.name+`": 6}, "spread_min": 3,
		"notify_tags": ["message"], "notify": "echo \"$TITLE: $MESSAGE\" >> '`+told+`'"}`)
	r = mustRepo(t, d)
	out, c := sw(t, d, "", "epic", "new", "f", "--title", "The feature", "--brief", "What it is")
	must(t, "f", out, c)
	newTicket(t, d, "a", "--epic", "f")
	newTicket(t, d, "b", "--epic", "f", "--deps", "a")
	newTicket(t, d, "c", "--epic", "f")
	newTicket(t, d, "free")
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	peers()[m.name].lookAt() // the daemon's look
	return r, s, told
}

func TestSpreadSendsByItself(t *testing.T) {
	m := pairedMachine(t, "spread-a")
	r, s, told := spreadRepo(t, m, "spreadproj")

	s.pauseUntil = time.Now().Add(time.Hour)
	s.tick(true) // its agents are being turned off
	if s.spreading != nil || !s.idle() {
		t.Fatal("a supervisor that stops sends nothing")
	}
	spreadPass(t, s)
	p, ok := r.part("spread-a")
	if !ok || p.State != partOut || !slices.Equal(p.Tickets, []string{"a", "b", "c"}) || p.Lanes != 6 {
		t.Fatalf("the feature should be out: %+v\n%s", p, s.e.Out)
	}
	if x := mustLoad(t, r, "free"); x.State != Open {
		t.Fatalf("a ticket of no feature stays: %+v", x.Live)
	}
	rr := mustRepo(t, m.checkout("spreadproj"))
	if f, on := rr.conductFlag(); !on || f.Lanes != 6 || len(rr.all()) != 3 {
		t.Fatalf("it is built there with the lanes spread names: %+v %v, %d tickets", f, on, len(rr.all()))
	}
	newTicket(t, r.Main, "d1", "--epic", "g")
	newTicket(t, r.Main, "d2", "--epic", "g")
	newTicket(t, r.Main, "d3", "--epic", "g")
	spreadPass(t, s) // that machine has a part: nothing more goes, and nothing more is said
	if x := mustLoad(t, r, "d1"); x.State != Open || len(r.parts()) != 1 {
		t.Fatalf("a second part went: %+v", r.parts())
	}
	if n := strings.Count(readFile(r.p("events.log")), "SPREAD feature f to spread-a: 3 tickets"); n != 1 {
		t.Fatalf("%d events:\n%s", n, readFile(r.p("events.log")))
	}
	if !reached(func() bool { return readFile(told) != "" }) {
		t.Fatal("the owner was not told")
	}
	if got := strings.TrimSpace(readFile(told)); got != "Swarm: The feature goes to spread-a: 3 tickets of The feature are built on spread-a now, and merged back when they are done" {
		t.Fatalf("told: %s", got)
	}
	if out, _ := sw(t, r.Main, "", "status"); strings.Contains(out, "SPREAD") || !strings.Contains(out, "PART on spread-a") {
		t.Fatalf("status:\n%s", out)
	}
}

func TestSpreadWaitsAfterARefusal(t *testing.T) {
	m := pairedMachine(t, "spread-b")
	r, s, told := spreadRepo(t, m, "spreadno")
	// The other machine builds a copy of the project itself: only it can say so.
	there := m.checkout("spreadno")
	if _, err := git(m.userHome, "clone", "--quiet", r.Main, there); err != nil {
		t.Fatal(err)
	}
	rr := mustRepo(t, there)
	putTicket(t, rr, Ticket{ID: "mine", Title: "mine"})

	spreadPass(t, s)
	w := r.spreadWaits()["spread-b"]
	if !strings.Contains(w.Why, "REFUSED spreadno is built on spread-b already") || time.Since(w.At) > time.Minute || len(r.parts()) != 0 || mustLoad(t, r, "a").State != Open {
		t.Fatalf("a refusal is kept and changes nothing: %+v %+v\n%s", w, r.parts(), s.e.Out)
	}
	out, _ := sw(t, r.Main, "", "status")
	must(t, "SPREAD to spread-b waits: REFUSED spreadno is built on spread-b already", out, 0)

	// It could go now, but it is not tried on the next pass, nor nine minutes on.
	os.Remove(rr.ticketFile("mine"))
	for _, ago := range []time.Duration{0, 9 * time.Minute} {
		w.At = time.Now().Add(-ago)
		writeJSON(r.p("spread.json"), map[string]spreadWait{"spread-b": w})
		peers()["spread-b"].lookAt()
		if spreadPass(t, s); len(r.parts()) != 0 {
			t.Fatalf("tried again after %s", ago)
		}
	}
	w.At = time.Now().Add(-spreadRetry - time.Second)
	writeJSON(r.p("spread.json"), map[string]spreadWait{"spread-b": w})
	peers()["spread-b"].lookAt()
	spreadPass(t, s)
	if p, ok := r.part("spread-b"); !ok || p.State != partOut || len(r.spreadWaits()) != 0 {
		t.Fatalf("tried again after ten minutes, it goes: %+v %+v\n%s", p, r.spreadWaits(), s.e.Out)
	}
	if out, _ = sw(t, r.Main, "", "status"); strings.Contains(out, "SPREAD") {
		t.Fatalf("status still says it waits:\n%s", out)
	}
	if !reached(func() bool { return readFile(told) != "" }) || strings.Count(readFile(told), "\n") != 1 {
		t.Fatalf("the owner is told of the one that went, not of the refusal: %s", readFile(told))
	}
}

func TestSpreadSettings(t *testing.T) {
	d, r := healthRepo(t, `{"conduct": false, "gate": "true", "init": "true"}`)
	if r.Cfg.SpreadMin != 5 || partLanes(r, "desk") != 0 {
		t.Fatalf("defaults: %d", r.Cfg.SpreadMin)
	}
	set := func(want string, args ...string) {
		t.Helper()
		out, c := sw(t, d, "", append([]string{"config"}, args...)...)
		must(t, want, out, c)
		if c != 0 {
			t.Fatalf("config %v: exit %d\n%s", args, c, out)
		}
		r.Cfg = loadConfig(d)
	}
	set("SET spread.desk=6 (swairm.json)", "spread.desk=6")
	set("SET spread.attic=2 (swairm.json)", "spread.attic=2", "spread_min=8")
	if len(r.Cfg.Spread) != 2 || partLanes(r, "desk") != 6 || partLanes(r, "attic") != 2 || partLanes(r, "other") != 0 || r.Cfg.SpreadMin != 8 {
		t.Fatalf("in effect: %v %d", r.Cfg.Spread, r.Cfg.SpreadMin)
	}
	set("UNSET spread.attic", "spread.attic=", "spread_min=")
	if len(r.Cfg.Spread) != 1 || r.Cfg.SpreadMin != 5 {
		t.Fatalf("after a removal: %v %d", r.Cfg.Spread, r.Cfg.SpreadMin)
	}
	was := readFile(filepath.Join(d, "swairm.json"))
	for _, bad := range []string{"spread.desk=many", "spread=6", "spread_min=few"} {
		if out, c := sw(t, d, "", "config", bad); c == 0 || !strings.Contains(out, "BAD spread") {
			t.Fatalf("%s: exit %d\n%s", bad, c, out)
		}
	}
	if readFile(filepath.Join(d, "swairm.json")) != was {
		t.Fatal("a refused value was written")
	}

	// Its help, and the board's window.
	pretendPaired(t, "shed", true)
	help := settingHelp()
	if !strings.Contains(help["spread"], "does not judge which feature gains most") || !strings.Contains(help["spread_min"], "default 5") {
		t.Fatalf("help: %q %q", help["spread"], help["spread_min"])
	}
	n := 0
	for _, s := range settingsOf(r).Settings {
		switch s.Key {
		case "spread":
			n++
			if s.Type.Kind != "map" || s.Type.Elem.Kind != "int" || !slices.Equal(s.Type.Keys, []string{"shed"}) || compactJSON(s.Raw) != `{"desk":6}` {
				t.Errorf("spread on the board: %+v %s", s.Type, s.Raw)
			}
		case "spread_min":
			n++
			if s.Type.Kind != "int" || string(s.Value) != "5" {
				t.Errorf("spread_min on the board: %+v %s", s.Type, s.Value)
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d of the two settings show on the board", n)
	}

	// Health: a machine that is not paired, and no init.
	fs := checkSpread(r)
	wantIDs(t, fs, "unpaired-desk")
	hasMsg(t, fs, "unpaired-desk", "swairm config spread.desk=")
	set("SET", "spread.shed=1", "spread.desk=")
	wantIDs(t, checkSpread(r))
	noInit := func() bool {
		return slices.ContainsFunc(checkCommands(r), func(f Finding) bool {
			return f.ID == "no-init" && strings.Contains(f.Message, "spread sends no feature") && strings.Contains(f.Fix, "swairm config init=")
		})
	}
	if noInit() {
		t.Fatal("it has an init")
	}
	set("UNSET init", "init=")
	changePeers(func(ps map[string]Peer) { delete(ps, "shed") }) // no machine paired at all: spread still needs one
	if !noInit() {
		t.Fatalf("spread without init: %+v", checkCommands(r))
	}
	wantIDs(t, checkSpread(r), "unpaired-shed")
	out, _ := sw(t, d, "", "doctor")
	must(t, `spread names "shed", which is not paired`, out, 0)
	writeJSON(r.p("guest.json"), guestMark{For: "desk"})
	wantIDs(t, checkSpread(r)) // the machine it is built for spreads it
}

func TestPartAgentsFollowHome(t *testing.T) {
	m := pairedMachine(t, "follow-a")
	d := namedRepo(t, "followproj", `{"conduct": false, "lanes": 3, "init": "exit 1"}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f")
	send := func() (string, *Repo) {
		t.Helper()
		out, _ := sw(t, d, "", "send", "follow-a", "epic:f")
		return out, mustRepo(t, m.checkout("followproj"))
	}
	out, rr := send()
	must(t, "SENT part of followproj to follow-a: 1 tickets (epic:f); its agents are off there, as they are here. Back: swairm send here", out, 0)
	if _, on := rr.conductFlag(); on || strings.Contains(out, "lanes") || len(rr.all()) != 1 {
		t.Fatalf("its agents should be off there: on %v, %d tickets\n%s", on, len(rr.all()), out)
	}
	sendHereOK(t, d, "HOME part of followproj")

	r.conductOn(2)
	out, rr = send()
	must(t, "(epic:f); it builds them on a line of its own with 3 lanes. Back: swairm send here", out, 0)
	if f, on := rr.conductFlag(); !on || f.Lanes != 3 {
		t.Fatalf("its agents should be on there: %+v %v", f, on)
	}
}

func TestSpreadPartIsNamedAfterItsFeature(t *testing.T) {
	m := pairedMachine(t, "named-a")
	r, s, _ := spreadRepo(t, m, "nameproj")
	spreadPass(t, s)
	must(t, "SENT part of nameproj to named-a: 3 tickets (feature f); it builds them", s.e.Out.(*bytes.Buffer).String(), 0)
	if p := partOf(t, r, "named-a"); p.What != "feature f" {
		t.Fatalf("its record: %+v", p)
	}
	for _, e := range []string{"SENT part to named-a: 3 tickets (feature f)", "SPREAD feature f to named-a: 3 tickets"} {
		if eventCount(r, e) != 1 {
			t.Fatalf("no event %q:\n%s", e, readFile(r.p("events.log")))
		}
	}
	there := m.checkout("nameproj")
	if rr := mustRepo(t, there); eventCount(rr, "3 tickets (feature f); they are built here") != 1 {
		t.Fatalf("there:\n%s", readFile(rr.p("events.log")))
	}
	out, _ := sw(t, r.Main, "", "status")
	must(t, "PART on named-a (feature f) since ", out, 0)
	out, _ = sw(t, r.Main, "", "send", "named-a", "id:free")
	must(t, "is on named-a already (feature f)", out, 0)

	buildIn(t, there, "a", onMachine(t, m), "a.txt", "a\n")
	sendHereOK(t, r.Main, "HOME part of nameproj")
	if got := mustLoad(t, r, "merge-1").Title; got != "Merge feature f built on named-a: 1 ticket" {
		t.Fatalf("its merge ticket: %s", got)
	}
}

// A feature on hold is released while two lanes are free and the other machine is too.
func TestSpreadTakesAFeatureBeforeTheLanes(t *testing.T) {
	m := pairedMachine(t, "first-a")
	fake := filepath.Join(t.TempDir(), "fake-agent")
	write(t, fake, "#!/bin/bash\nsleep 2\necho '{\"type\":\"result\",\"total_cost_usd\":0,\"result\":\"done\"}'\n")
	os.Chmod(fake, 0o755)
	d := namedRepo(t, "firstproj", `{"conduct": false, "agent": "`+fake+`", "init": "exit 1", "spread": {"first-a": 6}, "spread_min": 3}`)
	r := mustRepo(t, d)
	newTicket(t, d, "a", "--epic", "f")
	newTicket(t, d, "b", "--epic", "f", "--deps", "a")
	newTicket(t, d, "c", "--epic", "f")
	newTicket(t, d, "wanted", "--epic", "f")
	newTicket(t, d, "after", "--epic", "f", "--deps", "wanted")
	feature := []string{"a", "b", "c", "wanted", "after"}
	for _, id := range feature {
		r.update(id, func(t *Ticket) error { t.State = Hold; return nil })
	}
	r.writeFocus([][]string{{"id:wanted"}})
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 4)
	if err != nil {
		t.Fatal(err)
	}
	peers()[m.name].lookAt()
	s.lastRing = time.Now() // not its 30-second pass
	if s.tick(false); s.spreading != nil || !s.idle() {
		t.Fatal("nothing can start or go yet")
	}
	for _, id := range feature {
		r.update(id, func(t *Ticket) error { t.State = Open; return nil })
	}
	newTicket(t, d, "free")

	s.tick(false)
	if s.spreading == nil {
		t.Fatal("the feature should be on its way on the next pass")
	}
	var built []string
	for _, x := range s.agents {
		built = append(built, x.a.Ticket)
	}
	if slices.Sort(built); !slices.Equal(built, []string{"free", "wanted"}) {
		t.Fatalf("the lanes take what stays, and none of what goes: %v", built)
	}
	s.spreadEnded(true)
	if p, ok := r.part("first-a"); !ok || p.State != partOut || !slices.Equal(p.Tickets, []string{"a", "b", "c"}) || p.Was["a"] != Open || p.Was["c"] != Open {
		t.Fatalf("it goes whole, less the ticket in the focus and what waits for it: %+v\n%s", p, s.e.Out)
	}
	// The init that started as the part arrived there runs in a process of its own and records how it ended in
	// that checkout: the test ends only once it has, or its temporary folders cannot be removed under it.
	if !reached(func() bool {
		var in initRec
		return readJSON(filepath.Join(m.checkout("firstproj"), ".git", "swarm", "init.json"), &in) == nil && !in.At.IsZero()
	}) {
		t.Log("WARN the other machine's init had not ended after 10s")
	}
}
