package app

import (
	"bytes"
	"os"
	"testing"
	"time"
)

// A ticket whose builder still runs is never reopened under it nor given a second builder: not when another of
// its builders ends, not when the owner releases it from hold, not when the daemon picks the next ticket.
func TestLiveBuilderKeepsItsTicket(t *testing.T) {
	d := newRepo(t, "")
	r, err := openRepoQuiet(d)
	if err != nil {
		t.Fatal(err)
	}
	out, c := sw(t, d, "", "ticket", "new", "--id", "x", "--title", "file x", "--scope", "x.txt", "--accept", "x :: test -f x.txt")
	must(t, "NEW x", out, c)
	r.update("x", func(tk *Ticket) error { tk.State = Building; return nil })

	os.MkdirAll(r.p("agents"), 0o755)
	writeJSON(r.p("agents", "builder-x-1.json"), Agent{Name: "builder-x-1", Role: "builder", Ticket: "x", Pid: os.Getpid(), Started: time.Now()})
	gone := &Agent{Name: "builder-x-2", Role: "builder", Ticket: "x", Started: time.Now().Add(-time.Hour)}
	writeJSON(r.p("agents", gone.Name+".json"), gone)
	x := &running{a: gone, prior: -1, done: make(chan struct{})}
	close(x.done)
	s := &supervisor{r: r, e: &Env{Out: &bytes.Buffer{}}, agents: map[string]*running{gone.Name: x}}
	s.reap()
	if tk := mustLoad(t, r, "x"); tk.State != Building || tk.Attempts != 0 {
		t.Fatalf("a builder ending reopened a ticket another builder still runs on: %s, %d tries", tk.State, tk.Attempts)
	}

	sw(t, d, "", "ticket", "set", "x", "state=hold", "reason=paused")
	sw(t, d, "", "ticket", "set", "x", "state=open")
	if tk := mustLoad(t, r, "x"); tk.State != Building {
		t.Fatalf("released from hold while its builder still runs: %s, want building", tk.State)
	}

	r.update("x", func(tk *Ticket) error { tk.State = Open; return nil })
	if id, err := r.claimNext(false, nil); err == nil {
		t.Fatalf("a second builder was given %s while its builder still runs", id)
	}
}
