package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Only urgent tickets and the deps they wait for start, one at a time; lanes come back when they land. Only the
// owner marks a ticket urgent, and an urgent ticket on hold holds nothing up.
func TestUrgentTicketsGoFirstAlone(t *testing.T) {
	d := newRepo(t, "")
	for _, id := range []string{"a", "b", "dep"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
	}
	sw(t, d, "", "ticket", "new", "--id", "u", "--title", "urgent one", "--deps", "dep")
	out, c := sw(t, d, "u", "ticket", "set", "u", "urgent=true")
	must(t, "REFUSED urgent is the owner's", out, c)
	t.Setenv("SWAIRM_AGENT", "1")
	out, c = sw(t, d, "", "ticket", "set", "u", "urgent=true")
	must(t, "REFUSED urgent is the owner's", out, c)
	t.Setenv("SWAIRM_AGENT", "")
	out, c = sw(t, d, "", "ticket", "set", "u", "urgent=true")
	if c != 0 {
		t.Fatalf("owner could not mark it urgent: %s", out)
	}
	out, _ = sw(t, d, "", "status")
	must(t, "URGENT dep, u:", out, 0)

	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED dep", out, 0) // what the urgent ticket waits for goes first, ahead of a and b
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "NONE: urgent dep is building", out, 0)
	r, _ := openRepo(d)
	r.update("dep", func(t *Ticket) error { t.State = Landed; return nil })
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED u", out, 0)
	r.update("u", func(t *Ticket) error { t.State = Landed; return nil })
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED a", out, 0) // urgency ended by itself when u landed

	sw(t, d, "", "ticket", "new", "--id", "h", "--title", "held")
	sw(t, d, "", "ticket", "set", "h", "urgent=true")
	sw(t, d, "", "ticket", "set", "h", "state=hold", "reason=waiting on the owner")
	out, _ = sw(t, d, "", "start", "--next")
	must(t, "STARTED b", out, 0)
}

// conduct starts an urgent ticket at once even when every lane is busy, and nothing else after it.
func TestUrgentStartsWhenLanesAreFull(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 30\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	for _, id := range []string{"a", "b", "u"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", id)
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
	sw(t, d, "", "ticket", "set", "u", "urgent=true")
	s.fill()
	s.fill()
	got := map[string]bool{}
	for _, x := range s.agents {
		got[x.a.Ticket] = x.a.Role == "builder"
	}
	if !got["a"] || !got["u"] || got["b"] || s.count("builder") != 2 {
		t.Fatalf("builders on %v, want a (already running) and u (urgent) only", got)
	}
}
