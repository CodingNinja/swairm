package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFailingTestsFromLog(t *testing.T) {
	log := "tests/a.py ..F\n" +
		"FAILED tests/a.py::test_x[ensemble-wind-small] - AssertionError: no\n" +
		"ERROR tests/b.py::test_y\n" +
		"FAILED tests/a.py::test_x[ensemble-wind-small] - again\n" +
		" \x1b[31mFAIL\x1b[39m  tests/map/p.test.ts > suite > one\n" +
		" FAIL  tests/map/p.test.ts > suite > two\n" +
		"some FAILED line in the middle\n"
	got := failingTests(log)
	if strings.Join(got["pytest"], ",") != "tests/a.py::test_x[ensemble-wind-small],tests/b.py::test_y" {
		t.Fatalf("pytest: %q", got["pytest"])
	}
	if strings.Join(got["vitest"], ",") != "tests/map/p.test.ts" {
		t.Fatalf("vitest: %q", got["vitest"])
	}
}

// A red gate's fix ticket checks only the tests that failed, and no ticket may check with the gate itself.
func TestFixTicketRerunsOnlyFailures(t *testing.T) {
	d := newRepo(t, `{"gate": "echo 'FAILED tests/a.py::test_x[p] - boom'; test ! -f bad.txt", "gate_at": "03:00",
	 "gate_rerun": {"pytest": "echo {tests}"}}`)
	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	write(t, filepath.Join(d, ".worktrees", "bad", "bad.txt"), "x\n")
	out, _ := sw(t, filepath.Join(d, ".worktrees", "bad"), "", "done")
	must(t, "LANDED bad", out, 0)
	out, c := sw(t, d, "", "gate")
	must(t, "fix-1", out, c)
	out, _ = sw(t, d, "", "ticket", "show", "fix-1")
	must(t, `"run": "echo 'tests/a.py::test_x[p]'"`, out, 0)
	gate := `echo 'FAILED tests/a.py::test_x[p] - boom'; test ! -f bad.txt`
	if out, c := sw(t, d, "", "ticket", "new", "--id", "g", "--title", "g", "--accept", "all :: "+gate); c == 0 || !strings.Contains(out, "the whole suite") {
		t.Fatalf("a check that is the gate must be refused, got %d %q", c, out)
	}
	if out, c := sw(t, d, "", "ticket", "set", "fix-1", "accept.a1.run="+gate); c == 0 || !strings.Contains(out, "the whole suite") {
		t.Fatalf("setting a check to the gate must be refused, got %d %q", c, out)
	}
}

// The gate is a daily job: a landing never starts it; it is due once after gate_at when landings are untested.
func TestGateDaily(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2030, 5, 10, h, m, 0, 0, time.Local) }
	landed := GateState{Since: []string{"a"}}
	if gateDue(GateState{}, "03:00", at(12, 0)) {
		t.Fatal("nothing landed: not due")
	}
	if gateDue(landed, "03:00", at(2, 59)) != true { // never ran: the previous day's 03:00 has passed
		t.Fatal("never run, landings untested: due")
	}
	ran := landed
	ran.Ran = at(3, 5)
	if gateDue(ran, "03:00", at(23, 0)) {
		t.Fatal("already ran after today's gate_at: not due again the same day")
	}
	if gateDue(ran, "03:00", at(3, 0).AddDate(0, 0, 1).Add(-time.Minute)) {
		t.Fatal("before tomorrow's gate_at: not due")
	}
	if !gateDue(ran, "03:00", at(3, 0).AddDate(0, 0, 1)) {
		t.Fatal("after tomorrow's gate_at: due")
	}
	off := landed
	off.Ran = at(3, 5).AddDate(0, 0, -3) // the machine was off for days
	if !gateDue(off, "03:00", at(9, 0)) {
		t.Fatal("a machine that was off at gate_at runs it at the next tick")
	}
	if gateDue(GateState{Ran: at(3, 5).AddDate(0, 0, -3)}, "03:00", at(9, 0)) {
		t.Fatal("nothing landed since the last run: not due")
	}
	if !gateDue(GateState{Since: []string{"a"}, Ran: at(1, 0)}, "bogus", at(9, 0)) {
		t.Fatal("a malformed gate_at falls back to the default")
	}

	// Landings, also the fix ticket's, never start the gate.
	d := newRepo(t, `{"gate": "test ! -f bad.txt", "gate_at": "03:00"}`)
	sw(t, d, "", "ticket", "new", "--id", "bad", "--title", "adds bad")
	sw(t, d, "", "start", "bad")
	wt := filepath.Join(d, ".worktrees", "bad")
	write(t, filepath.Join(wt, "bad.txt"), "x\n")
	out, _ := sw(t, wt, "", "done")
	must(t, "LANDED bad", out, 0)
	if out, _ := sw(t, d, "", "jobs"); strings.Contains(out, "gate") {
		t.Fatalf("a landing started the gate: %q", out)
	}
	out, _ = sw(t, d, "", "status")
	must(t, "1 landed since last gate (gate daily at 03:00, or swairm gate)", out, 0)
}
