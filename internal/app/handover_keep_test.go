package app

import (
	"strings"
	"testing"
	"time"
)

// A builder that ends at its context limit hands its ticket over: that is the same work going on, not a failed try.
// The ticket has no back-off, keeps its files against a ticket that shares one, and starts before a ticket that
// would otherwise go first. A builder that ends without a wrap-up still backs off and gives its files up.
func TestHandOverKeepsFilesAndStartsFirst(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "big", "--title", "big", "--scope", "src/a.go,docs/index.md", "--priority", "2")
	sw(t, d, "", "ticket", "new", "--id", "thief", "--title", "thief", "--scope", "src/a.go", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "other", "--title", "other", "--scope", "src/b.go", "--priority", "1")
	r := mustRepo(t, d)
	r.update("thief", func(t *Ticket) error { t.NotBefore = time.Now().Add(time.Hour); return nil }) // big starts first
	r.update("other", func(t *Ticket) error { t.NotBefore = time.Now().Add(time.Hour); return nil })
	s, x := builderOn(t, r, "big")
	r.update("thief", func(t *Ticket) error { t.NotBefore = time.Time{}; return nil })
	r.update("other", func(t *Ticket) error { t.NotBefore = time.Time{}; return nil })
	x.mu.Lock()
	x.a.Context = r.Cfg.StopContext // told to wrap up and stopped: a hand-over
	s.watchOne(x)
	x.mu.Unlock()
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the builder was not stopped")
	}
	s.reap()
	big := mustLoad(t, r, "big")
	if big.State != Open || !big.NotBefore.IsZero() || !handedOver(big) || big.Attempts != 1 || big.HandOvers != 1 {
		t.Fatalf("after a hand-over: state %s, not_before %v, handed over %v, attempts %d, hand-overs %d", big.State, big.NotBefore, big.HandedOver, big.Attempts, big.HandOvers)
	}
	if n := mustLoad(t, r, "big").Dates; !strings.Contains(n[len(n)-1].Note, "handed over: the ticket keeps its files and starts first") {
		t.Fatalf("the reopening is not dated as a hand-over: %+v", n[len(n)-1])
	}
	// Its files are still its own: the ticket that shares one cannot take it, and status says who waits for what.
	ts := r.all()
	h := r.holdersOf(ts)
	if o := r.filesBusy(mustLoad(t, r, "thief"), h, r.locks(h.live)); o != "big" {
		t.Fatalf("thief may start on big's file: holder %q", o)
	}
	out, _ := sw(t, d, "", "status")
	must(t, "ready, waiting for files: thief for big (src/a.go)", out, 0)
	// It starts before the priority-1 tickets, and starting it ends the hand-over.
	if id, err := r.claimNext(false, nil); err != nil || id != "big" {
		t.Fatalf("the next ticket to start is %q (%v), want big", id, err)
	}
	if b := mustLoad(t, r, "big"); b.State != Building || !b.HandedOver.IsZero() {
		t.Fatalf("after its next start: %s, handed over %v", b.State, b.HandedOver)
	}
	// Left alone for handOverHold (the agents are off), a handed-over ticket gives its files up.
	r.update("big", func(t *Ticket) error { t.State, t.HandedOver = Open, time.Now().Add(-2*handOverHold); return nil })
	h = r.holdersOf(r.all())
	if o := r.filesBusy(mustLoad(t, r, "thief"), h, r.locks(h.live)); o != "" {
		t.Fatalf("a hand-over nobody took up still holds its files for %q", o)
	}
}

// A builder that ends with no wrap-up is a failed try as before: its ticket backs off and its files are free.
func TestAFailedTryStillBacksOff(t *testing.T) {
	d := newRepo(t, `{"agent": "`+sleeper(t)+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "f", "--title", "f", "--scope", "src/a.go")
	r := mustRepo(t, d)
	s, x := builderOn(t, r, "f")
	stopPid(x.a.Pid)
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the builder did not end")
	}
	s.reap()
	f := mustLoad(t, r, "f")
	if f.State != Open || f.NotBefore.IsZero() || handedOver(f) {
		t.Fatalf("after a failed try: state %s, not_before %v, handed over %v", f.State, f.NotBefore, f.HandedOver)
	}
	if h := r.holdersOf(r.all()); len(h.live) != 0 {
		t.Fatalf("a ticket in back-off holds files: %d holders", len(h.live))
	}
}
