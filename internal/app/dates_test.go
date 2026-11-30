package app

import (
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
