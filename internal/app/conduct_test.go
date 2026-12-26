package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A ticket that came home in review waits for its part's merge: until that has landed nobody can accept it, so it
// starts no reviewer and is no work left for --until-idle. Another ticket in review beside it still starts one.
func TestReviewWaitsForTheMerge(t *testing.T) {
	dir := t.TempDir()
	launches := filepath.Join(dir, "launches")
	fake := filepath.Join(dir, "fake-claude")
	write(t, fake, "#!/bin/bash\necho \"$SWAIRM_AS\" >> "+launches+"\necho '{\"type\":\"result\",\"total_cost_usd\":0,\"result\":\"done\"}'\n")
	os.Chmod(fake, 0o755)
	d := newRepo(t, `{"agent": "`+fake+`"}`)
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	putTicket(t, r, Ticket{ID: "merge-1", Title: "merge", Merges: "abc", Live: Live{State: Hold, HoldReason: "later"}})
	putTicket(t, r, Ticket{ID: "home", Title: "came home", Deps: List{"merge-1"}, Live: Live{State: InReview}})

	// conducted runs the supervisor until it is idle and returns the agents it started, in all.
	conducted := func() string {
		t.Helper()
		out, c := sw(t, d, "", "conduct", "--here", "--until-idle", "--for", "1")
		must(t, "STOPPED", out, c)
		b, _ := os.ReadFile(launches)
		return strings.Join(strings.Fields(string(b)), " ")
	}
	pending := func() bool { return (&supervisor{e: &Env{Out: os.Stderr}, r: r}).pending() }

	if pending() {
		t.Fatal("a ticket that waits for its merge keeps the supervisor going")
	}
	if got := conducted(); got != "" {
		t.Fatalf("started for a ticket that waits for its merge: %s", got)
	}

	putTicket(t, r, Ticket{ID: "other", Title: "built here", Live: Live{State: InReview}})
	if key := reviewKey(r.all()); key != "other" || !pending() {
		t.Fatalf("to review: %q", key)
	}
	r.update("other", func(t *Ticket) error { t.State = Landed; return nil })

	r.update("merge-1", func(t *Ticket) error { t.State = Landed; return nil })
	if !pending() {
		t.Fatal("the merge landed and the review is not work")
	}
	if got := conducted(); got != "reviewer" {
		t.Fatalf("started once the merge landed: %q", got)
	}
}
