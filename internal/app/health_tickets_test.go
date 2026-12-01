package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// putTicket writes a ticket as it is, dates and all, so a test can age it.
func putTicket(t *testing.T, r *Repo, tk Ticket) {
	t.Helper()
	if tk.Created.IsZero() {
		tk.Created = time.Now().Add(-30 * 24 * time.Hour)
	}
	if tk.State == "" {
		tk.State = Open
	}
	if err := writeJSON(r.ticketFile(tk.ID), tk); err != nil {
		t.Fatal(err)
	}
}

// found runs one check the way doctor does and returns its finding ids.
func found(r *Repo, name string, run func(*Repo) []Finding) []Finding {
	return runChecks(r, []healthCheck{{name, run}})
}

func ids(fs []Finding) string {
	var s []string
	for _, f := range fs {
		s = append(s, f.ID)
	}
	return strings.Join(s, " ")
}

func TestHealthTicketsRegistered(t *testing.T) {
	have := map[string]bool{}
	for _, c := range healthChecks {
		have[c.name] = true
	}
	for _, n := range []string{"ticket-deps", "ticket-scope", "ticket-stale", "ticket-overlap", "ticket-gate-check"} {
		if !have[n] {
			t.Errorf("check %s is not registered", n)
		}
	}
}

func TestHealthTicketDeps(t *testing.T) {
	_, r := healthRepo(t, `{"conduct": false}`)
	putTicket(t, r, Ticket{ID: "ok", Deps: List{"done"}})
	putTicket(t, r, Ticket{ID: "done", Live: Live{State: Landed}})
	putTicket(t, r, Ticket{ID: "gone", Deps: List{"nothere"}})
	putTicket(t, r, Ticket{ID: "dead", Live: Live{State: Cancelled}})
	putTicket(t, r, Ticket{ID: "onhold", Deps: List{"dead"}, Live: Live{State: Hold, HoldReason: "x"}})
	putTicket(t, r, Ticket{ID: "c1", Deps: List{"c2"}})
	putTicket(t, r, Ticket{ID: "c2", Deps: List{"c3"}})
	putTicket(t, r, Ticket{ID: "c3", Deps: List{"c1"}})
	putTicket(t, r, Ticket{ID: "tail", Deps: List{"c1"}}) // waits on a cycle but is not in one
	putTicket(t, r, Ticket{ID: "buildingbad", Deps: List{"nothere"}, Live: Live{State: Building}})
	putTicket(t, r, Ticket{ID: "cancelledbad", Deps: List{"nothere"}, Live: Live{State: Cancelled}})

	fs := found(r, "ticket-deps", checkTicketDeps)
	if got := ids(fs); got != "ticket-deps:c1 ticket-deps:c2 ticket-deps:c3 ticket-deps:gone ticket-deps:onhold" {
		t.Fatalf("findings: %s", got)
	}
	for _, f := range fs {
		switch f.ID {
		case "ticket-deps:gone":
			if !strings.Contains(f.Message, "nothere does not exist") {
				t.Errorf("gone: %s", f.Message)
			}
		case "ticket-deps:onhold":
			if !strings.Contains(f.Message, "dead is cancelled") {
				t.Errorf("onhold: %s", f.Message)
			}
		case "ticket-deps:c1":
			if !strings.Contains(f.Message, "c1 -> c2 -> c3 -> c1") || !strings.Contains(f.Fix, "swairm ticket set c1 deps=") {
				t.Errorf("c1: %s / %s", f.Message, f.Fix)
			}
		}
	}
}

func TestHealthTicketScope(t *testing.T) {
	d, r := healthRepo(t, `{"conduct": false}`)
	write(t, filepath.Join(d, "src", "a.go"), "package a\n")
	write(t, filepath.Join(d, "docs", "x.md"), "x\n")
	git(d, "add", "src", "docs")
	git(d, "commit", "-q", "-m", "files")
	// New files or a new folder in a folder that exists name what the ticket creates; a missing folder is a typo.
	putTicket(t, r, Ticket{ID: "good", Scope: List{"src/*.go", "docs/**", "src/new.go", "newdir/", "src/new/**", "docs/aq-01-*", "src/**/x*", "top*/**"}})
	putTicket(t, r, Ticket{ID: "typo", Scope: List{"scr/x/*.go", "src/*.go", "src/new.go"}})
	putTicket(t, r, Ticket{ID: "toplevel", Scope: List{"scr/*.go"}}) // a new top-level folder, or a typo: not said
	putTicket(t, r, Ticket{ID: "deep", Scope: List{"scr/deep/**"}})
	putTicket(t, r, Ticket{ID: "newext", Scope: List{"src/*.py"}})
	putTicket(t, r, Ticket{ID: "plain", Scope: List{"nothing/yet.go"}})
	putTicket(t, r, Ticket{ID: "heldone", Scope: List{"zzz/*"}, Live: Live{State: Hold, HoldReason: "x"}})

	got := ids(found(r, "ticket-scope", checkTicketScope))
	if got != "ticket-scope:deep:scr/deep/** ticket-scope:typo:scr/x/*.go" {
		t.Fatalf("findings: %s", got)
	}
}

