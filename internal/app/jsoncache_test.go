package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func cacheRepo(t *testing.T) (*Repo, func(*Ticket, time.Time)) {
	t.Helper()
	r := &Repo{State: t.TempDir()}
	os.MkdirAll(r.p("tickets"), 0o755)
	put := func(tk *Ticket, mod time.Time) {
		t.Helper()
		if err := writeJSON(r.ticketFile(tk.ID), tk); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(r.ticketFile(tk.ID), mod, mod)
	}
	return r, put
}

func states(ts []*Ticket) map[string]string {
	m := map[string]string{}
	for _, t := range ts {
		m[t.ID] = t.State
	}
	return m
}

// A file whose size and time are unchanged is not read again; one written within the racy window is, even when a
// second write keeps both.
func TestAllKeepsDecodedTickets(t *testing.T) {
	r, put := cacheRepo(t)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	put(&Ticket{ID: "a", Live: Live{State: "open"}}, old)
	if s := states(r.all())["a"]; s != "open" {
		t.Fatalf("first read: %q", s)
	}
	put(&Ticket{ID: "a", Live: Live{State: "hold"}}, old) // same size, same time: taken as unchanged
	if s := states(r.all())["a"]; s != "open" {
		t.Fatalf("an unchanged file was decoded again: %q", s)
	}
	put(&Ticket{ID: "a", Live: Live{State: "hold"}}, old.Add(time.Second))
	if s := states(r.all())["a"]; s != "hold" {
		t.Fatalf("a newer file was not read: %q", s)
	}

	now := time.Now()
	put(&Ticket{ID: "b", Live: Live{State: "open"}}, now)
	r.all()
	put(&Ticket{ID: "b", Live: Live{State: "hold"}}, now) // a second write inside one timestamp tick
	if s := states(r.all())["b"]; s != "hold" {
		t.Fatalf("a racy file was trusted: %q", s)
	}

	os.Remove(r.ticketFile("a"))
	put(&Ticket{ID: "c", Live: Live{State: "open"}}, old)
	if got := states(r.all()); len(got) != 2 || got["c"] != "open" || got["a"] != "" {
		t.Fatalf("after a remove and an add: %v", got)
	}
}

// Changing a ticket all returned changes nothing the next caller gets.
func TestAllReturnsOwnCopies(t *testing.T) {
	r, put := cacheRepo(t)
	put(&Ticket{ID: "a", Deps: List{"x"}, Live: Live{State: "open", Log: []Note{{Text: "one"}},
		CheckFails: []CheckRun{{Failed: []Result{{ID: "c1"}}}}},
		Extra: map[string]json.RawMessage{"own": json.RawMessage(`"v"`)}}, time.Now().Add(-time.Hour))
	a := r.all()[0]
	a.State, a.Deps[0], a.Log[0].Text = "landed", "y", "changed"
	a.Log = append(a.Log, Note{Text: "two"})
	a.CheckFails[0].Failed[0].ID = "c2"
	a.Extra["own"][1] = 'w'
	a.Extra["new"] = json.RawMessage(`1`)
	b := r.all()[0]
	if b.State != "open" || b.Deps[0] != "x" || len(b.Log) != 1 || b.Log[0].Text != "one" ||
		b.CheckFails[0].Failed[0].ID != "c1" || string(b.Extra["own"]) != `"v"` || len(b.Extra) != 1 {
		t.Fatalf("a change to a returned ticket reached the cache: %+v", b)
	}
}

// A value read through the cache is the caller's own, an interface's maps included; a value already holding
// defaults is decoded over them, not through the cache.
func TestReadJSONOwnCopiesAndDefaults(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.json")
	os.WriteFile(f, []byte(`{"a":{"b":[1,2]},"n":1}`), 0o644)
	os.Chtimes(f, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	var m map[string]any
	readJSON(f, &m)
	m["a"].(map[string]any)["b"].([]any)[0] = 9.0
	m["n"] = 2.0
	var again map[string]any
	readJSON(f, &again)
	if again["a"].(map[string]any)["b"].([]any)[0] != 1.0 || again["n"] != 1.0 {
		t.Fatalf("a change to a read value reached the cache: %v", again)
	}
	type cfg struct{ N, Keep int }
	c := cfg{Keep: 7}
	if err := readJSON(f, &c); err != nil || c.N != 1 || c.Keep != 7 {
		t.Fatalf("defaults were not kept: %+v %v", c, err)
	}
}

// BenchmarkAll reads a copy of a real tickets directory: SWAIRM_BENCH_TICKETS=<dir holding tickets/>.
func BenchmarkAll(b *testing.B) {
	dir := os.Getenv("SWAIRM_BENCH_TICKETS")
	if dir == "" {
		b.Skip("SWAIRM_BENCH_TICKETS not set")
	}
	if _, err := os.Stat(filepath.Join(dir, "tickets")); err != nil {
		b.Skip(err)
	}
	r := &Repo{State: dir}
	r.all()
	for b.Loop() {
		r.all()
	}
}
