package app

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Each failed run of a ticket's checks is kept with why it failed (the end of each failed check's output), as a
// date linked to the run, and in its builder's transcript; a run that passes adds nothing, and only the newest
// checkRunsKept are kept.
func TestFailedCheckRunsAreKept(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "f", "--title", "f", "--accept", "builds :: echo compiling; echo 'error: x is undefined'; exit 3", "--accept", "passes :: true")
	sw(t, d, "", "start", "f")
	wt := filepath.Join(d, ".worktrees", "f")
	r, _ := openRepo(d)
	a := Agent{Name: "builder-f-1", Role: "builder", Ticket: "f", Started: time.Now().Add(-time.Minute)}
	out, c := sw(t, wt, "f", "_checks", "f", rev(wt, "HEAD"))
	must(t, "a1 exit 3", out, c)
	tk, _ := r.load("f")
	if len(tk.CheckFails) != 1 || len(tk.CheckFails[0].Failed) != 1 || !strings.Contains(tk.CheckFails[0].Failed[0].Tail, "error: x is undefined") {
		t.Fatalf("the failed run is not kept with its output: %+v", tk.CheckFails)
	}
	if tk.Results[0].Tail != "" {
		t.Fatal("the output is in the results too: every poll would carry it")
	}
	last := tk.Dates[len(tk.Dates)-1]
	if last.What != "checks failed" || !strings.Contains(last.Note, "a1 exit 3: error: x is undefined") || last.Link == nil ||
		last.Link.Kind != "check" || last.Link.Ref != strconv.FormatInt(tk.CheckFails[0].At.UnixMilli(), 10) {
		t.Fatalf("no date linked to the run: %+v %+v", last, last.Link)
	}
	if got := boardDates(tk); len(got[len(got)-1]) != 5 || len(got[0]) != 4 {
		t.Fatalf("the board's dates do not carry the link only where there is one: %v", got)
	}
	cs := r.agentChecks(a)
	if len(cs) != 1 || cs[0].Failed[0].Text != "builds" || !strings.Contains(cs[0].Failed[0].Run, "exit 3") {
		t.Fatalf("the transcript does not show the run: %+v", cs)
	}
	for range checkRunsKept + 2 {
		sw(t, wt, "f", "_checks", "f", rev(wt, "HEAD"))
	}
	tk, _ = r.load("f")
	if len(tk.CheckFails) != checkRunsKept {
		t.Fatalf("kept %d runs, want %d", len(tk.CheckFails), checkRunsKept)
	}
	if fs := checkFails(tk); !fs[0].At.After(fs[1].At) {
		t.Fatal("the board's runs are not newest first")
	}
	fails := func(tk *Ticket) (n int) {
		for _, x := range tk.Dates {
			if x.What == "checks failed" {
				n++
			}
		}
		return n
	}
	before := fails(tk)
	sw(t, d, "", "ticket", "set", "f", "accept.a1.run=true")
	sw(t, wt, "f", "_checks", "f", rev(wt, "HEAD"))
	tk, _ = r.load("f")
	if fails(tk) != before || tk.CheckFails[len(tk.CheckFails)-1].At.IsZero() || len(tk.CheckFails) != checkRunsKept {
		t.Fatalf("a passing run was recorded as failed: %d runs, %d dates", len(tk.CheckFails), fails(tk))
	}
}
