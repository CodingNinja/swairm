package app

import (
	"os"
	"testing"
	"time"
)

// Focused tickets go first, then other ready work starts while they are still building.
func TestFocusedTicketsLeaveOtherWorkEligible(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "aa", "--title", "other", "--priority", "1")
	for _, id := range []string{"u1", "u2", "u3", "u4", "u5"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id, "--priority", "3")
		sw(t, d, "", "focus", "id:"+id)
	}
	for _, id := range []string{"u1", "u2", "u3", "u4", "u5"} {
		out, c := sw(t, d, "", "start", "--next")
		must(t, "STARTED "+id, out, c)
	}
	r, _ := openRepo(d)
	if next := r.nextUp(r.all()); len(next) != 1 || next[0] != "aa" {
		t.Fatalf("board must show other ready work while focused tickets build: %v", next)
	}
	out, c := sw(t, d, "", "start", "--next")
	must(t, "STARTED aa", out, c)
}

// The order: a red base's fix, a ticket someone waits on, the owner's focus, the rest. Within focused
// work the head of the longest chain goes first, whatever its priority; the rest go by priority.
func TestStartOrder(t *testing.T) {
	d := newRepo(t, "")
	n := func(id, prio string, more ...string) {
		sw(t, d, "", append([]string{"ticket", "new", "--id", id, "--title", id, "--priority", prio}, more...)...)
	}
	n("r1", "1")
	n("r2", "2")
	n("r0", "3", "--deps", "")
	n("rx", "3", "--deps", "r0") // r0 heads a chain of two, but the rest go by priority first
	n("fo", "3")
	n("aw", "3")
	n("fx", "3", "--milestone", "fix")
	n("c0", "3")
	n("c1", "3", "--deps", "c0")
	n("u", "3", "--deps", "c1")
	n("x", "1")
	sw(t, d, "", "focus", "id:u")
	sw(t, d, "", "focus", "id:x")
	sw(t, d, "", "focus", "id:fo")
	r, _ := openRepo(d)
	os.MkdirAll(r.p("waits"), 0o755)
	writeJSON(r.p("waits", "someone.json"), waitRec{Who: "someone", Conds: []string{"ticket:aw"}, Since: time.Now(), Pid: os.Getpid()})
	land := func(id string) { r.update(id, func(t *Ticket) error { t.State = Landed; return nil }) }
	for _, want := range []string{"fx", "aw", "c0", "x"} { // c0 heads a chain of three focused tickets; x is priority 1 but alone
		out, c := sw(t, d, "", "start", "--next")
		must(t, "STARTED "+want, out, c)
	}
	land("c0")
	land("x")
	out, c := sw(t, d, "", "start", "--next")
	must(t, "STARTED c1", out, c)
	land("c1")
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED fo", out, c)
	land("fo")
	for _, want := range []string{"u", "r1", "r2", "r0", "rx"} {
		out, c := sw(t, d, "", "start", "--next")
		must(t, "STARTED "+want, out, c)
		if want == "r0" {
			land("r0")
		}
	}
}
