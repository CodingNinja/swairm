package app

import (
	"strings"
	"testing"
)

// A repository that sets heavy_own has heavy slots of its own: its heavy jobs wait for each other, never for
// another repository's, and nobody waits for them. A repository without it takes one of the machine's, as before
// (decision 0088).
func TestARepositorysOwnHeavySlots(t *testing.T) {
	t.Setenv("SWAIRM_HOME", t.TempDir())
	load(t, 0.1, 0.1)
	shared := newRepo(t, `{"conduct": false}`)
	own := newRepo(t, `{"conduct": false, "heavy_own": 1}`)
	sw(t, shared, "", "config", "heavy_slots=1") // the machine has one slot
	rs, _ := openRepo(shared)
	ro, _ := openRepo(own)
	run := func(d, name string) {
		t.Helper()
		out, _ := sw(t, d, "", "run", "--bg", "--heavy", "--name", name, "--", "sleep 30")
		must(t, "STARTED job:"+name, out, 0)
		t.Cleanup(func() { sw(t, d, "", "run", "--stop", name) })
	}
	runs := func(r *Repo, name string) bool {
		return reached(func() bool { j, _ := r.job(name); return !j.Ran.IsZero() })
	}
	waits := func(r *Repo, name, want string) {
		t.Helper()
		if !reached(func() bool { j, _ := r.job(name); return strings.Contains(j.Queued, want) }) {
			j, _ := r.job(name)
			t.Fatalf("%s should wait with %q, got %q (ran %v)", name, want, j.Queued, !j.Ran.IsZero())
		}
	}

	run(shared, "hog") // takes the machine's only slot
	if !runs(rs, "hog") {
		t.Fatal("the first heavy job takes the machine's slot")
	}
	run(own, "mine") // its own slot: it does not wait for the machine's
	if !runs(ro, "mine") {
		j, _ := ro.job("mine")
		t.Fatalf("a repository with slots of its own waited for the machine's: %q", j.Queued)
	}
	run(own, "mine2") // its one slot is taken by its own job
	waits(ro, "mine2", "1 of 1 in use ("+ro.Name()+" 1)")
	run(shared, "hog2") // the machine's is taken by the shared repository's, not by the other's two jobs
	waits(rs, "hog2", "1 of 1 in use ("+rs.Name()+" 1)")

	// Each repository's jobs list and board show the slots its jobs take.
	out, c := sw(t, own, "", "jobs")
	must(t, "HEAVY 1 held: "+ro.Name()+" mine ", out, c)
	if strings.Contains(out, "hog") {
		t.Fatalf("another repository's heavy job in the list of this one's own slots:\n%s", out)
	}
	if m := slotsNow(ro); !m.Own || m.Slots != 1 || m.Held != 1 || m.Queued != 1 {
		t.Fatalf("the board of a repository with its own slots: %+v", m)
	}
	if m := slotsNow(rs); m.Own || m.Slots != 1 || m.Held != 1 || m.Queued != 1 {
		t.Fatalf("the board of a repository on the machine's slots: %+v", m)
	}
	out, c = sw(t, own, "", "jobs", "--all")
	must(t, "HEAVY 2 held:", out, c)

	// The setting is the repository's, set like any other; taken away, its next job stands in the machine's line.
	out, c = sw(t, own, "", "config", "heavy_own=")
	must(t, "UNSET heavy_own (swairm.json)", out, c)
	run(own, "mine3")
	waits(ro, "mine3", "1 of 1 in use ("+rs.Name()+" 1)")
	out, c = sw(t, own, "", "config", "heavy_own=2")
	must(t, "SET heavy_own=2 (swairm.json)", out, c)
	if _, n := slotPool(mustOpen(t, own)); n != 2 {
		t.Fatalf("heavy_own=2 gives %d slots", n)
	}
}

func mustOpen(t *testing.T, d string) *Repo {
	t.Helper()
	r, err := openRepo(d)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
