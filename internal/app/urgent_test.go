package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only urgent tickets and the deps they wait for start; other work comes back when they land. Only the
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
	must(t, "NONE: only urgent tickets start now, and none is ready", out, 0) // u waits on dep; a and b are paused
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

// Taking urgent off sticks, from the board and from the owner's session: a cleared field is not put back from the
// copy of unknown keys a rewrite keeps. The same holds for every field of a ticket (the refused count was the
// other one left out), and a key swairm does not know is still kept.
func TestUrgentUndoSticks(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "u", "--title", "urgent one")
	sw(t, d, "", "ticket", "set", "u", "urgent=true")
	r, _ := openRepo(d)
	if u, _ := r.load("u"); !u.Urgent {
		t.Fatal("not marked urgent")
	}
	if out, c := r.boardAct("u", "unurgent", ""); c != 0 {
		t.Fatalf("undo on the board: %d %s", c, out)
	}
	if u, _ := r.load("u"); u.Urgent {
		t.Fatal("still urgent after the board's undo")
	}
	if out, _ := sw(t, d, "", "status"); strings.Contains(out, "URGENT") {
		t.Fatalf("status still says urgent: %s", out)
	}
	r.boardAct("u", "urgent", "")
	sw(t, d, "", "ticket", "set", "u", "urgent=false")
	if u, _ := r.load("u"); u.Urgent {
		t.Fatal("still urgent after urgent=false")
	}

	r.update("u", func(t *Ticket) error {
		t.Refused, t.RefusedOn, t.Extra["size"] = 2, "a1", json.RawMessage(`"L"`)
		return nil
	})
	r.update("u", func(t *Ticket) error { t.Refused, t.RefusedOn = 0, ""; return nil })
	u, _ := r.load("u")
	if u.Refused != 0 || u.RefusedOn != "" {
		t.Fatalf("a cleared refused count came back: %d %q", u.Refused, u.RefusedOn)
	}
	if string(u.Extra["size"]) != `"L"` {
		t.Fatalf("an unknown key was lost on rewrite: %q", u.Extra["size"])
	}
	for k := range knownFields {
		if _, ok := u.Extra[k]; ok {
			t.Fatalf("the ticket's own key %s is kept as an unknown one", k)
		}
	}
}
