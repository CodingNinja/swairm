package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every lane busy and a builder waits on a ticket that has not started: that ticket starts beside the full lanes,
// in the waiting builder's place, and nothing else does.
func TestWaitingBuilderLendsItsLane(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 30\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--priority", "1")
	for _, id := range []string{"b", "x"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id, "--priority", "3")
	}
	r, _ := openRepo(d)
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, x := range s.agents {
			stopPid(x.a.Pid)
		}
	}()
	s.fill()
	if s.count("builder") != 1 {
		t.Fatalf("%d builders in one lane", s.count("builder"))
	}
	s.fill() // full, and nobody waits: nothing more starts
	if s.count("builder") != 1 {
		t.Fatalf("a builder started beside a full lane nobody lent: %d", s.count("builder"))
	}
	os.MkdirAll(r.p("waits"), 0o755)
	writeJSON(r.p("waits", "a.json"), waitRec{Who: "a", Conds: []string{"landed:x"}, Since: time.Now(), Pid: os.Getpid()})
	s.fill()
	s.fill()
	got := map[string]bool{}
	for _, x := range s.agents {
		got[x.a.Ticket] = x.a.Role == "builder"
	}
	if !got["a"] || !got["x"] || got["b"] || s.count("builder") != 2 {
		t.Fatalf("builders on %v, want a (waiting) and x (lent its lane) only", got)
	}
	must(t, "LANE x starts beside the 1 full lanes", readFile(r.p("events.log")), 0)
	// Run by hand, start --next is not limited to what is lent.
	out, _ := sw(t, d, "", "start", "--next")
	if !strings.Contains(out, "STARTED b") {
		t.Fatalf("start --next by hand: %s", out)
	}
}
