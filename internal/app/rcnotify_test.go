package app

import (
	"os"
	"strings"
	"testing"
)

func TestRCNotify(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	_, _, seen := heraldStub(t)
	startReply = func(*Repo, int, string) {}
	stub := heraldPath
	r := rcProj(t)
	p := r.Name()
	q := Question{N: 1, From: "t1", To: "human", Text: "Go on?"}

	tell := func() {
		r.notify("message", "t1", "title", "hello")
		r.notify("alert", "t1", "title", "look")
		r.notifyQuestion(q)
		r.notifyAsked(Question{N: 2, From: "t1", To: "t2", Text: "asked?"})
		r.announce(&Ticket{ID: "t1"}, []Dated{{What: "landed"}})
	}
	none := func(why string) {
		t.Helper()
		tell()
		if ev := rcQueue(); len(ev) != 0 {
			t.Fatalf("%s: %+v", why, ev)
		}
	}
	none("rc off")
	rcSet(t, "rc=true")
	r.Cfg.NotifyTags = []string{"landed"}
	none("not ticked")
	r.Cfg.NotifyTags = defaultNotifyTags()
	t.Setenv("SWAIRM_NO_NOTIFY", "1")
	none("SWAIRM_NO_NOTIFY")
	t.Setenv("SWAIRM_NO_NOTIFY", "")

	for _, c := range []struct {
		name, notify string
		herald       func() string
	}{
		{"herald", "", stub},
		{"notify command", "true", stub},
		{"neither", "", func() string { return "" }},
	} {
		r.Cfg.Notify, heraldPath = c.notify, c.herald
		tell()
		ev := rcQueue()
		if len(ev) != 3 {
			t.Fatalf("%s: %+v", c.name, ev)
		}
		for i, want := range []rcEvent{
			{Project: p, Kind: "message", Who: "t1", Text: "hello"},
			{Project: p, Kind: "alert", Who: "t1", Text: "look"},
			{Project: p, Kind: "question", N: 1, Who: "t1", Text: "Go on?"},
		} {
			got := ev[i]
			got.At = want.At
			if got != want {
				t.Fatalf("%s: event %d is %+v, want %+v", c.name, i, got, want)
			}
		}
		if c.name == "herald" {
			seen("--message hello") // Herald still tells first
		}
		for _, f := range listJSON(rcEventDir()) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
	}

	// One from a project built on another machine is queued too.
	r.tellFrom(awayMark{On: "other"}, outNote{Kind: "message", ID: "t3", Title: "title", Message: "from there"})
	if ev := rcQueue(); len(ev) != 1 || ev[0].Text != "from there" {
		t.Fatalf("from another machine: %+v", ev)
	}
}

func TestRCNotifyAnswered(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	t.Setenv("SWAIRM_AGENT", "")
	heraldStub(t)
	startReply = func(*Repo, int, string) {}
	r := rcProj(t)
	rcSet(t, "rc=true")

	// Here.
	rcAsk(t, r, 1, "Here?", "")
	rcAsk(t, r, 2, "Still open?", "")
	if s := rcStatus(rcState{Phase: rcOn}); !strings.Contains(s, "(2 questions wait)") {
		t.Fatalf("status: %s", s)
	}
	if _, err := r.answer(1, "human", "yes", false); err != nil {
		t.Fatal(err)
	}
	if ev := rcQueue(); len(ev) != 1 || ev[0].N != 2 {
		t.Fatalf("answered here: %+v", ev)
	}

	// On the machine that builds the project, which has this one take the question back.
	away := awayMark{On: "other"}
	r.tellFrom(away, outNote{Kind: "question", ID: "t1", Q: &Question{N: 3, From: "t1", To: "human", Text: "There?"}})
	if ev := rcQueue(); len(ev) != 2 || ev[1].N != 3 {
		t.Fatalf("asked there: %+v", ev)
	}
	left := rcQueue()[1]
	r.tellFrom(away, outNote{Withdraw: 3})
	if ev := rcQueue(); len(ev) != 1 || ev[0].N != 2 {
		t.Fatalf("answered there: %+v", ev)
	}
	// And the watcher sees the copy here as answered, should the event still be queued.
	if _, state := rcLine(left); state != rcDrop {
		t.Fatalf("answered there: the watcher gets %d", state)
	}
}
