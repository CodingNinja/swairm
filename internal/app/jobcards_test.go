package app

import (
	"os"
	"strings"
	"testing"
	"time"
)

// A job's type is said when it starts: run --daemon makes a daemon, anything else is a oneshot, whatever its
// command; a name stuck.servers matches is a daemon too. A daemon is never stuck.
func TestJobType(t *testing.T) {
	d := newRepo(t, `{"stuck": {"servers": "^preview$"}}`)
	r := mustRepo(t, d)
	for _, run := range [][]string{
		{"run", "--bg", "--daemon", "--name", "srv", "--", "sleep", "30"},
		{"run", "--bg", "--name", "web", "--", "sleep 30 # serve --port 8000"},
		{"run", "--bg", "--name", "preview", "--", "sleep", "30"},
	} {
		if out, c := sw(t, d, "", run...); c != 0 {
			t.Fatal(out)
		}
	}
	defer func() {
		for _, n := range []string{"srv", "web", "preview"} {
			sw(t, d, "", "run", "--stop", n)
		}
	}()
	got := map[string]string{}
	for _, j := range r.boardJobs() {
		got[j.Name] = j.Type
	}
	if got["srv"] != jobDaemon || got["web"] != jobOneshot || got["preview"] != jobDaemon {
		t.Fatalf("types: %v", got)
	}
	if j, _ := r.job("srv"); j.Type != jobDaemon || j.Alone != "" {
		t.Fatalf("a daemon is recorded as one and holds no heavy_alone word: %+v", j)
	}
	// Changed after it started, and kept when the job's own process saves it.
	if out, c := sw(t, d, "", "run", "--name", "web", "--daemon"); c != 0 || !strings.Contains(out, "TYPE job:web daemon") {
		t.Fatal(out)
	}
	j, _ := r.job("web")
	j.Type = ""
	saveJob(r.jobFile("web"), &j)
	if j, _ := r.job("web"); j.Type != jobDaemon {
		t.Fatalf("saveJob keeps the type set while it runs: %q", j.Type)
	}
}

// A builder's transcript shows the messages sent to its ticket while it ran and since the ticket's last builder
// ended, marked unread while it runs and has not read them; not those to other tickets or from itself.
func TestAgentMsgs(t *testing.T) {
	d := newRepo(t, "")
	r := mustRepo(t, d)
	sw(t, d, "", "ticket", "new", "--id", "t-1", "--title", "t")
	os.MkdirAll(r.p("agents"), 0o755)
	now := time.Now()
	writeJSON(r.p("agents", "builder-t-1-1.json"), Agent{Name: "builder-t-1-1", Role: "builder", Ticket: "t-1", Started: now.Add(-3 * time.Hour), Ended: now.Add(-2 * time.Hour)})
	at := func(m Msg, ago time.Duration) {
		m.At = now.Add(-ago)
		writeJSON(r.p("msgs", "00000"+string(rune('0'+m.N))+".json"), m)
	}
	os.MkdirAll(r.p("msgs"), 0o755)
	at(Msg{N: 1, From: "human", To: "t-1", Text: "old, for the first builder"}, 150*time.Minute)
	at(Msg{N: 2, From: "human", To: "t-1", Text: "for the next builder"}, 90*time.Minute)
	at(Msg{N: 3, From: "swairm", To: "t-1", Text: "HURRY"}, 30*time.Minute)
	at(Msg{N: 4, From: "human", To: "t-2", Text: "someone else's"}, 20*time.Minute)
	at(Msg{N: 5, From: "t-1", To: "t-1", Text: "its own"}, 10*time.Minute)
	at(Msg{N: 6, From: "gate", To: "all", Text: "RED"}, 5*time.Minute)
	r.markSeen("t-1", 3)

	a := Agent{Name: "builder-t-1-2", Role: "builder", Ticket: "t-1", Started: now.Add(-time.Hour)}
	ms := r.agentMsgs(a, true)
	var got []int
	for _, m := range ms {
		got = append(got, m.N)
		if m.Unread != (m.N > 3) {
			t.Errorf("message %d unread=%v", m.N, m.Unread)
		}
	}
	if len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 6 {
		t.Fatalf("want messages 2, 3 and 6: %v", got)
	}
	if ms := r.agentMsgs(a, false); ms[2].Unread {
		t.Error("an agent that has ended has nothing unread")
	}
}
