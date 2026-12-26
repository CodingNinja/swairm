package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// schedPart is a project whose epic f went to a paired machine as a part, with tickets a schedule holds in it.
type schedPart struct {
	t     *testing.T
	m     *otherMachine
	d     string
	r, rt *Repo
}

// scheduledPart makes the tickets of epic f (there) and the ones built here (here), has the schedule when hold them
// all, and sends the epic. The init fails on the machine, so nothing is built there.
func scheduledPart(t *testing.T, machine, project, when string, there, here []string) *schedPart {
	t.Helper()
	x := &schedPart{t: t, m: pairedMachine(t, machine), d: namedRepo(t, project, `{"conduct": false, "init": "exit 1"}`)}
	x.r = mustRepo(t, x.d)
	args := []string{"schedule", when}
	for _, id := range there {
		newTicket(t, x.d, id, "--epic", "f")
		args = append(args, "id:"+id)
	}
	for _, id := range here {
		newTicket(t, x.d, id)
		args = append(args, "id:"+id)
	}
	out, c := sw(t, x.d, "", args...)
	must(t, "SCHEDULED", out, c)
	out, _ = sw(t, x.d, "", "send", machine, "epic:f")
	must(t, "SENT part of "+project, out, 0)
	x.rt = mustRepo(t, x.m.checkout(project))
	for _, id := range there {
		if h := mustLoad(t, x.rt, id); h.State != Hold || !strings.HasPrefix(h.HoldReason, schedPrefix) || mustLoad(t, x.r, id).State != Away {
			t.Fatalf("%s should be away here and held by the schedule there: %+v", id, h.Live)
		}
	}
	return x
}

// pass is one pass of the schedules at the time now, and the wait for what it asked of the machine.
func (x *schedPart) pass(now time.Time) {
	x.t.Helper()
	x.r.runSchedules(now)
	x.asked()
}

func (x *schedPart) asked() {
	x.t.Helper()
	if !reached(func() bool { _, busy := releasing.Load(x.r.Main + "\x00" + x.m.name); return !busy }) {
		x.t.Fatal("the machine is still being asked")
	}
}

func (x *schedPart) events(want string) int {
	return strings.Count(readFile(x.r.p("events.log")), want)
}

