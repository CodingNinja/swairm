package app

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hurryRepo: building tickets bl-1..bl-4 and wt-1..wt-3, and cc-1, open, which needs bl-2.
func hurryRepo(t *testing.T, cfg string) (string, *Repo) {
	d := newRepo(t, cfg)
	r := mustRepo(t, d)
	for _, id := range []string{"bl-1", "bl-2", "bl-3", "bl-4", "wt-1", "wt-2", "wt-3"} {
		if out, c := sw(t, d, "", "ticket", "new", "--id", id, "--title", id); c != 0 {
			t.Fatal(out)
		}
		r.update(id, func(t *Ticket) error {
			t.State, t.Started, t.Epic = Building, time.Now().Add(-time.Hour), "feat"
			return nil
		})
	}
	sw(t, d, "", "ticket", "new", "--id", "cc-1", "--title", "cc-1", "--deps", "bl-2")
	return d, r
}

func waitFor(t *testing.T, r *Repo, key, who string, ago time.Duration, conds ...string) {
	os.MkdirAll(r.p("waits"), 0o755)
	writeJSON(r.p("waits", key+".json"), waitRec{Who: who, Conds: conds, Since: time.Now().Add(-ago), Pid: os.Getpid()})
}

func msgsTo(r *Repo, who string) []string {
	var out []string
	for _, m := range r.msgsAfter(0) {
		if forMe(m, who) {
			out = append(out, m.Text)
		}
	}
	return out
}

// A building ticket a builder has waited on for hurry_after minutes, itself or through a ticket that needs it,
// is told once to land what it has; the owner's wait and a short wait tell no one.
func TestHurryTellsTheBlockerOnce(t *testing.T) {
	_, r := hurryRepo(t, "")
	waitFor(t, r, "wt-1", "wt-1", 5*time.Minute, "landed:bl-1")
	waitFor(t, r, "wt-2", "wt-2", 5*time.Minute, "landed:cc-1")
	waitFor(t, r, "main-1", "main", 5*time.Minute, "landed:bl-3")
	waitFor(t, r, "wt-3", "wt-3", 30*time.Second, "ticket:bl-4")
	var out bytes.Buffer
	s := &supervisor{r: r, e: &Env{Out: &out}}
	s.hurry(time.Now())

	if m := msgsTo(r, "bl-1"); len(m) != 1 || !strings.HasPrefix(m[0], "HURRY focused: wt-1 has waited 5m") || !strings.Contains(m[0], "swairm ticket new --follow-up") {
		t.Fatalf("bl-1 should be told once to hurry: %q", m)
	}
	if m := msgsTo(r, "bl-2"); len(m) != 1 || !strings.Contains(m[0], "wt-2 has waited 5m on cc-1, which needs you landed") {
		t.Fatalf("bl-2 holds up wt-2 through cc-1: %q", m)
	}
	for _, id := range []string{"bl-3", "bl-4", "cc-1", "wt-1"} {
		if m := msgsTo(r, id); len(m) > 0 {
			t.Fatalf("%s should not be told: %q", id, m)
		}
	}

	// Told once, a daemon restart included (a new supervisor).
	s = &supervisor{r: r, e: &Env{Out: &out}}
	s.hurry(time.Now())
	if m := msgsTo(r, "bl-1"); len(m) != 1 {
		t.Fatalf("bl-1 told again: %q", m)
	}
	// A fresh builder on the ticket is left to work for minBuild first, then hears it too.
	start := time.Now().Add(-2 * time.Minute)
	r.update("bl-1", func(t *Ticket) error { t.Started = start; return nil })
	s.hurry(time.Now())
	if m := msgsTo(r, "bl-1"); len(m) != 1 {
		t.Fatalf("bl-1's builder is 2m in: not told yet: %q", m)
	}
	s.hurry(start.Add(minBuild))
	if m := msgsTo(r, "bl-1"); len(m) != 2 {
		t.Fatalf("bl-1's new builder should be told: %q", m)
	}
}

