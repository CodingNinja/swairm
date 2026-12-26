package app

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// sendAway puts a ticket in the state a sent part leaves it in here.
func sendAway(t *testing.T, r *Repo, id, on string, there *There) {
	t.Helper()
	if _, err := r.update(id, func(t *Ticket) error {
		t.State, t.On, t.There = Away, on, there
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A ticket another machine builds is left alone here, whatever it held when it left: a builder gone quiet, a file
// by scope and by lock, a place in the focus, someone waiting on it.
func TestAwayTicketIsLeftAlone(t *testing.T) {
	d := newRepo(t, "")
	r := mustRepo(t, d)
	sw(t, d, "", "ticket", "new", "--id", "gone", "--title", "gone", "--scope", "src/**", "--priority", "1", "--labels", "x")
	out, c := sw(t, d, "", "start", "gone")
	must(t, "STARTED gone", out, c)
	if busy := r.claimFiles("gone", []string{"other.txt"}); len(busy) > 0 {
		t.Fatal(busy)
	}
	if r.owner("src/a.go", "x") != "gone" || r.owner("other.txt", "x") != "gone" {
		t.Fatal("a building ticket owns its files: the rest of this test would prove nothing")
	}
	old := time.Now().Add(-5 * time.Hour)
	os.Chtimes(r.p("alive", "gone"), old, old) // its builder is quiet: a building ticket would be taken over
	waitFor(t, r, "w", "main", time.Hour, "landed:gone")
	sw(t, d, "", "focus", "label:x")
	sendAway(t, r, "gone", "desk", &There{State: Building})
	sw(t, d, "", "ticket", "new", "--id", "next", "--title", "waits for it", "--deps", "gone", "--labels", "x")

	for _, args := range [][]string{{"start", "gone"}, {"start", "gone", "--force"}} {
		if out, c := sw(t, d, "", args...); c != 1 || !strings.Contains(out, "AWAY gone is built on desk") {
			t.Fatalf("%v: %d %s", args, c, out)
		}
	}
	out, c = sw(t, d, "", "start", "--next")
	must(t, "NONE ready (1 waiting on deps, 0 on files a building ticket owns, 0 building)", out, c)
	if id, err := r.claimNext(true, nil); err == nil { // a waiting builder's lane is lent to nothing of it
		t.Fatal("lent a lane to " + id)
	}
	if a := mustLoad(t, r, "gone"); holding(a) || live(a) {
		t.Fatal("an away ticket holds its files")
	}
	for _, f := range []string{"src/a.go", "other.txt"} {
		if o := r.owner(f, "x"); o != "" {
			t.Fatalf("%s is owned by %s", f, o)
		}
	}
	sw(t, d, "", "ticket", "new", "--id", "same", "--title", "same files", "--scope", "src/**")
	out, c = sw(t, d, "", "start", "--next")
	must(t, "STARTED same", out, c)

	if hs := r.holdups(r.all()); slices.ContainsFunc(hs, func(h holdup) bool { return h.Blocker == "gone" }) {
		t.Fatalf("hurried: %+v", hs)
	}
	if ss := r.suspects(time.Now().Add(100 * time.Hour)); slices.ContainsFunc(ss, func(s suspect) bool { return s.Ticket == "gone" }) {
		t.Fatalf("looked at as stuck: %+v", ss)
	}
	s := &supervisor{e: &Env{Out: os.Stderr}, r: r}
	r.update("same", func(t *Ticket) error { t.State = Landed; return nil })
	if s.pending() {
		t.Fatal("the supervisor still has work with only an away ticket and one that waits for it")
	}

	out, _ = sw(t, d, "", "doctor", "--fix")
	if strings.Contains(out, "gone building") {
		t.Fatalf("doctor returned it to ready:\n%s", out)
	}
	r.unclaim("gone") // a start that failed after it was sent
	if a := mustLoad(t, r, "gone"); a.State != Away || a.On != "desk" || a.There == nil {
		t.Fatalf("doctor or a failed start changed it: %+v", a.Live)
	}

	// The health checks: a long hold, a long review and overlapping scopes are the other machine's to report.
	putTicket(t, r, Ticket{ID: "gone2", Title: "g", Scope: List{"src/**"}, Live: Live{State: Away, On: "desk", HoldReason: "later",
		There: &There{State: Hold}, Dates: []Dated{{At: old.Add(-900 * time.Hour), What: "hold"}, {At: old.Add(-900 * time.Hour), What: "review"}}}})
	sw(t, d, "", "ticket", "new", "--id", "over", "--title", "same files again", "--scope", "src/**")
	for n, run := range map[string]func(*Repo) []Finding{"stale": checkTicketStale, "overlap": checkTicketOverlap, "scope": checkTicketScope, "gate": checkTicketGateCheck} {
		for _, f := range run(r) {
			if strings.Contains(f.ID+f.Message, "gone") {
				t.Errorf("%s: %+v", n, f)
			}
		}
	}

	if st := shown(mustLoad(t, r, "next"), byID(r.all())); st != "waiting" {
		t.Fatalf("a ticket that waits for it is %s", st)
	}
	out, c = sw(t, d, "", "start", "next")
	must(t, "WAITING next needs gone", out, c)
	if n := r.unfinished(); n != 4 { // gone, gone2, next, over
		t.Fatalf("unfinished: %d", n)
	}
	// A schedule cannot take it, not even by name.
	out, c = sw(t, d, "", "schedule", "2h", "label:x")
	must(t, "LEFT as they are: gone away (built on desk)", out, c)
	out, _ = sw(t, d, "", "schedule", "2h", "id:gone")
	must(t, "NONE no open ticket matches", out, 0)
	if a := mustLoad(t, r, "gone"); a.State != Away {
		t.Fatalf("a schedule made it %s", a.State)
	}
}

func TestAwayIsAState(t *testing.T) {
	d := newRepo(t, "")
	r := mustRepo(t, d)
	for _, id := range []string{"a", "b", "c"} {
		sw(t, d, "", "ticket", "new", "--id", id, "--title", "ticket "+id)
	}
	sw(t, d, "", "ticket", "set", "b", "state=hold", "reason=needs a key")
	sendAway(t, r, "a", "desk", &There{State: Building, Shown: Building, Heard: time.Now().Add(-3 * time.Minute), At: time.Now(), Agent: "a-1"})
	sendAway(t, r, "b", "desk", nil)

	if !validState(Away) || !strings.Contains(string(ticketsSchema), `"cancelled", "away"]`) {
		t.Fatal("away is not a state of the ticket file")
	}
	out, c := sw(t, d, "", "ticket", "list")
	must(t, "ticket a (on desk: building, heard 3m ago)", out, c)
	must(t, "ticket b (on desk)", out, c)
	if out, c = sw(t, d, "", "ticket", "list", "--state", "away"); !strings.Contains(out, "ticket a") || strings.Contains(out, "ticket c") {
		t.Fatal(out)
	}
	out, c = sw(t, d, "", "status")
	must(t, "1 ready · 2 away", out, c)
	out, c = sw(t, d, "", "ticket", "show", "a")
	must(t, `"on": "desk"`, out, c)
	must(t, `"agent": "a-1"`, out, c)

	for _, st := range []string{"open", "hold", "cancelled", "landed", "away"} {
		if out, c = sw(t, d, "", "ticket", "set", "a", "state="+st, "reason=x"); c == 0 || !strings.Contains(out, "REFUSED a is built on desk") {
			t.Fatalf("state=%s: %d %s", st, c, out)
		}
	}
	if out, c = sw(t, d, "", "ticket", "set", "c", "state=away"); c == 0 || !strings.Contains(out, "REFUSED away is not set by hand") {
		t.Fatalf("%d %s", c, out)
	}
	if a, x := mustLoad(t, r, "a"), mustLoad(t, r, "c"); a.State != Away || x.State != Open {
		t.Fatalf("set by hand after all: a %s, c %s", a.State, x.State)
	}
	if out, c = sw(t, d, "", "ticket", "set", "a", "merges=abc"); c == 0 || !strings.Contains(out, "REFUSED merges is kept by swairm") {
		t.Fatalf("%d %s", c, out)
	}

	// An import makes no ticket away, and one that replaces an away ticket's definition keeps it away.
	write(t, d+"/in.json", `[{"id": "n", "title": "n", "state": "away", "on": "desk"}, {"id": "a", "title": "new title", "merges": "abc"}]`)
	out, c = sw(t, d, "", "ticket", "import", "--replace", d+"/in.json")
	must(t, "IMPORTED 2", out, c)
	if n, a := mustLoad(t, r, "n"), mustLoad(t, r, "a"); n.State != Open || n.On != "" || a.State != Away || a.On != "desk" || a.There == nil || a.Merges != "abc" {
		t.Fatalf("n %+v\na %+v", n.Live, a.Live)
	}

	// Back here: where it was built is gone from it, its hold reason is not, and its dates say both.
	b, err := r.update("b", func(t *Ticket) error { t.State = Hold; return nil })
	if err != nil || b.On != "" || b.HoldReason != "needs a key" {
		t.Fatalf("%v %+v", err, b.Live)
	}
	a, _ := r.update("a", func(t *Ticket) error { t.State = Open; return nil })
	var whats []string
	for _, x := range a.Dates {
		whats = append(whats, strings.TrimSpace(x.What+" "+x.Note))
	}
	if s := strings.Join(whats, "; "); a.There != nil || !strings.Contains(s, "away built on desk") || !strings.HasSuffix(s, "back from desk") {
		t.Fatal(s)
	}
}

func TestPartSet(t *testing.T) {
	mk := func(id, state, epic string, deps ...string) *Ticket {
		return &Ticket{ID: id, Epic: epic, Deps: deps, Live: Live{State: state}}
	}
	ts := []*Ticket{
		mk("z-ready", Open, "f"), mk("wait", Open, "f", "dep", "done"), mk("held", Hold, "f", "helddep"), mk("busy", Building, "f"),
		mk("dep", Open, "", "dep2"), mk("dep2", Hold, "", "dep3"), mk("dep3", Building, ""), mk("helddep", Open, ""),
		mk("done", Landed, "f"), mk("never", Cancelled, "f"), mk("rev", InReview, "f"), mk("else", Open, "g"),
		mk("r1", Open, "r", "r2"), mk("r2", Open, "", "rev"), // r2 waits for one in review
		mk("h1", Open, "h", "h2"), mk("h2", Away, ""), mk("ui", Open, "u"),
	}
	ts[15].On = "desk"
	ts[16].Scope = List{"web/x"}
	areas := map[string][]string{"ui": {"web/**"}}

	got, err := partSet(ts, []string{"epic:f"}, areas)
	if want := []string{"busy", "dep", "dep2", "dep3", "held", "helddep", "wait", "z-ready"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("%v %v, want %v", got, err, want)
	}
	if got, err = partSet(ts, []string{"area:ui"}, areas); err != nil || !slices.Equal(got, []string{"ui"}) {
		t.Fatalf("%v %v", got, err)
	}
	for term, want := range map[string]string{
		"epic:r":  "r2 waits for rev",
		"epic:h":  "away already: h2 (on desk)", // through a dep
		"id:h2":   "away already: h2 (on desk)", // matched itself
		"id:rev":  "NONE no ticket",             // in review: it stays home
		"id:done": "NONE no ticket",
		"epic:no": "NONE no ticket",
	} {
		if got, err := partSet(ts, []string{term}, areas); err == nil || !strings.Contains(err.Error(), want) || got != nil {
			t.Errorf("%s: %v %v, want %q", term, got, err, want)
		}
	}
}

func TestNumberBlocks(t *testing.T) {
	d := newRepo(t, "")
	r := mustRepo(t, d)
	num := func(kind string, want int) {
		t.Helper()
		if n, err := r.next(kind); err != nil || n != want {
			t.Fatalf("next %s: %d %v, want %d", kind, n, err, want)
		}
	}
	block := func(want int) {
		t.Helper()
		if b, err := r.newBlock(); err != nil || b != want {
			t.Fatalf("block %d %v, want %d", b, err, want)
		}
	}
	num("msg", 1)
	block(10000)
	block(20000) // above the first, though no counter has moved
	num("msg", 2)
	write(t, r.p("seq", "msg"), "9999")
	num("msg", 30000) // over both, which touch
	num("msg", 30001)
	num("question", 1) // each counter for itself
	block(40000)       // above the counter that has passed the blocks
	write(t, r.p("seq", "question"), "45000")
	num("question", 50000)
	if bs := r.blocks(); !slices.Equal(bs, []int{10000, 20000, 40000}) {
		t.Fatal(bs)
	}

	// Counters that run while a block is given out never end up inside it.
	write(t, r.p("seq", "msg"), "59990")
	var wg sync.WaitGroup
	var mu sync.Mutex
	var made []int
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				n, _ := r.next("msg")
				mu.Lock()
				made = append(made, n)
				mu.Unlock()
			}
		}()
	}
	b, err := r.newBlock()
	wg.Wait()
	if err != nil || slices.ContainsFunc(made, func(n int) bool { return n >= b && n < b+blockSize }) {
		t.Fatalf("block %d (%v) holds a number made here: %v", b, err, made)
	}

	// The machine that builds the part has the project's counters and its list of blocks, its own among them.
	d2 := newRepo(t, "")
	r = mustRepo(t, d2)
	write(t, r.p("seq", "ticket"), "7")
	write(t, r.p("seq", "job"), "3")
	write(t, r.p("seq", "blocks"), "[10000, 20000]")
	if err := r.startAt(20000); err != nil {
		t.Fatal(err)
	}
	out, c := sw(t, d2, "", "ticket", "new", "--title", "made there")
	must(t, "NEW t-20001", out, c)
	out, c = sw(t, d2, "", "ask", "human", "which?")
	must(t, "Q20001", out, c)
	sw(t, d2, "", "msg", "conductor", "hello")
	if ms := r.msgsAfter(20000); len(ms) == 0 || ms[0].N != 20001 {
		t.Fatalf("%+v", ms)
	}
	num("fix", 20001)
	num("merge", 20001)
	num("job", 4) // names nothing to people: as it was
	if err := r.startAt(20000); err != nil {
		t.Fatal(err)
	}
	num("ticket", 20002) // again: no number is given out twice
	if r.startAt(0) == nil || r.startAt(12345) == nil {
		t.Fatal("started at what is no block")
	}
}

