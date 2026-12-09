package app

import (
	"strings"
	"testing"
)

// A ticket the owner's own session waits on (wait ticket:<id>, not only landed:<id>) starts first, with the deps it
// still waits for, ahead of the owner's focus and of higher-priority work; status names it.
func TestOwnerWaitPutsTicketFirst(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "aa-1", "--title", "other work", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "fo-1", "--title", "focused work", "--priority", "1")
	sw(t, d, "", "ticket", "new", "--id", "zz-0", "--title", "what zz-1 needs", "--priority", "3")
	sw(t, d, "", "ticket", "new", "--id", "zz-1", "--title", "the owner waits for me", "--priority", "3", "--deps", "zz-0")
	sw(t, d, "", "focus", "id:fo-1")
	done := make(chan string)
	go func() { out, _ := sw(t, d, "", "wait", "--for", "0.05", "ticket:zz-1"); done <- out }()
	r, _ := openRepo(d)
	reached(func() bool { return len(r.waiting()) == 1 }) // the owner's wait is recorded
	out, _ := sw(t, d, "", "status")
	must(t, "AWAITED zz-0 zz-1", out, 0)
	out, c := sw(t, d, "", "start", "--next")
	must(t, "STARTED zz-0", out, c)
	if got := <-done; !strings.Contains(got, "RUNNING nothing yet") {
		t.Fatalf("the wait should end at its deadline: %s", got)
	}
	// Between the wait ending at its deadline and being asked again, the ticket keeps its place.
	sw(t, d, "", "ticket", "set", "zz-0", "state=landed")
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED zz-1", out, c)
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED fo-1", out, c)
}