func TestHurryOff(t *testing.T) {
	_, r := hurryRepo(t, `{"hurry_after": -1}`)
	waitFor(t, r, "wt-1", "wt-1", time.Hour, "landed:bl-1")
	s := &supervisor{r: r, e: &Env{Out: &bytes.Buffer{}}}
	s.hurry(time.Now())
	if m := msgsTo(r, "bl-1"); len(m) > 0 {
		t.Fatalf("hurry_after -1 tells no one: %q", m)
	}
}

// A builder's follow-up waits for its ticket and joins its feature; it goes into the focus only while the
// builder's ticket holds another builder up. The owner cannot make one.
func TestFollowUp(t *testing.T) {
	d, r := hurryRepo(t, "")
	waitFor(t, r, "wt-1", "wt-1", 10*time.Second, "landed:bl-1")
	out, c := sw(t, d, "bl-1", "ticket", "new", "--follow-up", "--id", "fu-1", "--title", "the rest of bl-1")
	must(t, "NEW fu-1 follow-up of bl-1, FOCUSED: it starts first once bl-1 lands (wt-1 waits on it)", out, c)
	fu, _ := r.load("fu-1")
	if !slices.Contains(fu.Deps, "bl-1") || fu.Epic != "feat" {
		t.Fatalf("the follow-up should wait for bl-1 in its feature: deps %v epic %q", fu.Deps, fu.Epic)
	}
	if gs := r.focusGroups(); len(gs) != 1 || !sameTerms(gs[0], []string{"id:fu-1"}) {
		t.Fatalf("the follow-up should be focused: %v", gs)
	}

	out, c = sw(t, d, "bl-3", "ticket", "new", "--follow-up", "--id", "fu-3", "--title", "the rest of bl-3")
	must(t, "NEW fu-3 follow-up of bl-3: it starts once bl-3 lands", out, c)
	if gs := r.focusGroups(); len(gs) != 1 {
		t.Fatalf("no one waits on bl-3: its follow-up is not focused: %v", gs)
	}

	out, c = sw(t, d, "", "ticket", "new", "--follow-up", "--title", "owner")
	must(t, "REFUSED --follow-up is for a builder", out, c)
}

