package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A ticket's dates record what happened to it as the commands that change it run: one entry each, in order, with
// the note that says why where there is one. A ticket written before dates began starts from its kept times.
func TestTicketDates(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "r", "--title", "needs eyes", "--accept", "the docs read well")
	sw(t, d, "main", "ticket", "set", "r", "title=needs more eyes", "priority=1")
	sw(t, d, "main", "ticket", "set", "r", "urgent=true")
	sw(t, d, "human", "msg", "r", "use the short name")
	sw(t, d, "", "start", "r")
	wt := filepath.Join(d, ".worktrees", "r")
	write(t, filepath.Join(wt, "README.md"), "hi\n")
	sw(t, wt, "", "done", "wrote docs")
	sw(t, d, "reviewer", "review", "r", "bounce", "say more than hi")
	sw(t, d, "main", "ticket", "set", "r", "state=hold", "reason=waiting on the owner")
	sw(t, d, "main", "ticket", "set", "r", "state=open")
	r := mustRepo(t, d)
	tk, _ := r.load("r")
	var got []string
	for _, x := range tk.Dates {
		got = append(got, x.What+":"+x.Note)
	}
	want := []string{"created:", "modified:priority, title", "updated:marked urgent", "messaged:from human: use the short name",
		"started:", "review:", "bounced:say more than hi", "hold:waiting on the owner", "released:"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("dates:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for i := 1; i < len(tk.Dates); i++ {
		if tk.Dates[i].At.Before(tk.Dates[i-1].At) {
			t.Fatalf("dates out of order: %+v", tk.Dates)
		}
	}
	t.Setenv("SWAIRM_AGENT", "builder-1")
	if out, _ := sw(t, d, "", "ticket", "show", "r"); strings.Contains(out, `"dates"`) {
		t.Fatal("an agent's ticket show carries the dates")
	}

	// written before dates began: created and started come from its times, then what happens next
	f := r.ticketFile("r")
	var m map[string]any
	b, _ := os.ReadFile(f)
	json.Unmarshal(b, &m)
	delete(m, "dates")
	m["created"], m["started"] = time.Now().Add(-4*24*time.Hour), time.Now().Add(-time.Hour)
	b, _ = json.Marshal(m)
	os.WriteFile(f, b, 0o644)
	if bd := boardDates(mustLoad(t, r, "r")); len(bd) != 2 || bd[0][1] != "created" || bd[1][1] != "started" {
		t.Fatalf("an old ticket's card: %v", bd)
	}
	t.Setenv("SWAIRM_AGENT", "")
	sw(t, d, "main", "ticket", "set", "r", "state=cancelled")
	if tk := mustLoad(t, r, "r"); len(tk.Dates) != 3 || tk.Dates[2].What != "cancelled" {
		t.Fatalf("an old ticket's dates after a change: %+v", tk.Dates)
	}
}

func mustLoad(t *testing.T, r *Repo, id string) *Ticket {
	t.Helper()
	tk, err := r.load(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// What swairm and the agents do to a ticket is dated with who did it, also when it does not change the ticket's
// file: a builder stopped for its context and the ticket going back, a stale ticket taken over, the conductor's
// change and answer, swairm's word to a builder, a focus set and ended, the deps an urgent ticket makes urgent.
func TestDatesSayWhoDidIt(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-claude")
	write(t, fake, "#!/bin/bash\nsleep 30\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`", "lanes": 1}`)
	sw(t, d, "", "epic", "new", "web", "--brief", "the app in a browser")
	sw(t, d, "", "ticket", "new", "--id", "a", "--title", "a", "--epic", "web", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "b", "--title", "b", "--epic", "web", "--deps", "c")
	sw(t, d, "", "ticket", "new", "--id", "c", "--title", "c")
	r := mustRepo(t, d)
	s, err := newSupervisor(r, &Env{Out: &bytes.Buffer{}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	s.fill()
	var x *running
	for _, y := range s.agents {
		x = y
	}
	if x == nil || x.a.Ticket != "a" {
		t.Fatalf("no builder on a: %v", s.agents)
	}
	x.mu.Lock()
	x.a.Context = r.Cfg.StopContext
	s.watchOne(x)
	x.mu.Unlock()
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the builder was not stopped")
	}
	s.reap()
	whats := func(id string) []string {
		var out []string
		for _, x := range mustLoad(t, r, id).Dates {
			out = append(out, x.What+"|"+x.By+"|"+x.Note)
		}
		return out
	}
	has := func(id, want string) {
		t.Helper()
		for _, w := range whats(id) {
			if strings.Contains(w, want) {
				return
			}
		}
		t.Fatalf("%s's dates have no %q:\n%s", id, want, strings.Join(whats(id), "\n"))
	}
	name := x.a.Name
	has("a", "started|swairm|")
	has("a", "messaged|swairm|from swairm: WRAP UP")
	has("a", "stopped|swairm|"+name+" went on past WRAP UP and was stopped")
	has("a", "reopened|swairm|"+name+" ended without finishing")

	// a stale ticket taken over by hand
	sw(t, d, "", "ticket", "set", "c", "priority=1")
	sw(t, d, "", "start", "c")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(r.p("alive", "c"), old, old)
	sw(t, d, "", "start", "c")
	has("c", "modified|owner|priority")
	has("c", "resumed|owner|its builder was last heard from")

	// the conductor's change and answer, a builder's question
	sw(t, filepath.Join(d, ".worktrees", "c"), "", "ask", "conductor", "which colour?")
	t.Setenv("SWAIRM_AGENT", "conductor-7")
	sw(t, d, "conductor", "ticket", "set", "b", "priority=3")
	sw(t, d, "conductor", "answer", "1", "blue")
	t.Setenv("SWAIRM_AGENT", "")
	has("b", "modified|conductor-7|priority")
	has("c", "asked|")
	has("c", "answered|conductor-7|Q1 by conductor: blue")

	// a focus, from the board, and the deps an urgent ticket makes urgent
	if out, c := r.boardAct("b", "focus", ""); c != 0 {
		t.Fatalf("focus on b: %s", out)
	}
	has("b", "focus|owner|in the focus id:b")
	has("c", "focus|owner|in the focus id:b") // b waits for c
	sw(t, d, "", "focus", "off")
	has("b", "focus|owner|focus id:b ended")
	sw(t, d, "", "ticket", "set", "b", "urgent=true")
	has("c", "updated|owner|needed by urgent b")
	if bd := boardDates(mustLoad(t, r, "c")); bd[len(bd)-1][3] != "owner" {
		t.Fatalf("the board's dates leave out who: %v", bd[len(bd)-1])
	}
}
