package app

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// sentAt records a message as sent at the given time, the way send writes one.
func sentAt(t *testing.T, r *Repo, from, to, text string, at time.Time) Msg {
	t.Helper()
	n, err := r.next("msg")
	if err != nil {
		t.Fatal(err)
	}
	m := Msg{N: n, At: at, From: from, To: to, Text: text}
	if err := writeJSON(r.p("msgs", fmt.Sprintf("%08d.json", n)), m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A message to everyone is news: a ticket that starts is shown the last day's, and never an older one, which was
// for who was at work then. What was sent to the ticket itself is on its card whatever its age (decision 0086).
func TestCardCarriesOnlyTheLastDaysMessagesToEveryone(t *testing.T) {
	d := newRepo(t, `{"conduct": false}`)
	r, _ := openRepo(d)
	sw(t, d, "", "ticket", "new", "--id", "e1", "--title", "starts later")
	old := time.Now().Add(-25 * time.Hour)
	sentAt(t, r, "main", "all", "STOP NOW: the swarm is pausing", old)
	sentAt(t, r, "conductor", "e1", "start with the parser", old)
	sentAt(t, r, "main", "all", "the test server moved to port 9000", time.Now().Add(-23*time.Hour))
	out, c := sw(t, d, "conductor", "msg", "all", "the lint job is fixed")
	must(t, "SENT 4 to all: those at work now, and tickets that start within a day.", out, c)
	must(t, "brief_common", out, c)

	out, c = sw(t, d, "", "start", "e1")
	must(t, "STARTED e1", out, c)
	for _, want := range []string{"start with the parser", "the test server moved to port 9000", "the lint job is fixed"} {
		must(t, want, out, c)
	}
	if strings.Contains(out, "STOP NOW") {
		t.Fatalf("a message to everyone over a day old is on a new card:\n%s", out)
	}
	// It is read, not waiting: the builder's next command does not bring it either.
	if ms, _ := r.unread("e1"); len(ms) != 0 {
		t.Fatalf("still unread after the card: %v", ms)
	}

	// A message to one ticket says nothing about brief_common.
	out, c = sw(t, d, "conductor", "msg", "e1", "one more thing")
	if strings.TrimSpace(out) != "SENT 5 to e1" {
		t.Fatalf("msg to a ticket: exit %d: %q", c, out)
	}
}

// A message shows its date when it was not sent today: a card listed weeks of messages with only a time each.
func TestAMessageNotFromTodayShowsItsDate(t *testing.T) {
	now := time.Now()
	m := Msg{N: 1, At: now, From: "main", To: "all", Text: "x"}
	if got, want := fmtMsg(m), "MSG main>all "+now.Format("15:04")+": x"; got != want {
		t.Fatalf("today's message: %q, want %q", got, want)
	}
	m.At = now.AddDate(0, 0, -3)
	if got, want := fmtMsg(m), "MSG main>all "+m.At.Format("01-02 15:04")+": x"; got != want {
		t.Fatalf("an older message: %q, want %q", got, want)
	}
	// The day is the reader's: a time recorded in another zone is shown in the local one.
	m.At = now.UTC()
	if got, want := fmtMsg(m), "MSG main>all "+now.Format("15:04")+": x"; got != want {
		t.Fatalf("a time in another zone: %q, want %q", got, want)
	}
}