func TestPartRecord(t *testing.T) {
	r := mustRepo(t, newRepo(t, ""))
	if ps := r.parts(); len(ps) != 0 {
		t.Fatal(ps)
	}
	r.dropPart("desk") // nothing to drop
	now := time.Now().Truncate(time.Second).UTC()
	full := partMark{On: "desk", Since: now, Move: "m1", Terms: []string{"epic:f"}, Tickets: []string{"a", "b"}, Was: map[string]string{"a": Open, "b": Hold},
		Fork: "c0", Block: 10000, Lanes: 3, State: partOut, Merge: "merge-1", Tip: "c1", After: 4, Seen: now, Err: "off", Idle: now}
	set := func(m string, fn func(*partMark) error) {
		t.Helper()
		if err := r.setPart(m, fn); err != nil {
			t.Fatal(err)
		}
	}
	set("desk", func(p *partMark) error {
		if !reflect.DeepEqual(*p, partMark{On: "desk"}) {
			t.Errorf("a new mark is %+v", *p)
		}
		*p = full
		p.On = "" // the machine is the key, whatever fn does
		return nil
	})
	set("attic", func(p *partMark) error { p.State = partSending; return nil })
	if p, ok := r.part("desk"); !ok || !reflect.DeepEqual(p, full) {
		t.Fatalf("kept %+v\nwant %+v", p, full)
	}
	if ps := r.parts(); len(ps) != 2 || ps[0].On != "attic" || ps[1].On != "desk" {
		t.Fatalf("%+v", ps)
	}
	no := errors.New("no")
	for _, m := range []string{"desk", "new"} {
		if err := r.setPart(m, func(p *partMark) error { p.State = partHome; return no }); err != no {
			t.Fatal(err)
		}
	}
	if p, _ := r.part("desk"); p.State != partOut || len(r.parts()) != 2 {
		t.Fatalf("an error wrote %+v", r.parts())
	}

	var wg sync.WaitGroup // every change counts, whoever else changes a part
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.setPart([]string{"desk", "attic"}[i%2], func(p *partMark) error { p.After++; return nil })
		}()
	}
	wg.Wait()
	x, _ := r.part("desk")
	y, _ := r.part("attic")
	if x.After != 14 || y.After != 10 {
		t.Fatalf("lost a change: %d %d", x.After, y.After)
	}

	r.dropPart("desk")
	if _, ok := r.part("desk"); ok || len(r.parts()) != 1 {
		t.Fatalf("%+v", r.parts())
	}
	write(t, r.p("parts.json"), "[{") // cut short: it is not written over
	if err := r.setPart("desk", func(p *partMark) error { return nil }); err == nil || string(mustRead(t, r.p("parts.json"))) != "[{" {
		t.Fatalf("a record that cannot be read was replaced (%v)", err)
	}

	if ref := partRef("desk"); ref != "refs/swairm/part/desk" {
		t.Fatal(ref)
	}
	for _, g := range []guestMark{{}, {For: "home"}, {For: "home", Part: true, Block: 10000}} {
		writeJSON(r.p("guest.json"), g)
		if got, ok := r.partGuest(); ok != g.Part || ok && fmt.Sprint(got) != fmt.Sprint(g) {
			t.Fatalf("%+v: %+v %v", g, got, ok)
		}
	}
}