func TestHealthTicketStale(t *testing.T) {
	_, r := healthRepo(t, `{"conduct": false}`)
	now := time.Now()
	day := 24 * time.Hour
	dated := func(what string, ago time.Duration) []Dated { return []Dated{{At: now.Add(-ago), What: what}} }
	future := now.Add(3 * day).Format("2006-01-02")
	past := now.Add(-2 * day).Format("2006-01-02")
	putTicket(t, r, Ticket{ID: "old", Live: Live{State: Hold, HoldReason: "waiting on the API design", Dates: dated("hold", 8*day)}})
	putTicket(t, r, Ticket{ID: "fresh", Live: Live{State: Hold, HoldReason: "later", Dates: dated("hold", 2*day)}})
	putTicket(t, r, Ticket{ID: "planned", Live: Live{State: Hold, HoldReason: "back from leave " + future, Dates: dated("hold", 20*day)}})
	putTicket(t, r, Ticket{ID: "due", Live: Live{State: Hold, HoldReason: "back from leave " + past, Dates: dated("hold", 20*day)}})
	putTicket(t, r, Ticket{ID: "words", Live: Live{State: Hold, HoldReason: "back next tuesday", Dates: dated("hold", 20*day)}})
	putTicket(t, r, Ticket{ID: "slow", Live: Live{State: InReview, Dates: dated("review", 30*time.Hour)}})
	putTicket(t, r, Ticket{ID: "quick", Live: Live{State: InReview, Dates: dated("review", 2*time.Hour)}})
	putTicket(t, r, Ticket{ID: "building", Live: Live{State: Building, Dates: dated("started", 30*day)}})

	fs := found(r, "ticket-stale", checkTicketStale)
	if got := ids(fs); got != "ticket-stale:hold ticket-stale:review" {
		t.Fatalf("findings: %s", got)
	}
	h, rv := fs[0], fs[1]
	if h.Severity != "info" || rv.Severity != "info" {
		t.Errorf("severity: %s %s", h.Severity, rv.Severity)
	}
	for _, want := range []string{"3 ticket(s)", "old (8 days: waiting on the API design)", "due (", "words ("} {
		if !strings.Contains(h.Message, want) {
			t.Errorf("hold finding lacks %q: %s", want, h.Message)
		}
	}
	for _, no := range []string{"fresh", "planned", "building"} {
		if strings.Contains(h.Message, no) {
			t.Errorf("hold finding lists %s: %s", no, h.Message)
		}
	}
	if !strings.Contains(rv.Message, "1 ticket(s)") || !strings.Contains(rv.Message, "slow (30 hours)") || strings.Contains(rv.Message, "quick") {
		t.Errorf("review finding: %s", rv.Message)
	}
	// The planned date arrives: it is flagged then.
	fs = staleTickets(r.all(), now.Add(4*day))
	if !strings.Contains(fs[0].Message, "planned (") {
		t.Errorf("a hold past its date is not flagged: %s", fs[0].Message)
	}
}

func TestHealthTicketOverlap(t *testing.T) {
	_, r := healthRepo(t, `{"conduct": false, "shared": ["go.mod"]}`)
	putTicket(t, r, Ticket{ID: "a", Scope: List{"src/a.go", "go.mod"}})
	putTicket(t, r, Ticket{ID: "b", Scope: List{"src/*.go"}})              // overlaps a, no dep
	putTicket(t, r, Ticket{ID: "c", Scope: List{"src/"}, Deps: List{"a"}}) // overlaps a but ordered
	putTicket(t, r, Ticket{ID: "d", Scope: List{"other/x.go", "go.mod"}})  // only the shared file in common with a
	putTicket(t, r, Ticket{ID: "e", Scope: List{"src/e.go"}, Deps: List{"f"}})
	putTicket(t, r, Ticket{ID: "f", Scope: List{"zzz/f.go"}, Deps: List{"c"}}) // e after f after c after a: ordered with a
	putTicket(t, r, Ticket{ID: "g", Scope: List{"src/a.go"}, Live: Live{State: Building}})

	fs := found(r, "ticket-overlap", checkTicketOverlap)
	if got := ids(fs); got != "ticket-overlap:a+b ticket-overlap:b+c ticket-overlap:b+e" {
		t.Fatalf("findings: %s", got)
	}
	if fs[0].Severity != "info" || !strings.Contains(fs[0].Fix, "swairm ticket set b deps=a") {
		t.Errorf("finding: %+v", fs[0])
	}
}

func TestHealthTicketGateCheck(t *testing.T) {
	_, r := healthRepo(t, `{"conduct": false, "gate": "make check-all"}`)
	putTicket(t, r, Ticket{ID: "old", Accept: Checks{{ID: "a1", Text: "t", Run: "go test ./x"}, {ID: "a2", Text: "all", Run: "cd sub && make check-all"}}})
	putTicket(t, r, Ticket{ID: "narrow", Accept: Checks{{ID: "a1", Text: "t", Run: "go test ./x"}}})
	putTicket(t, r, Ticket{ID: "building", Accept: Checks{{ID: "a1", Text: "all", Run: "make check-all"}}, Live: Live{State: Building}})
	putTicket(t, r, Ticket{ID: "done", Accept: Checks{{ID: "a1", Text: "all", Run: "make check-all"}}, Live: Live{State: Landed}})
	putTicket(t, r, Ticket{ID: "cancelled", Accept: Checks{{ID: "a1", Text: "all", Run: "make check-all"}}, Live: Live{State: Cancelled}})

	fs := found(r, "ticket-gate-check", checkTicketGateCheck)
	if got := ids(fs); got != "ticket-gate-check:building:a1 ticket-gate-check:old:a2" {
		t.Fatalf("findings: %s", got)
	}
	if f := fs[1]; !strings.Contains(f.Message, "`make check-all`") || !strings.Contains(f.Fix, "swairm ticket set old accept.a2.run=") {
		t.Errorf("finding: %+v", f)
	}
	// No gate set: nothing is the whole suite.
	_, r2 := healthRepo(t, `{"conduct": false}`)
	putTicket(t, r2, Ticket{ID: "x", Accept: Checks{{ID: "a1", Text: "t", Run: "make check-all"}}})
	if fs := found(r2, "ticket-gate-check", checkTicketGateCheck); len(fs) != 0 {
		t.Fatalf("without a gate: %v", fs)
	}
}