func TestScheduleReleasesAnAwayTicket(t *testing.T) {
	x := scheduledPart(t, "sched-a", "schedproj", "1h", []string{"dep", "s", "k", "back", "done"}, nil)
	newTicket(t, x.d, "after")
	out, c := sw(t, x.d, "", "schedule", "landed:dep", "id:after")
	must(t, "SCHEDULED 1 on hold, start when dep lands", out, c)
	there := func(id string, args ...string) {
		t.Helper()
		x.m.run(t, x.rt.Main, append([]string{"ticket", "set", id}, args...)...)
	}
	there("k", "reason=needs a key")
	there("dep", "state=open")

	x.pass(time.Now())
	if h := mustLoad(t, x.rt, "s"); h.State != Hold || len(x.r.schedules()) != 2 {
		t.Fatalf("released before it was due: %+v", h.Live)
	}

	// One came home since, one landed there and waits only for its merge.
	if _, err := x.r.update("back", func(t *Ticket) error { t.State = Hold; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := x.r.update("done", func(t *Ticket) error { t.There = &There{State: Landed}; return nil }); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Hour)
	x.pass(later)
	if s := mustLoad(t, x.rt, "s"); s.State != Open || s.HoldReason != "" {
		t.Fatalf("s should be released there: %+v", s.Live)
	}
	if ds := mustLoad(t, x.rt, "s").Dates; ds[len(ds)-1].By != "swairm" {
		t.Fatalf("released as swairm: %+v", ds)
	}
	if k := mustLoad(t, x.rt, "k"); k.State != Hold || k.HoldReason != "needs a key" {
		t.Fatalf("k is on hold there for another reason: %+v", k.Live)
	}
	if b := mustLoad(t, x.r, "back"); b.State != Open {
		t.Fatalf("back came home and is released here: %+v", b.Live)
	}
	if s := mustLoad(t, x.r, "s"); s.State != Away {
		t.Fatalf("s is still away here: %+v", s.Live)
	}
	if es := x.r.schedules(); len(es) != 1 || es[0].When != "landed:dep" {
		t.Fatalf("only the one on dep should be left: %+v", es)
	}
	if n, m := x.events(": released back; to release where it is built: "), x.events(": released on sched-a s\n"); n != 1 || m != 1 {
		t.Fatalf("events %d, %d:\n%s", n, m, readFile(x.r.p("events.log")))
	}

	// dep landed there: what waits for it here waits until it is landed here.
	if _, err := x.r.update("dep", func(t *Ticket) error { t.There = &There{State: Landed}; return nil }); err != nil {
		t.Fatal(err)
	}
	x.pass(later)
	if a := mustLoad(t, x.r, "after"); a.State != Hold {
		t.Fatalf("released before the merge: %+v", a.Live)
	}
	if _, err := x.r.update("dep", func(t *Ticket) error { t.State = Landed; return nil }); err != nil {
		t.Fatal(err)
	}
	x.pass(later)
	if a := mustLoad(t, x.r, "after"); a.State != Open || len(x.r.schedules()) != 0 {
		t.Fatalf("dep landed here: %+v, left %+v", a.Live, x.r.schedules())
	}
}

func TestScheduleWaitsForTheMachine(t *testing.T) {
	x := scheduledPart(t, "sched-b", "waitproj", "1h", []string{"s", "home"}, []string{"h"})
	p := &partPair{t: t, m: x.m, d: x.d, r: x.r}
	p.stop()

	later := time.Now().Add(2 * time.Hour)
	began := time.Now()
	x.r.runSchedules(later)
	if d := time.Since(began); d > time.Second {
		t.Logf("WARN the pass took %s with the machine off", d)
	}
	if h := mustLoad(t, x.r, "h"); h.State != Open {
		t.Fatalf("h is built here and released at once: %+v", h.Live)
	}
	x.asked()
	kept := func(ids ...string) {
		t.Helper()
		if es := x.r.schedules(); len(es) != 1 || es[0].Due.IsZero() || !slices.Equal(es[0].IDs, ids) {
			t.Fatalf("the schedule should be kept, due, for %v: %+v", ids, es)
		}
	}
	kept("home", "s")
	out, c := sw(t, x.d, "", "schedule")
	must(t, "DUE id:s id:home id:h (at ", out, c)

	// Tried again, for as long as it is off, with nothing more in the events. One that came home is released here.
	// What was due stays due, whatever the clock says.
	peerAt.Delete(x.m.name)
	x.pass(time.Now())
	kept("home", "s")
	if n := x.events("SCHEDULE due"); n != 1 {
		t.Fatalf("the event should be there once, not %d times:\n%s", n, readFile(x.r.p("events.log")))
	}
	if _, err := x.r.update("home", func(t *Ticket) error { t.State = Hold; return nil }); err != nil {
		t.Fatal(err)
	}
	peerAt.Delete(x.m.name)
	x.pass(later)
	kept("s")
	if h := mustLoad(t, x.r, "home"); h.State != Open {
		t.Fatalf("it came home: %+v", h.Live)
	}
	if s := mustLoad(t, x.rt, "s"); s.State != Hold {
		t.Fatalf("nobody could release it: %+v", s.Live)
	}

	x.m.startAgain(t)
	x.pass(later)
	if s := mustLoad(t, x.rt, "s"); s.State != Open {
		t.Fatalf("the machine answers: s should be released there: %+v", s.Live)
	}
	if es := x.r.schedules(); len(es) != 0 {
		t.Fatalf("nothing is left to release: %+v", es)
	}
	if n := x.events(": released on sched-b s\n"); n != 1 {
		t.Fatalf("%d events say so:\n%s", n, readFile(x.r.p("events.log")))
	}
}

// startAgain starts the machine's daemon after it was stopped; it listens on another port than before.
func (m *otherMachine) startAgain(t *testing.T) {
	t.Helper()
	listen := filepath.Join(m.home, "machines", "listen.json")
	os.Remove(listen)
	d := exec.Command(os.Getenv("SWAIRM_SELF"), "daemon")
	d.Env = m.env
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Process.Kill(); d.Wait() })
	var l listenInfo
	if !reached(func() bool { return readJSON(listen, &l) == nil && l.Port > 0 }) {
		t.Fatal("the second machine never listened again")
	}
	m.port = l.Port
	changePeers(func(ps map[string]Peer) {
		p := ps[m.name]
		p.Addrs = []string{fmt.Sprintf("127.0.0.1:%d", l.Port)}
		ps[m.name] = p
	})
	peerAt.Delete(m.name)
}