// A focused ticket that has not started, kept back by a building ticket through its deps or the files
// it holds, hurries that ticket once it has been held hurry_after minutes. A plain ticket and a follow-up do not.
func TestHurryHeldTicket(t *testing.T) {
	d, r := hurryRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "ur-1", "--title", "ur-1", "--deps", "bl-1")
	sw(t, d, "", "ticket", "new", "--id", "ur-2", "--title", "ur-2", "--deps", "cc-1")
	sw(t, d, "", "ticket", "new", "--id", "fo-1", "--title", "fo-1", "--scope", "a.go")
	sw(t, d, "", "ticket", "new", "--id", "pl-1", "--title", "pl-1", "--deps", "bl-4")
	r.update("bl-3", func(t *Ticket) error { t.Scope = List{"a.go"}; return nil })
	r.writeFocus([][]string{{"id:fo-1"}, {"id:ur-1"}, {"id:ur-2"}})
	if out, c := sw(t, d, "bl-4", "ticket", "new", "--follow-up", "--id", "fu-4", "--title", "rest of bl-4"); c != 0 {
		t.Fatal(out)
	}
	r.writeFocus([][]string{{"id:fo-1"}, {"id:fu-4"}, {"id:ur-1"}, {"id:ur-2"}})

	s := &supervisor{r: r, e: &Env{Out: &bytes.Buffer{}}}
	now := time.Now()
	s.hurry(now)
	for _, id := range []string{"bl-1", "bl-2", "bl-3", "bl-4"} {
		if m := msgsTo(r, id); len(m) > 0 {
			t.Fatalf("%s told before hurry_after: %q", id, m)
		}
	}
	s.hurry(now.Add(3 * time.Minute))
	if m := msgsTo(r, "bl-1"); len(m) != 1 || !strings.HasPrefix(m[0], "HURRY focused: ur-1 (focused) has waited 3m to start: it needs you landed") ||
		!strings.Contains(m[0], "Wrap up soon") || !strings.Contains(m[0], "what you left out") || strings.Contains(m[0], "gives them back") {
		t.Fatalf("bl-1 holds up focused ur-1: %q", m)
	}
	if m := msgsTo(r, "bl-2"); len(m) != 1 || !strings.Contains(m[0], "ur-2 (focused) has waited 3m to start: it needs cc-1, which needs you landed") ||
		!strings.Contains(m[0], "cc-1 (focused) has waited 3m to start: it needs you landed") {
		t.Fatalf("bl-2 holds up ur-2 through cc-1, itself focused: %q", m)
	}
	if m := msgsTo(r, "bl-3"); len(m) != 1 || !strings.HasPrefix(m[0], "HURRY focused: fo-1 (focused) has waited 3m to start: you hold files it changes") ||
		!strings.Contains(m[0], "stop writing more tests") {
		t.Fatalf("bl-3 holds focused fo-1's files: %q", m)
	}
	if m := msgsTo(r, "bl-4"); len(m) != 1 || !strings.HasPrefix(m[0], "BLOCKING 1 ticket cannot start until you land: pl-1. Work fast.") {
		t.Fatalf("a plain ticket softly tells bl-4, its follow-up nothing: %q", m)
	}
	// Told once per tone: another plain ticket adds nothing, one that turns focused is told.
	sw(t, d, "", "ticket", "new", "--id", "pl-2", "--title", "pl-2", "--deps", "bl-4")
	s.hurry(now.Add(10 * time.Minute))
	if m := msgsTo(r, "bl-1"); len(m) != 1 {
		t.Fatalf("bl-1 told again: %q", m)
	}
	s.hurry(now.Add(15 * time.Minute))
	if m := msgsTo(r, "bl-4"); len(m) != 1 {
		t.Fatalf("bl-4 is told BLOCKING once per start: %q", m)
	}
	sw(t, d, "", "focus", "id:pl-1")
	s.hurry(now.Add(16 * time.Minute))
	s.hurry(now.Add(20 * time.Minute))
	if m := msgsTo(r, "bl-4"); len(m) != 2 || !strings.HasPrefix(m[1], "HURRY focused: pl-1 (focused)") {
		t.Fatalf("pl-1 turned focused: bl-4 is told again: %q", m)
	}

	// The hand-off: what bl-1 left out reaches ur-1's card, and a builder's wait on it.
	sw(t, d, "bl-1", "ticket", "new", "--follow-up", "--id", "fu-1", "--title", "rest of bl-1")
	r.update("bl-1", func(t *Ticket) error {
		t.Log = append(t.Log, Note{time.Now(), "landed the API; left out: docs (fu-1), not run: the slow suite"})
		return nil
	})
	if fu, _ := r.load("fu-1"); fu.FollowUpOf != "bl-1" {
		t.Fatalf("a follow-up names its parent: %q", fu.FollowUpOf)
	}
	var out bytes.Buffer
	ts := r.all()
	ur, _ := r.load("ur-1")
	r.card(&Env{Out: &out}, ur, "STARTED", byID(ts))
	for _, want := range []string{"HANDOFF bl-1 was told to hurry for you; its summary: landed the API; left out: docs (fu-1)", "left for follow-ups: fu-1 (rest of bl-1)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("card should hand off %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "dep bl-1:") {
		t.Fatalf("the hand-off replaces the dep line:\n%s", out.String())
	}
	waitFor(t, r, "wt-1", "wt-1", 5*time.Minute, "landed:bl-1")
	s.hurry(now.Add(11 * time.Minute))
	r.update("bl-1", func(t *Ticket) error { t.State = Landed; return nil })
	out.Reset()
	if _, ok := r.check(&Env{Out: &out}, "wt-1", "landed:bl-1", nil); !ok || !strings.Contains(out.String(), "HANDOFF bl-1") {
		t.Fatalf("a builder's wait hands off too:\n%s", out.String())
	}
}

