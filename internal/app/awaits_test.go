package app

import (
	"strings"
	"testing"
	"time"
)

// A builder that ends while it waits on another ticket's file (BLOCKED) does not get its ticket restarted only to
// wait again in a lane: the ticket waits, with no try counted, until the file is free, and then starts as usual.
func TestABuilderThatEndsWaitingLeavesItsTicketWaiting(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 2}`)
	sw(t, d, "", "ticket", "new", "--id", "holder", "--title", "holder", "--scope", "src/shared.go")
	sw(t, d, "", "ticket", "new", "--id", "w", "--title", "w", "--scope", "src/w.go")
	r := mustRepo(t, d)
	r.update("w", func(t *Ticket) error { t.NotBefore = time.Now().Add(time.Hour); return nil })
	out, code := sw(t, d, "", "start", "holder")
	must(t, "STARTED holder", out, code)
	r.update("w", func(t *Ticket) error { t.NotBefore = time.Time{}; return nil })
	s, x := builderOn(t, r, "w")
	out, code = sw(t, d, "w", "wait", "--for", "0.01", "free:src/shared.go")
	must(t, "RUNNING", out, code)
	stopPid(x.a.Pid) // it saved and ended BLOCKED
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the builder did not end")
	}
	s.reap()
	w := mustLoad(t, r, "w")
	if w.State != Open || w.Attempts != 0 || !w.NotBefore.IsZero() || w.Awaits == nil || w.Awaits.Conds[0] != "free:src/shared.go" {
		t.Fatalf("after ending in a wait: state %s, attempts %d, not_before %v, awaits %+v", w.State, w.Attempts, w.NotBefore, w.Awaits)
	}
	if n := w.Dates; !strings.Contains(n[len(n)-1].Note, "ended waiting on free:src/shared.go; no try is counted") {
		t.Fatalf("the reopening does not say why: %+v", n[len(n)-1])
	}
	r.touch("holder")
	if id, err := r.claimNext(false, nil); err == nil || !strings.Contains(err.Error(), "1 on what their last builder waited for") {
		t.Fatalf("claimed %q (%v) while w's file is still held", id, err)
	}
	out, code = sw(t, d, "", "start", "w")
	must(t, "WAITING w: its last builder ended waiting on free:src/shared.go", out, code)
	out, code = sw(t, d, "", "status")
	must(t, "w on free:src/shared.go (holder)", out, code)
	must(t, "AWAITED holder", out, code)
	r.update("holder", func(t *Ticket) error { t.State = Landed; return nil })
	if id, err := r.claimNext(false, nil); err != nil || id != "w" {
		t.Fatalf("once the file is free the next ticket is %q (%v), want w", id, err)
	}
	if w := mustLoad(t, r, "w"); w.Awaits != nil {
		t.Fatalf("starting it kept what it waited on: %+v", w.Awaits)
	}
}

// A builder whose wait ended because what it waited on came about leaves nothing behind: its later end is an
// ordinary failed try.
func TestAMetWaitLeavesNothing(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "w", "--title", "w", "--scope", "src/w.go")
	r := mustRepo(t, d)
	s, x := builderOn(t, r, "w")
	out, code := sw(t, d, "w", "wait", "--for", "0.01", "free:src/free.go")
	must(t, "FREE src/free.go", out, code)
	stopPid(x.a.Pid)
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the builder did not end")
	}
	s.reap()
	if w := mustLoad(t, r, "w"); w.Awaits != nil || w.Attempts != 1 {
		t.Fatalf("after a met wait: awaits %+v, attempts %d", w.Awaits, w.Attempts)
	}
}
