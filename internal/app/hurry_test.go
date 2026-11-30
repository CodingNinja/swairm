package app

import (
	"bytes"
	"os"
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
		r.update(id, func(t *Ticket) error { t.State, t.Started, t.Epic = Building, time.Now(), "feat"; return nil })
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

	if m := msgsTo(r, "bl-1"); len(m) != 1 || !strings.HasPrefix(m[0], "HURRY wt-1 has waited 5m") || !strings.Contains(m[0], "swairm ticket new --follow-up") {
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
	// A fresh builder on the ticket hears it too.
	r.update("bl-1", func(t *Ticket) error { t.Started = time.Now().Add(time.Minute); return nil })
	s.hurry(time.Now())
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