// A builder already told to wrap up for its context is not told to hurry or that it blocks: it ends now. The
// builder that takes over is told.
func TestHurrySparesABuilderWrappingUp(t *testing.T) {
	d, r := hurryRepo(t, "")
	waitFor(t, r, "wt-1", "wt-1", 5*time.Minute, "landed:bl-1")
	sw(t, d, "", "ticket", "new", "--id", "pl-1", "--title", "pl-1", "--deps", "bl-4")
	a1, a4 := &Agent{Name: "builder-bl-1-1", Role: "builder", Ticket: "bl-1", Warned: true}, &Agent{Name: "builder-bl-4-2", Role: "builder", Ticket: "bl-4", Warned: true}
	s := &supervisor{r: r, e: &Env{Out: &bytes.Buffer{}}, agents: map[string]*running{a1.Name: {a: a1}, a4.Name: {a: a4}}}
	now := time.Now()
	s.hurry(now)
	s.hurry(now.Add(3 * time.Minute))
	for _, id := range []string{"bl-1", "bl-4"} {
		if m := msgsTo(r, id); len(m) > 0 {
			t.Fatalf("%s is wrapping up and was told: %q", id, m)
		}
	}
	// Its builder ended and a fresh one took over: that one hears it.
	delete(s.agents, a1.Name)
	a4.Warned = false
	s.hurry(now.Add(4 * time.Minute))
	if m := msgsTo(r, "bl-1"); len(m) != 1 || !strings.HasPrefix(m[0], "HURRY focused: wt-1 has waited") {
		t.Fatalf("bl-1's next builder should be told to hurry: %q", m)
	}
	if m := msgsTo(r, "bl-4"); len(m) != 1 || !strings.HasPrefix(m[0], "BLOCKING 1 ticket cannot start until you land: pl-1") {
		t.Fatalf("bl-4's next builder should be told it blocks: %q", m)
	}
}

// A builder moves acceptance lines to its follow-up with --takes: the follow-up must pass them, its own ticket
// lands without them, and both record the move. It keeps at least one line, and the ids it names must exist. A
// line added later never reuses an id.
func TestFollowUpTakesAcceptanceLines(t *testing.T) {
	d := newRepo(t, "")
	sw(t, d, "", "ticket", "new", "--id", "p", "--title", "big",
		"--accept", "core :: true", "--accept", "extra tests :: true", "--accept", "polish :: false")
	sw(t, d, "", "start", "p")
	wt := filepath.Join(d, ".worktrees", "p")
	for _, bad := range [][]string{{"--takes", "a1,a2,a3"}, {"--takes", "a9"}} {
		out, c := sw(t, wt, "p", append([]string{"ticket", "new", "--follow-up", "--title", "rest"}, bad...)...)
		must(t, "REFUSED --takes", out, c)
	}
	if out, c := sw(t, d, "", "ticket", "new", "--title", "rest", "--takes", "a2"); c == 0 {
		t.Fatalf("--takes without --follow-up: %s", out)
	}
	out, c := sw(t, wt, "p", "ticket", "new", "--follow-up", "--title", "rest", "--brief", "tests and polish", "--takes", "a3,a2")
	must(t, "MOVED a2,a3 from p to t-1", out, c)
	out, _ = sw(t, d, "", "ticket", "show", "t-1")
	must(t, "extra tests", out, 0)
	must(t, "polish", out, 0)
	must(t, "took acceptance a2 extra tests; a3 polish from p", out, 0)
	if p := mustLoad(t, mustRepo(t, d), "p"); len(p.Accept) != 1 || p.Accept[0].ID != "a1" || len(p.Moved) != 2 || p.Moved[1].To != "t-1" {
		t.Fatalf("p after the move: accept %+v, moved %+v", p.Accept, p.Moved)
	}
	out, _ = sw(t, d, "", "ticket", "show", "p")
	must(t, "its builder moved acceptance a2 extra tests; a3 polish to follow-up t-1", out, 0)
	// The failing polish check moved with it: p lands on its core line.
	out, c = sw(t, wt, "p", "done", "core done")
	must(t, "LANDED p", out, c)
	if got := nextCheckID(mustLoad(t, mustRepo(t, d), "p")); got != "a4" {
		t.Fatalf("the next id on p is %s, want a4: a2 and a3 were moved", got)
	}
}
